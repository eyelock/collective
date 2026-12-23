package demand

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/dateparam"
	"github.com/eyelock/collective/services/gateway/internal/outbox"
)

// Deps holds exactly the dependencies the demand handlers need.
type Deps struct {
	Store       Store
	Outbox      outbox.Store
	Collectives collective.Resolver
	Logger      *slog.Logger
}

// SignalRequest is the POST /v1/demand/signals body.
type SignalRequest struct {
	QueryText      string `json:"query_text"`
	SignalType     string `json:"signal_type"`
	CandidateCount int    `json:"candidate_count"`
}

// SignalResponse is the reply for POST /v1/demand/signals.
type SignalResponse struct {
	Status   string `json:"status"`
	Reason   string `json:"reason,omitempty"`
	SignalID string `json:"signal_id,omitempty"`
}

func validSignalType(s string) bool {
	switch s {
	case "probe-all-declined", "discover-empty":
		return true
	}
	return false
}

// HandleDemandSignal records an unmatched-demand observation (FR24/FR25, ADR-0034).
//
//	@Summary      Record demand signal
//	@Description  Records that a Partner searched for something and found no matching agent. signal_type is probe-all-declined or discover-empty.
//	@Tags         demand
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      SignalRequest   true  "Demand signal payload"
//	@Success      200   {object}  SignalResponse
//	@Failure      400   {object}  SignalResponse
//	@Router       /v1/demand/signals [post]
func (d *Deps) HandleDemandSignal(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, SignalResponse{Status: "error", Reason: "no caller identity in context"})
		return
	}
	if _, err := uuid.Parse(callerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, SignalResponse{Status: "denied", Reason: "partner_id claim is not a valid UUID"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	var req SignalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, SignalResponse{Status: "denied", Reason: "invalid JSON body: " + err.Error()})
		return
	}
	req.QueryText = strings.TrimSpace(req.QueryText)
	if req.QueryText == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, SignalResponse{Status: "denied", Reason: "query_text is required and must be non-empty"})
		return
	}
	if !validSignalType(req.SignalType) {
		httpx.RespondJSON(w, http.StatusBadRequest, SignalResponse{Status: "denied", Reason: "signal_type must be 'probe-all-declined' or 'discover-empty'"})
		return
	}
	if req.CandidateCount < 0 {
		req.CandidateCount = 0
	}
	req.QueryText = redactQueryText(req.QueryText)

	signalID, err := d.emitDemandSignal(r.Context(), collectiveID, callerID, req)
	if err != nil {
		d.Logger.Error("demand signal emit failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, SignalResponse{Status: "error", Reason: "outbox write failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, SignalResponse{Status: "ok", SignalID: signalID})
}

// emitDemandSignal writes one demand.unmatched event to the outbox.
func (d *Deps) emitDemandSignal(ctx context.Context, collectiveID, callerID string, req SignalRequest) (string, error) {
	id := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)
	payload := map[string]any{
		"outbox_id":       id,
		"collective_id":   collectiveID,
		"caller_partner":  callerID,
		"query_text":      req.QueryText,
		"signal_type":     req.SignalType,
		"candidate_count": req.CandidateCount,
		"occurred_at":     occurredAt,
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if err := d.Outbox.InsertOutbox(ctx, id, collectiveID, "demand.unmatched", payloadJSON); err != nil {
		return "", err
	}
	d.Logger.Info("demand signal emitted", "id", id, "signal_type", req.SignalType, "candidates", req.CandidateCount)
	return id, nil
}

// ReportResponse is the FR24 gap report shape.
type ReportResponse struct {
	CollectiveScope bool   `json:"collective_scope"`
	Since           string `json:"since,omitempty"`
	DistinctGaps    int    `json:"distinct_gaps"`
	Gaps            []Gap  `json:"gaps"`
}

// HandleDemandReport surfaces the FR24 capability-gap report.
//
//	@Summary      Capability gap report
//	@Description  Returns the collective's most-requested-but-unmet capabilities, aggregated from demand signals.
//	@Tags         demand
//	@Produce      json
//	@Security     BearerAuth
//	@Param        since  query     string  false  "Start date (YYYY-MM-DD or RFC3339)"
//	@Param        limit  query     int     false  "Max gaps returned (1–200, default 20)"
//	@Success      200    {object}  ReportResponse
//	@Router       /v1/demand/report [get]
func (d *Deps) HandleDemandReport(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	var since time.Time
	sinceStr := ""
	if v := strings.TrimSpace(r.URL.Query().Get("since")); v != "" {
		t, err := dateparam.ParseSince(v)
		if err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "since must be YYYY-MM-DD or RFC3339"})
			return
		}
		since = t
		sinceStr = since.UTC().Format(time.RFC3339)
	}
	limit := 20
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	gaps, err := d.Store.ReportGaps(r.Context(), collectiveID, since, limit)
	if err != nil {
		d.Logger.Error("demand report query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, ReportResponse{
		CollectiveScope: true,
		Since:           sinceStr,
		DistinctGaps:    len(gaps),
		Gaps:            gaps,
	})
}

// Suggestion is the FR25 per-Partner recurring-demand prompt.
type Suggestion struct {
	Pattern          string       `json:"pattern"`
	SampleQuery      string       `json:"sample_query"`
	Occurrences      int64        `json:"occurrences"`
	ProbeAllDeclined int64        `json:"probe_all_declined"`
	DiscoverEmpty    int64        `json:"discover_empty"`
	Prompt           string       `json:"prompt"`
	Action           string       `json:"action"`
	LastSeen         string       `json:"last_seen"`
	MatchingAgents   []AgentMatch `json:"matching_agents,omitempty"`
}

// SuggestionsResponse is the shape returned by /v1/suggestions.
type SuggestionsResponse struct {
	Caller         string       `json:"caller"`
	MinOccurrences int          `json:"min_occurrences"`
	Suggestions    []Suggestion `json:"suggestions"`
}

// suggestionFromGap turns a recurring per-Partner gap into an advisory prompt.
func suggestionFromGap(g Gap, matches []AgentMatch) Suggestion {
	var prompt, action string
	switch {
	case len(matches) > 0:
		names := make([]string, len(matches))
		for i, m := range matches {
			names[i] = m.Name
		}
		prompt = fmt.Sprintf(
			"You've looked for %q %d times. %d agent(s) you haven't used now match it — try %s.",
			g.SampleQuery, g.Total, len(matches), strings.Join(names, ", "))
		action = "try_agent"
	case g.ProbeAllDeclined > 0:
		prompt = fmt.Sprintf(
			"You've looked for %q %d times and no agent could handle it. You could build an agent for this in your workspace, or register interest so the collective can recruit someone.",
			g.SampleQuery, g.Total)
		action = "build_or_request"
	default:
		prompt = fmt.Sprintf(
			"You've searched for %q %d times with no match. If this is a real need, consider building an agent for it or asking whether the collective can add this capability.",
			g.SampleQuery, g.Total)
		action = "build_or_request"
	}
	return Suggestion{
		Pattern:          g.Query,
		SampleQuery:      g.SampleQuery,
		Occurrences:      g.Total,
		ProbeAllDeclined: g.ProbeAllDeclined,
		DiscoverEmpty:    g.DiscoverEmpty,
		Prompt:           prompt,
		Action:           action,
		LastSeen:         g.LastSeen,
		MatchingAgents:   matches,
	}
}

// HandleSuggestions surfaces the caller's own recurring-demand prompts (FR25).
//
//	@Summary      Personal demand suggestions
//	@Description  Returns the caller's own recurring unmet searches as actionable prompts — try a new agent, build one, or register interest.
//	@Tags         demand
//	@Produce      json
//	@Security     BearerAuth
//	@Param        min    query     int  false  "Minimum occurrences to surface (1–100, default 2)"
//	@Param        limit  query     int  false  "Max suggestions returned (1–100, default 10)"
//	@Success      200    {object}  SuggestionsResponse
//	@Router       /v1/suggestions [get]
func (d *Deps) HandleSuggestions(w http.ResponseWriter, r *http.Request) {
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
	minOcc := 2
	if v := strings.TrimSpace(r.URL.Query().Get("min")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 100 {
			minOcc = n
		}
	}
	limit := 10
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	gaps, err := d.Store.SuggestionsFor(r.Context(), collectiveID, callerID, minOcc, limit)
	if err != nil {
		d.Logger.Error("suggestions query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	suggestions := make([]Suggestion, 0, len(gaps))
	for _, g := range gaps {
		matches, err := d.Store.MatchingUnusedAgents(r.Context(), collectiveID, callerID, g.Query, 3)
		if err != nil {
			d.Logger.Warn("agent-match lookup failed", "err", err, "pattern", g.Query)
			matches = nil
		}
		suggestions = append(suggestions, suggestionFromGap(g, matches))
	}
	httpx.RespondJSON(w, http.StatusOK, SuggestionsResponse{
		Caller:         callerID,
		MinOccurrences: minOcc,
		Suggestions:    suggestions,
	})
}
