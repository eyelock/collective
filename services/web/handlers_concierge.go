// Phase 4 Track B Step 1 — the persistent Concierge (ADR-0058).
// Fix: ask handler now swaps the full drawer (outerHTML) for reliable rendering.
//
//	POST /concierge/ask     broker a free-text turn to the Concierge agent and
//	                        swap the updated thread into the drawer
//	POST /concierge/clear   reset the conversation
//	POST /concierge/toggle  expand/collapse the drawer (state persists across
//	                        navigation because it lives on the session)
//
// The Concierge is the collective's front door.
// This ships the user-facing *mask* — a dedicated founding agent (…0004) the
// drawer brokers to via the concierge service. The discover→probe→triage
// orchestration the docs describe lands behind the mask in later steps.
package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eyelock/collective/libs/svcclient"
)

// maxConciergeHistory bounds how many prior turns are serialised into the
// chat messages array (or folded into a single-shot prompt for targeted
// agents), so a long session neither blows the model's context nor grows the
// session without limit.
const maxConciergeHistory = 12

// maxImageBytes is the per-request cap for an attached image.
const maxImageBytes = 10 << 20 // 10 MiB

// ConciergePage is the htmx fragment view model. The drawer fragments read the
// thread + open state straight off .Me (the session) — the same fields the
// full-page render in base.html sees — so this only needs to carry the
// per-request Error. Embedding basePage gives the fragments .Me.
type ConciergePage struct {
	basePage
	Error string
	// InviteURL is the activation link of an invitation just confirmed in chat.
	// It lets someone join, so it is only on the page answering that confirm:
	// never a turn, never on the session, never logged.
	InviteURL string
}

// handleConciergeAsk takes a free-text question from the drawer, brokers it to
// the Concierge agent, and swaps the updated thread back in. The conversation
// lives on the session (so it survives navigation); prior turns are folded
// into the prompt because the gateway dispatch is one-shot (ADR-0058 §4).
func (s *server) handleConciergeAsk(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())

	// A chat turn runs the Concierge's Claude tool-use loop (model → gateway →
	// agent → model) and routinely exceeds the server-wide 10s timeouts, which
	// would kill the connection mid-response and blank the drawer. Extend both
	// deadlines for this request only — write for the slow LLM reply, read for a
	// large image upload on a slow link. statusWriter.Unwrap lets the controller
	// reach the conn; a failure here means the deadlines stay at the 10s default.
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		s.logger.Warn("concierge ask: SetWriteDeadline unsupported — 10s timeout applies", "err", err)
	}
	if err := rc.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		s.logger.Warn("concierge ask: SetReadDeadline unsupported — 10s timeout applies", "err", err)
	}

	_ = r.ParseMultipartForm(maxImageBytes)

	question := strings.TrimSpace(r.FormValue("question"))
	if question == "" {
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, ""))
		return
	}

	// A leading @mention retargets the drawer — equivalent to "Ask this agent".
	// ADR-0127: owner-qualified (@owner @agent) resolves a specific Partner's copy;
	// a bare name that collides across owners asks which one (no UUIDs).
	if strings.HasPrefix(question, "@") {
		m := s.resolveAtMention(r, sess, question)
		switch {
		case m.id != "":
			s.mu.Lock()
			sess.ConciergeTarget, sess.ConciergeTargetName = m.id, m.name
			sess.ConciergeTargetOwner = m.owner
			// Retarget starts a fresh conversation (ADR-0078): the next turn mints
			// a new grouping key, so the prior agent's turns stay their own thread.
			sess.ConciergeConversation = ""
			s.mu.Unlock()
			question = m.rest
			if question == "" {
				// Retarget only (no question): update the full drawer so the header
				// reflects the new target. Override the form's thread-only target.
				w.Header().Set("HX-Retarget", "#col-concierge")
				w.Header().Set("HX-Reswap", "outerHTML")
				s.renderFragment(w, "concierge_drawer", s.conciergePage(sess, ""))
				return
			}
		case len(m.ambiguous) > 0:
			// Record the ask and a clarifying reply; don't broker an ambiguous name.
			s.appendConciergeTurn(sess, conciergeTurn{Role: "you", Text: question})
			s.appendConciergeTurn(sess, conciergeTurn{Role: "concierge", Text: disambiguationText(m.name, m.ambiguous)})
			s.renderFragment(w, "concierge_thread", s.conciergePage(sess, ""))
			return
		}
		// Otherwise unresolved (owner-only / unknown) — fall through with the
		// original text to the /v1/concierge/chat front door, which discovers by owner.
	}

	imgBase64, imgMediaType, imgName := readAttachedImage(r)
	prior := s.conciergeTurns(sess)
	s.appendConciergeTurn(sess, conciergeTurn{Role: "you", Text: question, ImageName: imgName})

	s.mu.Lock()
	target := sess.ConciergeTarget
	// Mint the conversation grouping key on the first turn and hold it for the
	// life of the conversation (ADR-0078) — reset on retarget/Clear. Both the
	// targeted /v1/concierge/broker turn and the front-door /v1/concierge/chat turn carry it: the
	// drawer stamps it into the broker payload directly; the chat panel passes it
	// so the concierge injects it into whatever ask its tool layer brokers.
	if sess.ConciergeConversation == "" {
		sess.ConciergeConversation = newConversationID()
	}
	conversationID := sess.ConciergeConversation
	s.mu.Unlock()

	body, endpoint := buildConciergeRequest(target, prior, question, imgBase64, imgMediaType, conversationID)
	respBody, status, err := s.conciergeCall(r.Context(), http.MethodPost, endpoint, body,
		svcclient.Identity{Bearer: sess.AccessToken})

	// ADR-0168: the front door paused instead of replying — a hand-off to a
	// discovered agent the Partner doesn't own needs their consent first. The
	// card renders in place of a reply; nothing has been invoked yet.
	if err == nil && status == http.StatusOK {
		if conf := parseConciergeConfirmation(respBody); conf != nil {
			s.appendConciergeTurn(sess, conciergeTurn{Role: "concierge", Confirmation: conf})
			s.renderFragment(w, "concierge_thread", s.conciergePage(sess, ""))
			return
		}
		// #575: a confirm-gated propose tool call (update_my_profile today)
		// paused instead of replying — the diff card renders in place of a
		// reply; nothing has been written yet.
		if dc := parseConciergeDiffCard(respBody); dc != nil {
			s.appendConciergeTurn(sess, conciergeTurn{Role: "concierge", DiffCard: dc})
			s.renderFragment(w, "concierge_thread", s.conciergePage(sess, ""))
			return
		}
	}

	reply, errMsg := parseConciergeResponse(respBody, status, err)
	if reply != "" {
		sg := parseConciergeSafeguards(respBody)
		if sg == nil {
			// Front-door /v1/concierge/chat carries no safeguards envelope; inject a
			// baseline declaration so every CONCIERGE bubble satisfies EU AI Act
			// Art. 50 regardless of which backend path handled the request (#378).
			sg = &conciergeSafeguards{AIDeclaration: "This response was generated by an AI system."}
		}
		// #467: attribute the reply to whichever agent actually answered, and
		// whose copy (ADR-0095: names aren't unique across Partners) — from
		// the response itself when present (front-door discovery or a
		// targeted /v1/concierge/broker call, both of which now carry it), else the
		// drawer's own target (an explicit @mention) as a fallback.
		agentName, agentOwner := parseConciergeAgent(respBody)
		if agentName == "" {
			s.mu.Lock()
			agentName = sess.ConciergeTargetName
			agentOwner = sess.ConciergeTargetOwner
			s.mu.Unlock()
		}
		s.appendConciergeTurn(sess, conciergeTurn{
			Role:               "concierge",
			Text:               reply,
			Safeguards:         sg,
			AgentName:          agentName,
			AgentOwnerUsername: agentOwner,
		})
	}
	s.renderFragment(w, "concierge_thread", s.conciergePage(sess, errMsg))
}

// readAttachedImage extracts an uploaded image from the multipart form and
// returns it as a base64 string, its MIME type, and original filename.
// Returns empty strings if no valid image is attached.
func readAttachedImage(r *http.Request) (b64, mediaType, name string) {
	f, fh, err := r.FormFile("image")
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil || len(data) == 0 {
		return
	}
	b64 = base64.StdEncoding.EncodeToString(data)
	mediaType = fh.Header.Get("Content-Type")
	if mediaType == "" {
		mediaType = "image/jpeg"
	}
	name = fh.Filename
	return
}

// buildConciergeRequest assembles the request body and endpoint for a concierge
// turn. An empty target uses the orchestration layer (POST /v1/concierge/chat,
// ADR-0061); a specific target brokers directly to that agent
// (POST /v1/concierge/broker, ADR-0058).
// conversationID is the ADR-0078 grouping key: on the targeted path it is stamped
// INSIDE the ask payload (so the logger projects it into request_payload); on the
// front-door path it is passed alongside so the concierge injects it into any ask
// its tool layer brokers during the chat. Empty conversationID leaves both shapes
// exactly as before (ungrouped).
func buildConciergeRequest(target string, prior []conciergeTurn, question, imgBase64, imgMediaType, conversationID string) ([]byte, string) {
	if target == "" {
		chatBody := map[string]any{"messages": buildChatMessages(prior, question)}
		if imgBase64 != "" {
			chatBody["image"] = map[string]string{"media_type": imgMediaType, "data": imgBase64}
		}
		if conversationID != "" {
			chatBody["conversation_id"] = conversationID
		}
		body, _ := json.Marshal(chatBody)
		return body, "/v1/concierge/chat"
	}
	// Context injection point: prepend additional context (e.g. from the MCP
	// server) as the prefix arg when available; pass "" when none.
	// query carries the composed thread for the LLM; question stays the bare
	// ask so stream titles and the ask page show what was actually asked.
	prompt := composeConciergePrompt("", prior, question)
	payload := map[string]string{"query": prompt, "question": question}
	if conversationID != "" {
		// Rides INSIDE the payload — request_payload is projected; the top-level
		// outbox envelope is dropped (ADR-0078, the standing constraint).
		payload["conversation_id"] = conversationID
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id":         target,
		"engagement_level": "assistant",
		"payload":          payload,
	})
	return body, "/v1/concierge/broker"
}

// parseConciergeResponse converts a raw concierge call result into a reply
// string and a user-facing error message. Exactly one of them will be non-empty.
func parseConciergeResponse(respBody []byte, status int, err error) (reply, errMsg string) {
	switch {
	case err != nil:
		errMsg = "Couldn't reach the Concierge — try again in a moment."
	case status == http.StatusForbidden:
		// NFR10: a denied interaction (the caller can see the agent in discovery
		// but lacks access — e.g. an owner-restricted agent) must read exactly like
		// "no match", never revealing that access was refused.
		errMsg = "I couldn't find a match for that."
	case status == http.StatusPaymentRequired:
		// 402: credit balance exhausted — surfaced as the concierge's translated reason.
		errMsg = conciergeReason(respBody, "This collective's AI credits are exhausted — contact your administrator.")
	case status == http.StatusTooManyRequests:
		errMsg = conciergeReason(respBody, "Too many requests — try again shortly.")
	case status == http.StatusServiceUnavailable:
		// 503: bad or revoked API key — translated by the concierge from a 401.
		errMsg = conciergeReason(respBody, "The collective's AI provider is misconfigured — contact your administrator.")
	case status != http.StatusOK:
		errMsg = "The Concierge is unavailable right now (status " + strconv.Itoa(status) + ")."
	default:
		var raw map[string]any
		if json.Unmarshal(respBody, &raw) == nil {
			if s, _ := raw["status"].(string); s != "" && s != "ok" {
				// The gateway gives a reason when the agent is not set up,
				// already worded for this caller.
				errMsg = conciergeReason(respBody, "That agent's runtime is currently unavailable — try again shortly.")
				return
			}
		}
		if reply = parseConciergeReply(respBody); reply == "" {
			errMsg = "The Concierge had nothing to say — try rephrasing."
		}
	}
	return
}

// parseConciergeAgent pulls out which agent actually answered — and, since
// ADR-0095 made agent names non-unique across Partners, whose copy — so the
// transcript can attribute the reply instead of defaulting to a bare
// "Concierge" or a same-named-agent-but-whose-is-it label. Checks both
// shapes a reply can arrive in: the targeted /v1/concierge/broker path proxies the
// gateway's InteractResponse verbatim (top-level "agent_name"/
// "owner_username"); the front-door /v1/concierge/chat path nests it under "result" —
// chat.ts tracks whichever agent an `interact` tool call last actually
// invoked during the conversation's tool loop and reports it there. Both
// empty when neither is present (the Concierge answered as itself, no tool
// ran); owner alone is empty for a collective-owned agent (no individual
// owner to name).
func parseConciergeAgent(respBody []byte) (name, ownerUsername string) {
	var env struct {
		AgentName     string `json:"agent_name"`
		OwnerUsername string `json:"owner_username"`
		Result        struct {
			AgentName     string `json:"agent_name"`
			OwnerUsername string `json:"owner_username"`
		} `json:"result"`
	}
	if json.Unmarshal(respBody, &env) != nil {
		return "", ""
	}
	if env.AgentName != "" {
		return env.AgentName, env.OwnerUsername
	}
	return env.Result.AgentName, env.Result.OwnerUsername
}

// parseConciergeConfirmation detects the ADR-0168 pending shape the concierge
// returns from /v1/concierge/chat instead of a reply — {"result":{"confirmation":{…}}}.
// Returns nil for every ordinary reply (including errors and non-front-door
// paths, which never carry this shape).
func parseConciergeConfirmation(respBody []byte) *conciergeConfirmation {
	var env struct {
		Result struct {
			Confirmation *struct {
				ConfirmationID     string `json:"confirmation_id"`
				AgentName          string `json:"agent_name"`
				AgentOwnerUsername string `json:"agent_owner_username"`
				Teaser             string `json:"teaser"`
			} `json:"confirmation"`
		} `json:"result"`
	}
	if json.Unmarshal(respBody, &env) != nil || env.Result.Confirmation == nil {
		return nil
	}
	c := env.Result.Confirmation
	return &conciergeConfirmation{
		ID:                 c.ConfirmationID,
		AgentName:          c.AgentName,
		AgentOwnerUsername: c.AgentOwnerUsername,
		Teaser:             c.Teaser,
	}
}

// parseConciergeDiffCard detects the #575 pending shape the concierge
// returns from /v1/concierge/chat instead of a reply —
// {"result":{"diff_card":{tool,title,fields:[{name,from,to}],confirm_token}}}.
// Mirrors parseConciergeConfirmation's shape/rationale, generalised beyond
// hand-offs. Returns nil for every ordinary reply.
func parseConciergeDiffCard(respBody []byte) *conciergeDiffCard {
	var env struct {
		Result struct {
			DiffCard *struct {
				Tool   string `json:"tool"`
				Title  string `json:"title"`
				Fields []struct {
					Name string `json:"name"`
					From any    `json:"from"`
					To   any    `json:"to"`
				} `json:"fields"`
				ConfirmToken string               `json:"confirm_token"`
				Recipient    string               `json:"recipient"`
				ExactText    []conciergeExactText `json:"exact_text"`
			} `json:"diff_card"`
		} `json:"result"`
	}
	if json.Unmarshal(respBody, &env) != nil || env.Result.DiffCard == nil {
		return nil
	}
	dc := env.Result.DiffCard
	fields := make([]conciergeDiffCardField, 0, len(dc.Fields))
	for _, f := range dc.Fields {
		fields = append(fields, buildDiffCardField(f.Name, f.From, f.To))
	}
	return &conciergeDiffCard{
		ID:           dc.ConfirmToken,
		Tool:         dc.Tool,
		Title:        dc.Title,
		Fields:       fields,
		ConfirmToken: dc.ConfirmToken,
		Recipient:    dc.Recipient,
		Exact:        dc.ExactText,
	}
}

// handleConciergeToolConfirm — the requester confirms a pending diff card
// (#575). The concierge redeems confirm_token against the tool directly (no
// model round-trip); the tool's own write result becomes the reply turn.
func (s *server) handleConciergeToolConfirm(w http.ResponseWriter, r *http.Request) {
	s.decideConciergeToolAction(w, r, "confirm")
}

// handleConciergeToolDiscard — the requester discards a pending diff card;
// terminal, the tool never writes.
func (s *server) handleConciergeToolDiscard(w http.ResponseWriter, r *http.Request) {
	s.decideConciergeToolAction(w, r, "discard")
}

func (s *server) decideConciergeToolAction(w http.ResponseWriter, r *http.Request, action string) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	tool := strings.TrimSpace(r.FormValue("tool"))
	token := strings.TrimSpace(r.FormValue("confirm_token"))
	if tool == "" || token == "" {
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, "That request can no longer be actioned — try asking again."))
		return
	}

	// A confirmed action can run an agent, which routinely outlasts the
	// server-wide write timeout (see handleConciergeAsk).
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		s.logger.Warn("concierge confirm: SetWriteDeadline unsupported", "err", err)
	}

	body, _ := json.Marshal(map[string]string{"tool": tool, "confirm_token": token})
	endpoint := "/v1/concierge/tools/" + action
	respBody, status, err := s.conciergeCall(r.Context(), http.MethodPost, endpoint, body,
		svcclient.Identity{Bearer: sess.AccessToken})

	switch {
	case err != nil:
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, "Couldn't reach the Concierge — try again in a moment."))
		return
	case status != http.StatusOK:
		// A confirm token is good once, so the card's buttons are spent.
		if action == "confirm" {
			s.markDiffCardDecided(sess, token, "failed")
		}
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, "That request can no longer be actioned — try asking again."))
		return
	}

	if action == "discard" {
		s.markDiffCardDecided(sess, token, "discarded")
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, ""))
		return
	}

	// The platform did not accept it: keep the reason in the thread.
	if reason, refused := toolRefusal(respBody); refused {
		s.markDiffCardDecided(sess, token, "refused")
		s.appendConciergeTurn(sess, conciergeTurn{Role: "concierge", Text: reason})
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, ""))
		return
	}

	// A hand-off answers with the agent's own reply, attributed to it and
	// carrying its safeguard notice.
	if tool == "interact" {
		s.markDiffCardDecided(sess, token, "confirmed")
		reply, errMsg := parseConciergeResponse(respBody, status, nil)
		if reply != "" {
			sg := parseConciergeSafeguards(respBody)
			if sg == nil {
				sg = &conciergeSafeguards{AIDeclaration: "This response was generated by an AI system."}
			}
			name, owner := parseConciergeAgent(respBody)
			s.appendConciergeTurn(sess, conciergeTurn{Role: "concierge", Text: reply, Safeguards: sg, AgentName: name, AgentOwnerUsername: owner})
		}
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, errMsg))
		return
	}

	// Otherwise append the tool's result as a plain reply turn (the
	// Concierge's own tool acting for the Partner, not a hand-off).
	reply, succeeded := diffConfirmReplyText(respBody)
	decided := "confirmed"
	if !succeeded {
		// "refused", not "failed": the reply stays in the chat history.
		decided = "refused"
	}
	s.markDiffCardDecided(sess, token, decided)
	s.appendConciergeTurn(sess, conciergeTurn{Role: "concierge", Text: reply})
	page := s.conciergePage(sess, "")
	// invite_or_assign_role answers with a token only for an invitation; the
	// registry returns it this once.
	if succeeded && tool == "invite_or_assign_role" {
		if page.InviteURL = s.inviteURL(r, respBody); page.InviteURL != "" {
			w.Header().Set("Cache-Control", "no-store")
		}
	}
	s.renderFragment(w, "concierge_thread", page)
}

// markDiffCardDecided finds the pending diff card by its confirm token and
// stamps its Decided state, so a stale Confirm/Discard pair never lingers
// once the requester has acted. A miss is a silent no-op.
func (s *server) markDiffCardDecided(sess *session, confirmToken, decided string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range sess.Concierge {
		if dc := sess.Concierge[i].DiffCard; dc != nil && dc.ConfirmToken == confirmToken {
			sess.Concierge[i].DiffCard.Decided = decided
			return
		}
	}
}

// toolRefusal reports a confirmed action the concierge answered as refused.
func toolRefusal(respBody []byte) (reason string, refused bool) {
	var env struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal(respBody, &env) != nil || env.Status != "refused" {
		return "", false
	}
	if env.Reason == "" {
		env.Reason = "That didn't go through — try again."
	}
	return env.Reason, true
}

// diffConfirmReplyText renders the tool-confirm route's result body as a short
// line, and reports whether the change succeeded. update_my_profile's confirm
// phase proxies the registry's answer; rather than re-deriving a "here's your
// new bio" summary from arbitrary tool-specific JSON, this stays deliberately
// generic — a flat status line — so it works unmodified for a future
// confirm-gated tool with a different result shape. Only "status":"ok" is a
// success: a platform error arrives here as a 200, sometimes with no status.
func diffConfirmReplyText(respBody []byte) (reply string, succeeded bool) {
	var env struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
		Result struct {
			Reply string `json:"reply"`
		} `json:"result"`
	}
	if json.Unmarshal(respBody, &env) != nil || env.Status != "ok" {
		if reason := conciergeReason(respBody, ""); reason != "" {
			return "That didn't go through: " + reason, false
		}
		return "That didn't go through — try again.", false
	}
	if env.Result.Reply != "" {
		return env.Result.Reply, true
	}
	return "Done — that change has been saved.", true
}

// handleConciergeConfirm — the requester confirms a pending discovery
// hand-off (ADR-0168). The gateway invokes the agent synchronously; the real
// reply (labelled with the agent's name, #467) replaces the card's buttons.
func (s *server) handleConciergeConfirm(w http.ResponseWriter, r *http.Request) {
	s.decideConciergeConfirmation(w, r, "confirm")
}

// handleConciergeDecline — the requester declines; terminal, the agent never runs.
func (s *server) handleConciergeDecline(w http.ResponseWriter, r *http.Request) {
	s.decideConciergeConfirmation(w, r, "decline")
}

func (s *server) decideConciergeConfirmation(w http.ResponseWriter, r *http.Request, action string) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")

	respBody, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/concierge/confirmations/"+url.PathEscape(id)+"/"+action, nil)

	switch {
	case err != nil:
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, "Couldn't reach the Concierge — try again in a moment."))
		return
	case status != http.StatusOK:
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, "That request can no longer be actioned — try asking again."))
		return
	}

	if action == "decline" {
		s.markConfirmationDecided(sess, id, "declined")
		s.renderFragment(w, "concierge_thread", s.conciergePage(sess, ""))
		return
	}

	// Confirmed — mark the card decided and append the real reply now that
	// the agent has actually run.
	s.markConfirmationDecided(sess, id, "confirmed")
	agentName, agentOwner := parseConciergeAgent(respBody)
	var errMsg string
	if reply := parseConciergeReply(respBody); reply != "" {
		sg := parseConciergeSafeguards(respBody)
		if sg == nil {
			sg = &conciergeSafeguards{AIDeclaration: "This response was generated by an AI system."}
		}
		s.appendConciergeTurn(sess, conciergeTurn{
			Role:               "concierge",
			Text:               reply,
			Safeguards:         sg,
			AgentName:          agentName,
			AgentOwnerUsername: agentOwner,
		})
	} else {
		errMsg = conciergeReason(respBody, "")
	}
	s.renderFragment(w, "concierge_thread", s.conciergePage(sess, errMsg))
}

// markConfirmationDecided finds the pending card by confirmation id and
// stamps its Decided state, so a stale Confirm/Decline pair never lingers
// once the requester has acted. A miss (card already trimmed out of history,
// or a stale/duplicate request) is a silent no-op.
func (s *server) markConfirmationDecided(sess *session, id, decided string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range sess.Concierge {
		if c := sess.Concierge[i].Confirmation; c != nil && c.ID == id {
			sess.Concierge[i].Confirmation.Decided = decided
			return
		}
	}
}

// conciergeReason extracts the "reason" field from a concierge error body, or
// returns the fallback when the field is absent or the body is unparseable.
func conciergeReason(body []byte, fallback string) string {
	var env struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(body, &env) == nil && env.Reason != "" {
		return env.Reason
	}
	return fallback
}

// handleConciergeClear resets the conversation and returns to the front door.
func (s *server) handleConciergeClear(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.mu.Lock()
	sess.Concierge = nil
	sess.ConciergeTarget = ""
	sess.ConciergeTargetName = ""
	sess.ConciergeTargetOwner = ""
	sess.ConciergeConversation = "" // Clear ends the conversation (ADR-0078).
	s.mu.Unlock()
	s.renderFragment(w, "concierge_drawer", s.conciergePage(sess, ""))
}

// handleConciergeTarget points the drawer at a specific agent (Discover's "Ask
// this agent") — or, with an empty agent_id, back to the concierge mask. It
// opens the drawer and re-renders it (ADR-0058 §1; realised by Discover).
func (s *server) handleConciergeTarget(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	target := strings.TrimSpace(r.FormValue("agent_id"))
	owner := s.conciergeTargetOwner(r, sess, target)
	s.mu.Lock()
	sess.ConciergeTarget = target
	sess.ConciergeTargetName = strings.TrimSpace(r.FormValue("name"))
	sess.ConciergeTargetOwner = owner
	sess.ConciergeConversation = "" // Pointing at an agent starts a new conversation (ADR-0078).
	sess.ConciergeOpen = true
	s.mu.Unlock()
	s.renderFragment(w, "concierge_drawer", s.conciergePage(sess, ""))
}

// conciergeTargetOwner resolves who operates the targeted agent, for the
// drawer banner ("asking tell-me-a-joke · by noor") — ADR-0095 made agent
// names non-unique, so the name alone doesn't say whose copy answers.
// Best-effort: a failed read just leaves the banner owner-less.
func (s *server) conciergeTargetOwner(r *http.Request, sess *session, agentID string) string {
	if agentID == "" {
		return ""
	}
	a, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+url.PathEscape(agentID))
	if err != nil {
		return ""
	}
	if str(a["owner_scope"]) == "collective" {
		return "the collective"
	}
	return str(a["owner_username"])
}

// handleConciergeToggle expands/collapses the drawer and persists that on the
// session, so the drawer keeps its state as the Partner moves between pages.
func (s *server) handleConciergeToggle(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.mu.Lock()
	sess.ConciergeOpen = !sess.ConciergeOpen
	sess.DrawerHydrated = true // an explicit toggle takes ownership of the open state
	s.mu.Unlock()
	// Persist the open state so the drawer reopens as left across sessions (ADR-0080).
	s.persistDrawer(r.Context(), sess)
	s.renderFragment(w, "concierge_drawer", s.conciergePage(sess, ""))
}

// conciergePage builds the fragment view model. The thread + open state are
// read off .Me by the templates; only Error is per-request.
func (s *server) conciergePage(sess *session, errMsg string) ConciergePage {
	return ConciergePage{
		basePage: basePage{Me: sess},
		Error:    errMsg,
	}
}

// conciergeTurns returns a copy of the session's thread under the lock.
func (s *server) conciergeTurns(sess *session) []conciergeTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]conciergeTurn, len(sess.Concierge))
	copy(out, sess.Concierge)
	return out
}

// appendConciergeTurn records a turn and opens the drawer, trimming the thread
// so it can't grow unbounded across a long-lived session.
func (s *server) appendConciergeTurn(sess *session, t conciergeTurn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.At.IsZero() {
		t.At = time.Now()
	}
	sess.Concierge = append(sess.Concierge, t)
	sess.ConciergeOpen = true
	if n := len(sess.Concierge); n > 2*maxConciergeHistory {
		sess.Concierge = sess.Concierge[n-2*maxConciergeHistory:]
	}
}

// chatMessage is one turn in the Anthropic-style messages array sent to
// the concierge's POST /v1/concierge/chat endpoint.
type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// External marks a turn written by someone else's agent.
	External bool `json:"external,omitempty"`
}

// buildChatMessages converts the session thread into the messages array
// expected by POST /v1/concierge/chat. Trims to maxConciergeHistory, enforces
// role alternation (skip incomplete pairs at the tail), and appends the
// current question as the final user turn.
func buildChatMessages(prior []conciergeTurn, question string) []chatMessage {
	if n := len(prior); n > maxConciergeHistory {
		prior = prior[n-maxConciergeHistory:]
	}
	msgs := make([]chatMessage, 0, len(prior)+1)
	var lastRole string
	for _, t := range prior {
		if t.Text == "" {
			// A request with no reply to its card (discarded, or a call that
			// failed) is left out, so it is not joined to the next message.
			// A refused one keeps its reason as the reply.
			if dc := t.DiffCard; lastRole == "user" && dc != nil && (dc.Decided == "discarded" || dc.Decided == "failed") {
				msgs = msgs[:len(msgs)-1]
				lastRole = ""
				if len(msgs) > 0 {
					lastRole = msgs[len(msgs)-1].Role
				}
			}
			continue // a card turn has no text, and must not hide the reply after it
		}
		role := "user"
		if t.Role == "concierge" {
			role = "assistant"
		}
		if role == lastRole {
			continue // skip malformed adjacent same-role entries
		}
		// A turn an agent wrote is content from someone else.
		msgs = append(msgs, chatMessage{Role: role, Content: t.Text, External: t.AgentName != ""})
		lastRole = role
	}
	// Merge into last user turn if the thread ends mid-pair (error path).
	if lastRole == "user" && len(msgs) > 0 {
		msgs[len(msgs)-1].Content += "\n" + question
	} else {
		msgs = append(msgs, chatMessage{Role: "user", Content: question})
	}
	return msgs
}

// composeConciergePrompt folds the recent thread into a single prompt string so
// the one-shot dispatch still gives the Concierge conversational memory.
// prefix is an optional context string prepended before the thread (e.g. an
// RBAC-filtered agent catalog supplied by the MCP server); pass "" when none.
func composeConciergePrompt(prefix string, prior []conciergeTurn, question string) string {
	var b strings.Builder
	if prefix != "" {
		b.WriteString(prefix)
		b.WriteString("\n")
	}
	if len(prior) == 0 {
		if b.Len() == 0 {
			return question
		}
		b.WriteString(question)
		return b.String()
	}
	if n := len(prior); n > maxConciergeHistory {
		prior = prior[n-maxConciergeHistory:]
	}
	b.WriteString("Conversation so far:\n")
	for _, t := range prior {
		who := "Partner"
		if t.Role == "concierge" {
			who = "Concierge"
		}
		b.WriteString(who + ": " + t.Text + "\n")
	}
	b.WriteString("\nThe Partner now asks: " + question)
	return b.String()
}

// mentionRetryDelay is the pause before resolveAtMention's one retry of the
// agent list (a var so tests need not wait).
var mentionRetryDelay = 200 * time.Millisecond

// atMention is the outcome of parsing leading @mention token(s) off a drawer
// message. A non-empty id means "target this agent"; a non-empty ambiguous means
// "a bare name matched several owners — ask which"; an all-zero value means the
// leading mention didn't resolve to an agent, so the caller falls through to the
// conversational front door.
type atMention struct {
	name      string   // resolved agent name
	id        string   // resolved agent_id — non-empty ⇒ target this agent
	owner     string   // owner display for the banner ("the collective" or a username)
	rest      string   // message text after the consumed @mention(s)
	ambiguous []string // distinct owner usernames when a bare name matched >1 visible agent
}

// resolveAtMention parses leading @mention token(s) and resolves them to a single
// agent to point the drawer at. ADR-0127: agent names are non-unique across
// Partners (ADR-0095), so it understands three shapes:
//
//	@agent …          bare name — unique ⇒ target, collision ⇒ ambiguous (ask by owner)
//	@owner @agent …   owner-qualified — resolves that Partner's copy exactly
//	@agent @owner …   same, order-independent
//
// An owner-only or unknown leading mention returns the zero value so the caller
// hands the turn to the front door (which discovers by owner itself). Resolution
// reads the caller's visibility-scoped /v1/agents list — it never widens what they
// can see, and it never grants access: the gateway ACL-checks every interaction
// regardless of how the id was found.
func (s *server) resolveAtMention(r *http.Request, sess *session, question string) atMention {
	if !strings.HasPrefix(question, "@") {
		return atMention{}
	}
	tokens := strings.Fields(question)
	// Consume up to two leading @tokens as the address; the remainder is the message.
	var mentions []string
	i := 0
	for i < len(tokens) && i < 2 && strings.HasPrefix(tokens[i], "@") {
		mentions = append(mentions, strings.TrimPrefix(tokens[i], "@"))
		i++
	}
	rest := strings.TrimSpace(strings.Join(tokens[i:], " "))
	if len(mentions) == 0 {
		return atMention{}
	}

	agentList, err := s.registryListAll(r.Context(), sess, "/v1/agents")
	if err != nil {
		// A transient registry hiccup (cold connection, slow first call in a
		// session) must not make a valid mention look unresolved and fall through
		// to the front door (#522). Retry once, then say so in the log.
		s.logger.Warn("concierge @mention: agent list failed, retrying", "err", err)
		select {
		case <-r.Context().Done():
			return atMention{}
		case <-time.After(mentionRetryDelay):
		}
		agentList, err = s.registryListAll(r.Context(), sess, "/v1/agents")
		if err != nil {
			s.logger.Warn("concierge @mention: agent list failed, mention left unresolved", "err", err)
			return atMention{}
		}
	}
	// Index visible agents by lowercased name (ADR-0095: skip templates — admin-only
	// moulds — and hidden copies), and note which handles are agent owners.
	type agentRow struct{ id, owner, ownerDisplay string }
	byName := map[string][]agentRow{}
	ownerSet := map[string]bool{}
	for _, a := range agentList {
		if isTemplate, _ := a["is_template"].(bool); isTemplate {
			continue
		}
		if str(a["hidden_at"]) != "" {
			continue
		}
		n, _ := a["name"].(string)
		if n == "" {
			continue
		}
		own := str(a["owner_username"])
		display := own
		if str(a["owner_scope"]) == "collective" {
			display = "the collective"
		}
		ln := strings.ToLower(n)
		byName[ln] = append(byName[ln], agentRow{id: str(a["agent_id"]), owner: own, ownerDisplay: display})
		if own != "" {
			ownerSet[strings.ToLower(own)] = true
		}
	}

	// Classify the leading mention(s) into an agent token and an optional owner token.
	var agentTok, ownerTok string
	for _, m := range mentions {
		lm := strings.ToLower(m)
		if _, isAgent := byName[lm]; isAgent && agentTok == "" {
			agentTok = m
		} else if ownerSet[lm] && ownerTok == "" {
			ownerTok = m
		}
	}
	if agentTok == "" {
		return atMention{} // owner-only / unknown — let the front door handle it
	}
	rows := byName[strings.ToLower(agentTok)]
	if ownerTok != "" {
		for _, row := range rows {
			if strings.EqualFold(row.owner, ownerTok) {
				return atMention{name: agentTok, id: row.id, owner: row.ownerDisplay, rest: rest}
			}
		}
		return atMention{} // named owner has no agent by that name — fall through
	}
	if len(rows) == 1 {
		return atMention{name: agentTok, id: rows[0].id, owner: rows[0].ownerDisplay, rest: rest}
	}
	// Bare name, multiple owners — ask which one, by owner name (never a UUID).
	seen := map[string]bool{}
	owners := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.owner != "" && !seen[row.owner] {
			seen[row.owner] = true
			owners = append(owners, row.owner)
		}
	}
	return atMention{name: agentTok, ambiguous: owners, rest: rest}
}

// disambiguationText asks the Partner which owner's copy of a collision-named
// agent they meant, suggesting the @owner @agent form the typeahead produces —
// names and owners only, never a UUID (ADR-0127).
func disambiguationText(name string, owners []string) string {
	parts := make([]string, 0, len(owners))
	for _, o := range owners {
		parts = append(parts, "@"+o+" @"+name)
	}
	return "There's more than one agent called \"" + name + "\" — whose did you mean? Try " + strings.Join(parts, ", ") + "."
}

// parseConciergeReply pulls the agent's reply out of the broker response. The
// broker passes the gateway's /v1/interactions body through verbatim, so the shape
// is {result:{reply:…}}. If the configured field is absent we fall back to the
// first *content* field — never a meta field like error/model, so a failed
// invocation surfaces as "no reply" (and the handler's friendly error) rather
// than leaking "unknown agent: …" into the thread. That content field is
// usually a plain string, but a multi-variant agent (say-it-better's
// response_field nests a draft plus a softer and firmer alternative) may
// nest an object or array instead — rendered as labeled sections rather than
// silently dropped (#468).
func parseConciergeReply(respBody []byte) string {
	var parsed map[string]any
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return ""
	}
	result, ok := parsed["result"].(map[string]any)
	if !ok {
		return ""
	}
	if v, ok := result["reply"].(string); ok && v != "" {
		return v
	}
	for k, v := range result {
		switch k {
		case "error", "model", "tokens", "status", "runtime_status":
			continue
		}
		if s := renderReplyValue(v); s != "" {
			return s
		}
	}
	return ""
}

// renderReplyValue converts one response_field JSON value into display
// markdown. The common case is a plain string; a multi-variant reply nests
// its variants as an object (keyed by variant name, e.g.
// {"draft":…,"softer":…,"firmer":…}) or an array of strings — every variant
// is rendered, clearly labeled in bold, instead of the field silently
// reading as empty (#468).
func renderReplyValue(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case map[string]any:
		return renderVariantMap(val)
	case []any:
		return renderVariantList(val)
	default:
		return ""
	}
}

// variantKeyOrder puts the common say-it-better-style shape (a primary draft
// plus a softer and firmer take) first; everything else follows alphabetised
// so the rendered order is stable despite Go's randomised map iteration.
var variantKeyOrder = []string{"draft", "answer", "reply", "softer", "firmer"}

// renderVariantMap renders every non-empty string value in a nested
// response_field object as a bold-labeled markdown section, in
// variantKeyOrder then alphabetical. Non-string values (nested further,
// numbers, …) are skipped — this is a display fallback, not a general JSON
// renderer.
func renderVariantMap(m map[string]any) string {
	seen := make(map[string]bool, len(m))
	keys := make([]string, 0, len(m))
	for _, k := range variantKeyOrder {
		if _, ok := m[k]; ok {
			keys = append(keys, k)
			seen[k] = true
		}
	}
	rest := make([]string, 0, len(m))
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	keys = append(keys, rest...)

	var parts []string
	for _, k := range keys {
		s, ok := m[k].(string)
		if !ok || s == "" {
			continue
		}
		parts = append(parts, "**"+variantLabel(k)+":** "+s)
	}
	return strings.Join(parts, "\n\n")
}

// renderVariantList joins the string elements of a response_field array,
// skipping any non-string element.
func renderVariantList(a []any) string {
	var parts []string
	for _, item := range a {
		if s, ok := item.(string); ok && s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}

// variantLabel title-cases a snake_case or kebab-case key for display
// ("softer" -> "Softer", "follow_up" -> "Follow Up").
func variantLabel(k string) string {
	words := strings.FieldsFunc(k, func(r rune) bool { return r == '_' || r == '-' })
	for i, w := range words {
		if w == "" {
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// parseConciergeSafeguards extracts the consumer-facing safeguards envelope the
// gateway attaches to an assistant reply (FR35–37), passed through verbatim by
// the concierge /v1/concierge/broker. Returns nil when absent — the /v1/concierge/chat front-door
// path and non-assistant turns carry no envelope, so the drawer just omits the
// notice.
func parseConciergeSafeguards(respBody []byte) *conciergeSafeguards {
	var env struct {
		Safeguards *struct {
			AIDeclaration      string `json:"ai_declaration"`
			GuidanceDisclaimer string `json:"guidance_disclaimer"`
			EscalationPath     struct {
				Description string `json:"description"`
			} `json:"escalation_path"`
		} `json:"safeguards"`
	}
	if json.Unmarshal(respBody, &env) != nil || env.Safeguards == nil {
		return nil
	}
	sg := &conciergeSafeguards{
		AIDeclaration:      env.Safeguards.AIDeclaration,
		GuidanceDisclaimer: env.Safeguards.GuidanceDisclaimer,
		Escalation:         env.Safeguards.EscalationPath.Description,
	}
	if sg.AIDeclaration == "" && sg.GuidanceDisclaimer == "" && sg.Escalation == "" {
		return nil
	}
	return sg
}
