// Package usage implements the caller's own usage/spend surface (#573) and
// the concierge's LLM-usage self-report (ADR-0117 §4, second producer).
// Extracted ADR-0176.
//
//	GET  /v1/me/usage    the caller's own daily usage aggregates + LLM spend
//	POST /v1/llm/usage   concierge reports its own orchestration-loop spend
package usage

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/outbox"
)

// Gatherer is the slice of the gateway's dataExportStore interface this
// domain needs — declared locally per ADR-0176's duck-typing rule, since
// data_export.go (which owns dataExportStore) isn't extracted in this slice.
// Satisfied structurally by *pgxDataExportStore with no change on its side.
type Gatherer interface {
	// GatherUsage reuses the same partner-scoped (collective_id, caller_partner)
	// read the GDPR export worker already assembles — daily interaction-count
	// aggregates plus the caller's own llm_usage rows (vendor, model, tokens,
	// computed_cost, currency).
	GatherUsage(ctx context.Context, cid, partnerID string) (json.RawMessage, error)
}

// Deps holds exactly the dependencies the usage handlers need.
type Deps struct {
	Gatherer    Gatherer
	Outbox      outbox.Store
	Collectives collective.Resolver
	Logger      *slog.Logger
}

// HandleMyUsage returns the caller's own daily usage aggregates and LLM spend.
//
// callerID is always taken from the verified JWT (authctx.PartnerID) — there
// is no partner query parameter, so this handler cannot be pointed at another
// Partner's usage/spend, unlike GET /v1/usage on the meter service (which
// accepts an arbitrary ?partner= filter and is gated by RBAC elsewhere, not
// by this handler).
//
//	@Summary      My usage and spend
//	@Description  Returns the caller's own daily usage aggregates and LLM spend (ADR-0170 candidate backlog: usage/spend lookup, #573).
//	@Tags         usage
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/me/usage [get]
func (d *Deps) HandleMyUsage(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusUnauthorized, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	result, err := d.Gatherer.GatherUsage(r.Context(), collectiveID, callerID)
	if err != nil {
		d.Logger.Error("me-usage query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, result)
}

// LLMUsageReportRequest is the POST /v1/llm/usage body. The concierge reports
// its own orchestration-loop spend here (ADR-0117 §4, second producer); the
// gateway owns the outbox, so the concierge — which has no outbox writer —
// POSTs over the partner's JWT (the demand-signal pattern) and the gateway
// emits the event.
type LLMUsageReportRequest struct {
	Vendor           string `json:"vendor"`
	Model            string `json:"model"`
	InputTokens      int64  `json:"input_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	// KeySource: which key paid (ADR-0119 §3). Optional — empty → 'platform'.
	KeySource string `json:"key_source"`
}

func nonNegInt64(n int64) int64 {
	if n < 0 {
		return 0
	}
	return n
}

// HandleLLMUsageReport records one concierge-orchestration LLM call's spend
// as an llm.usage event (ADR-0117). Source is `concierge`; agent_id /
// owner_partner / interaction_id are left unset → NULL: concierge discovery
// is a collective-borne cost with no agent owner (§5). caller_partner is
// recorded for traceability.
//
//	@Summary      Report concierge LLM usage
//	@Description  Records one concierge-orchestration LLM call's token spend into the cost-metering ledger.
//	@Tags         metering
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      LLMUsageReportRequest  true  "Usage payload"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Router       /v1/llm/usage [post]
func (d *Deps) HandleLLMUsageReport(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity in context"})
		return
	}
	if _, err := uuid.Parse(callerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "partner_id claim is not a valid UUID"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	var req LLMUsageReportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON body: " + err.Error()})
		return
	}
	req.Vendor = strings.TrimSpace(req.Vendor)
	req.Model = strings.TrimSpace(req.Model)
	if req.Vendor == "" || req.Model == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "vendor and model are required"})
		return
	}

	id, err := d.emitConciergeLLMUsage(r.Context(), collectiveID, callerID, req)
	if err != nil {
		d.Logger.Error("concierge llm.usage emit failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "outbox write failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "usage_id": id})
}

// emitConciergeLLMUsage writes one source=concierge llm.usage event to the outbox.
func (d *Deps) emitConciergeLLMUsage(ctx context.Context, collectiveID, callerID string, req LLMUsageReportRequest) (string, error) {
	id := uuid.New().String()
	payload := map[string]any{
		"outbox_id":          id,
		"collective_id":      collectiveID,
		"source":             "concierge",
		"vendor":             req.Vendor,
		"model":              req.Model,
		"key_source":         req.KeySource,
		"input_tokens":       nonNegInt64(req.InputTokens),
		"cache_write_tokens": nonNegInt64(req.CacheWriteTokens),
		"cache_read_tokens":  nonNegInt64(req.CacheReadTokens),
		"output_tokens":      nonNegInt64(req.OutputTokens),
		"caller_partner":     callerID,
		"occurred_at":        time.Now().UTC().Format(time.RFC3339Nano),
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if err := d.Outbox.InsertOutbox(ctx, id, collectiveID, "llm.usage", payloadJSON); err != nil {
		return "", err
	}
	d.Logger.Info("concierge llm.usage emitted", "id", id, "vendor", req.Vendor, "model", req.Model)
	return id, nil
}
