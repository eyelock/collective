// handlers.go — HTTP handlers for forum + discussion endpoints, plus the
// Deps struct and every narrow interface this domain needs onto a
// not-yet-moved package main domain (ADR-0179 Tier 2 slice 8).
package forums

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/externalauthors"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
	"github.com/eyelock/collective/services/gateway/internal/slackmirror"
)

// Agent is the narrow agent shape reactToMessage needs — a mirror of package
// main's registryAgent (which carries much more: runtime/approval fields the
// forum-mention dispatch path never touches), same shape as
// internal/safeguards.Agent.
type Agent struct {
	ID              string
	Name            string
	OwnerUsername   string
	OwnerPartner    string
	OwnerScope      string
	ResponseField   string
	SystemPrompt    string
	PreferredVendor string
	PreferredModel  string
	RuntimeURL      string

	RequiresApproval bool
}

// agentToOutboxAgent narrows Agent to the outboxemit.Agent shape the metering
// emit needs.
func agentToOutboxAgent(a Agent) outboxemit.Agent {
	return outboxemit.Agent{ID: a.ID, Name: a.Name, OwnerPartner: a.OwnerPartner, OwnerScope: a.OwnerScope}
}

// meteringResult carries an agent invocation's outcome into postForumMessage's
// best-effort interaction.executed emit.
type meteringResult struct {
	Agent  outboxemit.Agent
	Result json.RawMessage
	Usage  *outboxemit.Usage
	// Safeguards goes on the audit event, as it does for other agent answers.
	Safeguards apitypes.Safeguards
}

// AccessResolver resolves an agent + the caller's ACL decision, mirroring
// package main's accessResolver.ResolveAccess (registry_client.go).
type AccessResolver interface {
	ResolveAccess(ctx context.Context, collectiveSlug, agentID, callerID string) (Agent, bool, error)
}

// StatusNotTakingRequests is the status of a request refused because nobody can
// approve it. The result is then the reason, as a JSON string. It is not
// "denied", which clients word as "no match".
const StatusNotTakingRequests = "not_taking_requests"

const (
	// StatusNotQueued is the status of a request that could not be queued for
	// the owner's approval.
	StatusNotQueued = "not_queued"
)

// AgentInvoker dispatches a resolved agent's forum-mention reply — LLM when
// available, canned otherwise (package main's resolveLLM + invokeAgent
// pipeline, narrowed to what reactToMessage needs: it doesn't care HOW the
// vendor/key/skills-context resolve, only the raw result/status/usage and
// whether a run was made). ran is false when nothing was run, as when the request
// waits for the owner; a runtime's status can't say that, as it is free text.
type AgentInvoker interface {
	Invoke(ctx context.Context, agent Agent, collectiveID, callerID string, payload json.RawMessage, skillsContext string) (result json.RawMessage, status string, usage *outboxemit.Usage, ran bool)
}

// SkillContextComposer composes an agent's injectable-skills system-context
// block (ADR-0138), mirroring package main's composeSkillsContext
// (skill_injection.go — the skill-definitions domain, not yet moved).
type SkillContextComposer interface {
	ComposeSkillsContext(ctx context.Context, agentID, collectiveSlug string) string
}

// BindingRef is the narrow projection of a discussion_bindings row forums
// needs — both call sites (mirrorToSlack's slack-binding check, and
// handleGetDiscussion's external-author scope resolution) read only the
// adapter type.
type BindingRef struct {
	AdapterType string
}

// BindingsGateway is the narrow seam onto the bindings domain (package main,
// not yet moved — it moves last, ADR-0179 slice 9). Three calls: one direct
// store method (ListBindingsForDiscussion) and two *server methods defined in
// bindings' own files (MirrorDiscussionViaBindings ~ binding_fanout.go's
// mirrorDiscussionViaBindings; ForumBindingAuthz ~ handlers_bindings.go's
// forumBindingAuthz).
type BindingsGateway interface {
	ListBindingsForDiscussion(ctx context.Context, collectiveID, discussionID string) ([]BindingRef, error)
	MirrorDiscussionViaBindings(ctx context.Context, collectiveID, discussionID, spineMessageID, body, authorLabel, authorPartner string)
	ForumBindingAuthz(ctx context.Context, collectiveID, scopeType, scopeID, callerID string) (owns, manage bool, err error)
}

// ExternalAuthorsResolver is the narrow seam onto external_authors' own
// package-main wrappers (external_authors_wrapper.go, from the already-merged
// move-external_authors slice) — resolveExternalStarters/resolveRowAuthors,
// whose original *server-method signatures were kept exactly for this move.
type ExternalAuthorsResolver interface {
	ResolveExternalStarters(ctx context.Context, collectiveID string, ds []DiscussionSummary) []DiscussionSummary
	ResolveRowAuthors(ctx context.Context, collectiveID string, refs []inbound.ExternalAuthorRef) map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor
}

// OutboxEmitter is the outbox-emission seam (ADR-0176 Tier 0) — satisfied
// directly by *outboxemit.Emitter; forums only ever emits interaction.executed
// for its own agent-mention metering (postForumMessage).
type OutboxEmitter interface {
	EmitOutbox(ctx context.Context, collectiveID, eventType string, agent outboxemit.Agent, callerID, engagementLevel string, requestPayload, responsePayload json.RawMessage, status string, safeguards any, usage *outboxemit.Usage) (string, error)
}

// Deps holds exactly the dependencies the forums handlers need.
type Deps struct {
	Store       Store
	Collectives collective.Resolver
	Logger      *slog.Logger
	// DB backs the two ad hoc lookups (authorMirrorLabel, MemberSlackHandle's
	// external_identities reverse-lookup, and the provenance attributes UPDATE)
	// that fall outside the Store interface's shaped methods — same pattern as
	// internal/recognition's DB field.
	DB         *pgxpool.Pool
	Discussion discussion.DiscussionAdapter
	Slack      slackmirror.Poster
	// SlackHandleLookup, when non-nil, overrides the DB reverse-lookup of a
	// member's Slack handle in a given integration (ADR-0135 Native) — a DI
	// seam for tests. Production leaves it nil.
	SlackHandleLookup func(ctx context.Context, collectiveID, partnerID, integrationID string) string
	Bindings          BindingsGateway
	Registry          AccessResolver
	LLM               AgentInvoker
	Skills            SkillContextComposer
	ExternalAuthors   ExternalAuthorsResolver
	Outbox            OutboxEmitter
	Events            Subscriber
	// Channel is this box's release channel (ADR-0163): "prod", "edge", or ""
	// on a non-split, single-box install — threaded into MOTDTargets so
	// release-announce excludes a stale cross-channel collective row
	// (ADR-0169).
	Channel string
	// ReleaseAnnounceToken gates POST /v1/internal/release-announce
	// (ADR-0142). "" disables the endpoint (404).
	ReleaseAnnounceToken string
}

// ---- GET /v1/forums ---------------------------------------------------------

// HandleListForums returns all forums in the collective.
//
//	@Summary      List forums
//	@Tags         forums
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/forums [get]
func (d *Deps) HandleListForums(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	out, err := d.Store.ListForums(r.Context(), collectiveID)
	if err != nil {
		d.Logger.Error("forum list failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"forums": out})
}

// ---- GET /v1/me/discussions, POST /v1/discussions/{id}/(un)mute (ADR-0059) --

// HandleMyDiscussions returns discussions the caller has participated in.
//
//	@Summary      List my discussions
//	@Tags         forums
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/me/discussions [get]
func (d *Deps) HandleMyDiscussions(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	// Fetch one row past the requested page so hasMore below reflects the
	// real total instead of a query-time cap (ADR-0139) — this endpoint
	// previously hardcoded LIMIT 20 in the store and silently dropped rows
	// past it with no Link header signaling more existed.
	out, err := d.Store.ListParticipatingDiscussions(r.Context(), collectiveID, callerID, offset+limit+1)
	if err != nil {
		d.Logger.Error("participating discussions query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	out = d.ExternalAuthors.ResolveExternalStarters(r.Context(), collectiveID, out)
	if offset > 0 {
		if offset >= len(out) {
			out = out[:0]
		} else {
			out = out[offset:]
		}
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	httpx.RespondJSON(w, http.StatusOK, out)
}

// HandleMuteDiscussion suppresses notifications for a discussion thread.
//
//	@Summary      Mute discussion
//	@Tags         forums
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Discussion UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/discussions/{id}/mute [post]
func (d *Deps) HandleMuteDiscussion(w http.ResponseWriter, r *http.Request) {
	d.toggleDiscussionMute(w, r, true)
}

// HandleUnmuteDiscussion re-enables notifications for a muted discussion thread.
//
//	@Summary      Unmute discussion
//	@Tags         forums
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Discussion UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/discussions/{id}/unmute [post]
func (d *Deps) HandleUnmuteDiscussion(w http.ResponseWriter, r *http.Request) {
	d.toggleDiscussionMute(w, r, false)
}

func (d *Deps) toggleDiscussionMute(w http.ResponseWriter, r *http.Request, mute bool) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	discussionID := r.PathValue("id")
	if _, err := uuid.Parse(discussionID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid discussion id"})
		return
	}
	var err error
	if mute {
		err = d.Store.MuteDiscussion(r.Context(), collectiveID, callerID, discussionID)
	} else {
		err = d.Store.UnmuteDiscussion(r.Context(), callerID, discussionID)
	}
	if err != nil {
		d.Logger.Error("discussion mute toggle failed", "mute", mute, "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"status": "ok", "muted": mute})
}

// ---- GET /v1/forums/{id} ----------------------------------------------------

// HandleGetForum returns one forum with its discussions and the caller's manage rights.
//
//	@Summary      Get forum
//	@Tags         forums
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Forum UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/forums/{id} [get]
func (d *Deps) HandleGetForum(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	forumID := r.PathValue("id")
	if _, err := uuid.Parse(forumID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid forum id"})
		return
	}
	forum, err := d.Store.GetForum(r.Context(), collectiveID, forumID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "forum not found"})
		return
	}
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	discussions, err := d.Store.ListDiscussions(r.Context(), collectiveID, forumID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "discussions query failed"})
		return
	}
	discussions = d.ExternalAuthors.ResolveExternalStarters(r.Context(), collectiveID, discussions)
	// Display hints — enforcement lives on the mutating endpoints.
	owns, canManage, err := d.Bindings.ForumBindingAuthz(r.Context(), collectiveID, "forum", forumID, authctx.PartnerID(r.Context()))
	if err != nil {
		d.Logger.Warn("forum authz hint failed", "err", err, "forum", forumID)
		owns, canManage = false, false
	}
	httpx.RespondJSON(w, http.StatusOK, forumDetail{ForumSummary: forum, Discussions: discussions, CanManage: canManage, Owns: owns})
}

// ---- POST /v1/forums/{id}/discussions ---------------------------------------

type startDiscussionRequest struct {
	Topic string `json:"topic"`
	Text  string `json:"text"`
}

// HandleStartDiscussion opens a new discussion thread in a forum.
//
//	@Summary      Start discussion
//	@Tags         forums
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string                   true  "Forum UUID"
//	@Param        body  body      startDiscussionRequest   true  "Discussion payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      404   {object}  map[string]string
//	@Router       /v1/forums/{id}/discussions [post]
func (d *Deps) HandleStartDiscussion(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())
	forumID := r.PathValue("id")
	if _, err := uuid.Parse(forumID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid forum id"})
		return
	}

	var req startDiscussionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	req.Topic = strings.TrimSpace(req.Topic)
	req.Text = strings.TrimSpace(req.Text)
	if req.Topic == "" || req.Text == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "topic and text are required"})
		return
	}
	if len(req.Topic) > discussionTopicMaxLen {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": fmt.Sprintf("topic must be ≤ %d chars", discussionTopicMaxLen)})
		return
	}

	forum, err := d.Store.GetForum(r.Context(), collectiveID, forumID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "forum not found"})
		return
	}
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if forum.IsPrivate {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "private forums are not yet supported"})
		return
	}
	if forum.DiscussionsRestricted {
		owns, canManage, err := d.Bindings.ForumBindingAuthz(r.Context(), collectiveID, "forum", forumID, callerID)
		if err != nil {
			d.Logger.Error("forum authz check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
			return
		}
		if !owns && !canManage {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only the forum owner can start discussions here"})
			return
		}
	}

	extRef, err := d.Discussion.OpenThread(r.Context(), domainOpenThreadRequest(
		collectiveID, callerID, forumID, forum.Name, req.Topic, req.Text,
	))
	if err != nil {
		d.Logger.Error("discussion start failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "start failed"})
		return
	}
	discussionID := extRef.ThreadRef
	messageID := extRef.MessageRef
	d.Logger.Info("discussion started", "discussion_id", discussionID, "forum", forumID, "by", callerID)

	authorLabel := d.authorMirrorLabel(r.Context(), callerID, "")
	d.mirrorToSlack(r.Context(), collectiveID, discussionID, req.Text, authorLabel)
	d.Bindings.MirrorDiscussionViaBindings(r.Context(), collectiveID, discussionID, messageID, req.Text, authorLabel, callerID)
	d.reactToMessage(r.Context(), collectiveID, collectiveSlug, forumID, discussionID, callerID, req.Text, 0, true)

	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "discussion_id": discussionID, "message_id": messageID})
}

// ---- GET /v1/discussions/{id} -----------------------------------------------

// HandleGetDiscussion returns one discussion thread with its messages.
//
//	@Summary      Get discussion
//	@Tags         forums
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Discussion UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/discussions/{id} [get]
func (d *Deps) HandleGetDiscussion(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	discussionID := r.PathValue("id")
	if _, err := uuid.Parse(discussionID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid discussion id"})
		return
	}
	summary, err := d.Store.GetDiscussion(r.Context(), collectiveID, discussionID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "discussion not found"})
		return
	}
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	// since= (RFC3339) drives the live-update incremental read (ADR-0141): only
	// messages newer than the cursor come back. before= (#601) drives backward
	// "Load older messages" paging; absent both → the most recent
	// discussionPageSize messages (never the whole thread — #601 replaces the
	// old unbounded default).
	since := strings.TrimSpace(r.URL.Query().Get("since"))
	before := strings.TrimSpace(r.URL.Query().Get("before"))
	messages, hasOlder, err := d.Store.ListMessages(r.Context(), discussionID, since, before, discussionPageSize)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "messages query failed"})
		return
	}
	// Read-time external-author resolution (ADR-0135): handles proven after the
	// fact — or never mapped at write time — resolve to members here, so the
	// thread reads as the real people retroactively. The external starter and
	// the message authors resolve through the same chokepoint.
	summary = d.ExternalAuthors.ResolveExternalStarters(r.Context(), collectiveID, []DiscussionSummary{summary})[0]
	if d.Bindings != nil {
		bindings, _ := d.Bindings.ListBindingsForDiscussion(r.Context(), collectiveID, discussionID)
		mirrored := make([]externalauthors.DiscussionBinding, len(bindings))
		for i, b := range bindings {
			mirrored[i] = externalauthors.DiscussionBinding{AdapterType: b.AdapterType}
		}
		_, badge := externalauthors.ScopeAdapters(mirrored)
		refs := make([]inbound.ExternalAuthorRef, 0, len(messages))
		for _, m := range messages {
			if m.AuthorExternal != "" && m.AuthorUsername == "" && m.AuthorAgentName == "" {
				refs = append(refs, m.ExternalOrigin.Ref(m.AuthorExternal))
			}
		}
		resolved := d.ExternalAuthors.ResolveRowAuthors(r.Context(), collectiveID, refs)
		for i := range messages {
			m := &messages[i]
			if m.AuthorExternal == "" || m.AuthorUsername != "" || m.AuthorAgentName != "" {
				continue
			}
			if ra, ok := resolved[m.ExternalOrigin.Ref(m.AuthorExternal)]; ok && m.ExternalOrigin.MayMap(ra.PartnerID) {
				m.AuthorPartner = ra.PartnerID
				m.AuthorUsername = ra.Username
				m.AuthorExternal = ""
			} else {
				m.AuthorSource = externalauthors.HumanizeAdapter(badge)
			}
		}
	}
	// next_cursor: the newest message's full-precision timestamp, echoed as ?since=
	// by the next live-update poll. Echo the request cursor when nothing is newer so
	// the client cursor never rewinds (ADR-0141). Messages are posted-order ascending.
	nextCursor := since
	if n := len(messages); n > 0 {
		nextCursor = messages[n-1].postedAt.Format(time.RFC3339Nano)
	}
	// prev_cursor (#601): the oldest message's full-precision timestamp in THIS
	// batch, echoed as ?before= by the next "Load older messages" click. Only
	// meaningful alongside has_older — irrelevant on the forward live-poll path
	// (since != ""), which never sets has_older.
	prevCursor := before
	if n := len(messages); n > 0 {
		prevCursor = messages[0].postedAt.Format(time.RFC3339Nano)
	}
	// Collective-configurable poll cadence (ADR-0141); a lookup failure falls back
	// to the default rather than failing the whole read over a cosmetic setting.
	pollSecs, err := d.Store.LivePollSeconds(r.Context(), collectiveID)
	if err != nil || pollSecs == 0 {
		pollSecs = 5
	}
	httpx.RespondJSON(w, http.StatusOK, discussionDetail{
		DiscussionSummary: summary,
		Messages:          messages,
		NextCursor:        nextCursor,
		PrevCursor:        prevCursor,
		HasOlder:          hasOlder,
		LivePollSeconds:   pollSecs,
	})
}

// ---- POST /v1/discussions/{id}/messages -------------------------------------

type postMessageRequest struct {
	Text string `json:"text"`
}

// HandlePostMessage posts a message to an open discussion thread.
//
//	@Summary      Post discussion message
//	@Tags         forums
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string              true  "Discussion UUID"
//	@Param        body  body      postMessageRequest  true  "Message payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      404   {object}  map[string]string
//	@Failure      409   {object}  map[string]string  "discussion is closed"
//	@Router       /v1/discussions/{id}/messages [post]
func (d *Deps) HandlePostMessage(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())
	discussionID := r.PathValue("id")
	if _, err := uuid.Parse(discussionID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid discussion id"})
		return
	}

	var req postMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "text is required"})
		return
	}

	pc, err := d.Store.LoadDiscussionForPost(r.Context(), collectiveID, discussionID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "discussion not found"})
		return
	}
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if pc.IsPrivate {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "private forums are not yet supported"})
		return
	}
	if pc.Status != "open" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "discussion is " + pc.Status})
		return
	}

	messageID, err := d.postForumMessage(r.Context(), collectiveID, collectiveSlug, pc.ForumID, discussionID, callerID, callerID, "", req.Text, 0, nil)
	if err != nil {
		d.Logger.Error("forum message post failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "post failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "discussion_id": discussionID, "message_id": messageID})
}
