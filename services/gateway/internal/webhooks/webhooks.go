// Package webhooks implements the public inbound webhook endpoint
// (ADR-0066 Slice E; extracted ADR-0179 Tier 2 slice 2).
//
// Routes (no JWT — signature verification is the auth):
//
//	POST /v1/inbound/{adapter}/events?collective_id=<slug>
//
// The collective_id query param resolves which collective's stored signing
// secret to use. (A future improvement: route by Slack team_id /
// GitHub installation_id without requiring the caller to specify, see
// ADR-0066 future-work notes.)
//
// Per-adapter dispatch wraps the appropriate adapter Webhook handler with
// the resolved SpineWriter and signing secret.
//
// discussionSpineWriter/taskSpineWriter (the spine_writers domain, moved to
// internal/spinewriters in the prior slice) are package-main structs that
// hold *server directly — they were deliberately kept that shape so this
// package never needs to construct them. Deps.NewDiscussionWriter/
// NewTaskWriter are factory closures package main's composition root
// supplies, each one just wrapping the original
// `&discussionSpineWriter{srv: s, ...}` / `&taskSpineWriter{srv: s, ...}`
// literal — unchanged from before this move, just relocated into a closure.
package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	githubdiscussions "github.com/eyelock/collective/adapters/github-discussions"
	githubissues "github.com/eyelock/collective/adapters/github-issues"
	jiraadapter "github.com/eyelock/collective/adapters/jira"
	slackadapter "github.com/eyelock/collective/adapters/slack"
	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/echo"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

// Kind/spine identifiers for the inbound credential lookup — string values
// mirror integration_spines.go's spineDiscuss/spineTasks constants
// (package main, the `integrations` domain, not moved yet: ADR-0179 Tier 2
// slice 4). Duplicated as literals rather than imported since package main
// can never be imported by an internal package.
const (
	spineDiscuss = "discuss"
	spineTasks   = "tasks"
)

// inboundKindSpine maps the URL's legacy adapter segment onto the (kind,
// spine) that now identifies which credentials can answer it — the URL
// scheme itself is unchanged (external systems are already configured
// against it); only the lookup underneath moved off adapter_type (ADR-0180 S5).
var inboundKindSpine = map[string][2]string{
	"slack":              {"slack", spineDiscuss},
	"github-issues":      {"github", spineTasks},
	"github-discussions": {"github", spineDiscuss},
	"jira":               {"jira", spineTasks},
}

// InstanceCreds is the narrow shape webhooks needs from a registered
// integration instance's decrypted credentials.
type InstanceCreds struct {
	Via   inbound.Via
	Creds map[string]string
}

// IntegrationCredsLister resolves every registered credential instance of a
// given (kind, spine) for a collective — mirrors package main's
// partnerIntegrationStore.ListCredentialsForKindSpine (the `integrations`
// domain, not moved yet). Adapted from the real store in package main.
type IntegrationCredsLister interface {
	ListCredentialsForKindSpine(ctx context.Context, collectiveID, kind, spine string) ([]InstanceCreds, error)
}

// InboundEventLogger archives one verified inbound payload. It forwards to
// *server's shared logInboundEvent helper (also called from
// internal_dispatch.go, a different not-yet-moved domain) — package main
// supplies a thin adapter, the logic itself is not duplicated here.
type InboundEventLogger interface {
	LogInboundEvent(ctx context.Context, collectiveID, adapterType, deliveryID string, payload []byte)
}

// DiscussionWriterFactory builds the discussion-spine writer for one
// (collectiveID, channelType). Package main's composition root supplies a
// closure over *server — see the package doc.
type DiscussionWriterFactory func(collectiveID, channelType string, via inbound.Via) disc.SpineWriter

// TaskWriterFactory builds the task-spine writer for one (collective, adapter).
// Package main's composition root supplies a closure over *server — see
// the package doc.
type TaskWriterFactory func(collectiveID, adapterType string, via inbound.Via) task.SpineWriter

// Deps holds exactly the dependencies the webhooks handler needs.
type Deps struct {
	Logger              *slog.Logger
	Collectives         collective.Resolver
	IntegrationCreds    IntegrationCredsLister
	EventLog            InboundEventLogger
	Dedup               Store // nil disables replay protection (fail-open, as before)
	Echos               echo.Store
	NewDiscussionWriter DiscussionWriterFactory
	NewTaskWriter       TaskWriterFactory
}

// HandleInboundWebhook dispatches a verified inbound webhook delivery to the
// resolved adapter's Webhook handler.
func (d *Deps) HandleInboundWebhook(w http.ResponseWriter, r *http.Request) {
	adapter := r.PathValue("adapter")
	collectiveSlug := r.URL.Query().Get("collective_id")
	if collectiveSlug == "" {
		http.Error(w, "collective_id query param required", http.StatusBadRequest)
		return
	}
	collectiveID, err := d.Collectives.Resolve(r.Context(), collectiveSlug)
	if err != nil || collectiveID == "" {
		http.Error(w, "unknown collective", http.StatusNotFound)
		return
	}
	ks, ok := inboundKindSpine[adapter]
	if !ok {
		http.Error(w, "unsupported adapter", http.StatusBadRequest)
		return
	}

	// Resolve the verification secret from EVERY registered instance of this
	// kind+spine — personal and collective-owned alike (ADR-0093): read the
	// body once, try each instance's secret, and dispatch as the one that
	// verifies. What the delivery may then reach and whose handle it may map
	// depend on that instance (inbound.Via).
	instances, err := d.IntegrationCreds.ListCredentialsForKindSpine(r.Context(), collectiveID, ks[0], ks[1])
	if err != nil {
		d.Logger.Error("inbound: instance creds load failed", "err", err, "adapter", adapter)
		http.Error(w, "credential lookup failed", http.StatusInternalServerError)
		return
	}
	if len(instances) == 0 {
		http.Error(w, adapter+" integration not configured for collective", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	restoreBody := func() { r.Body = io.NopCloser(bytes.NewReader(body)) }
	restoreBody()

	// pickSecret returns an instance whose secret verifies the request. A
	// collective-owned one wins over a personal one.
	pickSecret := func(key string, verify func(secret string) error) (secret string, via inbound.Via, ok bool) {
		for _, inst := range instances {
			sec := inst.Creds[key]
			if sec == "" || (ok && !inst.Via.CollectiveOwned) || verify(sec) != nil {
				continue
			}
			secret, via, ok = sec, inst.Via, true
			if via.CollectiveOwned {
				break
			}
		}
		return secret, via, ok
	}

	switch adapter {
	case "slack":
		secret, via, ok := pickSecret("signing_secret", func(sec string) error {
			return slackadapter.VerifyRequest(sec, r, body)
		})
		if !ok {
			http.Error(w, "no registered slack instance verifies this delivery", http.StatusUnauthorized)
			return
		}
		// Archive the verified raw payload (replay/backfill insurance).
		d.EventLog.LogInboundEvent(r.Context(), collectiveID, adapter, "", body)
		restoreBody()
		sw := &slackDispatcher{
			writer:       d.NewDiscussionWriter(collectiveID, "slack", via),
			collectiveID: collectiveID,
			echos:        d.Echos,
			logger:       d.Logger,
		}
		slackadapter.NewWebhook(secret, sw).ServeHTTP(w, r)
	case "github-issues":
		secret, via, ok := pickSecret("webhook_secret", func(sec string) error {
			return githubissues.VerifyRequest(sec, r, body)
		})
		if !ok {
			http.Error(w, "no registered github instance verifies this delivery", http.StatusUnauthorized)
			return
		}
		// Archive the verified raw payload (replay/backfill insurance).
		d.EventLog.LogInboundEvent(r.Context(), collectiveID, adapter, r.Header.Get("X-GitHub-Delivery"), body)
		restoreBody()
		// Replay protection: GitHub signs only the body (no timestamp), so a
		// captured signed payload can be re-sent. Claim the unique delivery
		// id; if we've seen it, drop silently with 200 (GitHub will stop
		// retrying once it gets a 2xx).
		if deliveryID := r.Header.Get("X-GitHub-Delivery"); deliveryID != "" && d.Dedup != nil {
			fresh, err := d.Dedup.ClaimDelivery(r.Context(), "github-issues", deliveryID)
			if err != nil {
				d.Logger.Warn("webhook dedup claim failed; proceeding (fail-open)", "err", err, "delivery", deliveryID)
			} else if !fresh {
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		sw := d.NewTaskWriter(collectiveID, adapter, via)
		githubissues.NewWebhook(secret, sw).ServeHTTP(w, r)
	case "github-discussions":
		secret, via, ok := pickSecret("webhook_secret", func(sec string) error {
			return githubissues.VerifyRequest(sec, r, body) // same X-Hub-Signature-256 scheme
		})
		if !ok {
			http.Error(w, "no registered github-discussions instance verifies this delivery", http.StatusUnauthorized)
			return
		}
		// Archive the verified raw payload (replay/backfill insurance).
		d.EventLog.LogInboundEvent(r.Context(), collectiveID, adapter, r.Header.Get("X-GitHub-Delivery"), body)
		restoreBody()
		if deliveryID := r.Header.Get("X-GitHub-Delivery"); deliveryID != "" && d.Dedup != nil {
			fresh, err := d.Dedup.ClaimDelivery(r.Context(), "github-discussions", deliveryID)
			if err != nil {
				d.Logger.Warn("webhook dedup claim failed; proceeding (fail-open)", "err", err, "delivery", deliveryID)
			} else if !fresh {
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		sw := d.NewDiscussionWriter(collectiveID, "github-discussions", via)
		githubdiscussions.NewWebhook(secret, sw).ServeHTTP(w, r)
	case "jira":
		secret, via, ok := pickSecret("webhook_secret", func(sec string) error {
			return jiraadapter.VerifyRequest(sec, r, body)
		})
		if !ok {
			http.Error(w, "no registered jira instance verifies this delivery", http.StatusUnauthorized)
			return
		}
		// Archive the verified raw payload (replay/backfill insurance).
		d.EventLog.LogInboundEvent(r.Context(), collectiveID, adapter, "", body)
		restoreBody()
		sw := d.NewTaskWriter(collectiveID, adapter, via)
		jiraadapter.NewWebhook(secret, sw).ServeHTTP(w, r)
	default:
		http.Error(w, "unsupported adapter", http.StatusBadRequest)
	}
}

// slackDispatcher bridges adapters/slack.EventHandler into a
// discussion.SpineWriter. We dispatch only the "message" event into AppendStub.
// Other event types (channel_left, user_change, …) are no-ops.
type slackDispatcher struct {
	writer       disc.SpineWriter
	collectiveID string
	echos        echo.Store
	logger       *slog.Logger
}

// slackEventEnvelope is the subset of Slack's Events API payload we need.
type slackEventEnvelope struct {
	Type  string `json:"type"`
	Event struct {
		Type     string `json:"type"`    // "message", "message_changed", …
		Subtype  string `json:"subtype"` // "" for human posts; "bot_message" etc otherwise
		Channel  string `json:"channel"`
		User     string `json:"user"`
		Text     string `json:"text"`
		TS       string `json:"ts"`
		ThreadTS string `json:"thread_ts"`
		BotID    string `json:"bot_id"`
	} `json:"event"`
}

func (d *slackDispatcher) HandleEvent(ctx context.Context, body []byte) error {
	var env slackEventEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return err
	}
	// Only handle real human messages on the message event. Edits
	// (message_changed) and bot messages are skipped here — bot messages
	// include our own outbound mirror, so handling them would cause echo
	// loops (ADR-0066 §2.8 echo suppression is a separate mechanism).
	if env.Event.Type != "message" || env.Event.Subtype != "" || env.Event.BotID != "" {
		return nil
	}
	if env.Event.Channel == "" || env.Event.User == "" {
		return nil
	}
	// Two refs, two jobs. Echo suppression keys on THIS message's ts — that's
	// what RecordOutbound logged when we mirrored it. Discussion resolution
	// keys on the THREAD ANCHOR's ts: a threaded reply carries thread_ts =
	// the anchor the outbound mirror materialised as a discussion-scoped
	// binding (channel:anchor_ts). The reply's own ts can never match it.
	echoRef := env.Event.Channel + ":" + env.Event.TS
	anchorTS := env.Event.ThreadTS
	if anchorTS == "" {
		anchorTS = env.Event.TS
	}
	threadRef := env.Event.Channel + ":" + anchorTS

	// Echo suppression (ADR-0066 §2.8): if we just posted this exact message
	// outbound, the inbound event is our own echo — drop it silently.
	if d.echos != nil {
		if dup, _ := d.echos.IsOutboundEcho(ctx, d.collectiveID, "slack", echoRef); dup {
			return nil
		}
	}

	stub := disc.SpineStub{
		ExternalRef: contract.ExternalRef{
			Adapter:    "slack",
			ThreadRef:  threadRef,
			MessageRef: env.Event.TS,
		},
		AuthorExternal: env.Event.User,
		AuthorStatus:   "unmapped",
		BodyKind:       "full",
		Body:           env.Event.Text,
		OccurredAt:     time.Now().UTC(),
		// The message's own ref persists as row attributes (adapter-neutral
		// keys) — future per-message deep-links and edit/delete reconciliation
		// key on it. No external_parent_id: Slack replies have no nesting;
		// their parent is the thread anchor, which IS the discussion binding.
		Metadata: &contract.Metadata{Attributes: map[string]string{
			"external_message_ref": echoRef,
			"external_message_id":  env.Event.TS,
		}},
	}
	if err := d.writer.AppendStub(ctx, stub); err != nil {
		d.logger.Warn("slack inbound: AppendStub failed", "err", err)
		return err
	}
	return nil
}
