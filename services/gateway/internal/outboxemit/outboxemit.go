// Package outboxemit writes the outbox events behind interaction.executed and
// llm.usage (ADR-0117 §4) — extracted from the gateway's *server (ADR-0176
// Tier 0) so the emission mechanics don't require importing package main.
// Deliberately duck-typed: Agent and Usage mirror only the fields this
// package touches, so it depends on no gateway domain type.
package outboxemit

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

// OutboxWriter is the storage seam this package needs — the same shape as
// the gateway's own outboxStore interface.
type OutboxWriter interface {
	InsertOutbox(ctx context.Context, id, collectiveID, eventType string, payloadJSON []byte) error
}

// Agent is the minimal agent shape emitOutbox/emitLLMUsage read.
type Agent struct {
	ID, Name, OwnerPartner, OwnerScope string
}

// AttributedOwner is the owner_partner stamped on the interaction / usage
// row. For a partner-owned agent it is the agent's owner (today's model).
// For a collective-owned agent (ADR-0094) there is no partner owner, so cost
// follows the CALLER (Decided 2026-06-07): the calling partner is stamped,
// keeping the denormalised owner_partner NOT NULL and the per-(user,agent)
// usage projection meaningful without a sentinel id.
func AttributedOwner(agent Agent, callerID string) string {
	if agent.OwnerScope == "collective" || agent.OwnerPartner == "" {
		return callerID
	}
	return agent.OwnerPartner
}

// TokenUsage mirrors LLMTokenUsage's fields.
type TokenUsage struct {
	Input, CacheWrite, CacheRead, Output int
}

// Usage mirrors the LLM spend fields emitLLMUsage records.
type Usage struct {
	Vendor, Model, KeySource string
	Tokens                   TokenUsage

	// RoutedSkillID/RoutingEvalID/RoutingDial (ADR-0159 slice 1, issue #500)
	// are the dispatch trace: present ONLY when the skill-routing tier
	// actually chose this dispatch's model.
	RoutedSkillID string
	RoutingEvalID string
	RoutingDial   string

	// CounterfactualVendor/Model (ADR-0159 §6, issue #505) are what the Static
	// ladder would have resolved to without the skill-routing tier. Set only on
	// routed dispatches; they are the projected-saving substrate.
	CounterfactualVendor string
	CounterfactualModel  string

	// Calls, when non-empty, are the per-model-call usages of a bounded tool
	// loop (collective #989): EmitLLMUsage writes one llm.usage row for each,
	// instead of one row for the aggregate.
	Calls []Usage
}

// CounterfactualEstimator estimates the output tokens the counterfactual
// model would have produced for a routed skill, and names the estimator used,
// so a displayed saving is always reconstructable (ADR-0159 §6).
type CounterfactualEstimator func(ctx context.Context, skillID, model string, servedOutputTokens int64) (tokens int64, estimator string)

// Emitter writes outbox events on behalf of a caller that has an
// OutboxWriter and a logger — the narrow slice of *server these two emit
// functions actually needed.
type Emitter struct {
	Outbox OutboxWriter
	Logger *slog.Logger
	// Counterfactual, when set, adds the estimated counterfactual output
	// tokens (and the estimator that produced them) to routed llm.usage
	// events. Nil omits only the estimate, never the event.
	Counterfactual CounterfactualEstimator
	// TestPayer, when set, marks what is written as a test of the agent
	// EvalRunID names the eval run of a test, which is how the run's cost is
	// read from the ledger. Recorded, when set, is called for each usage record
	// written.
	EvalRunID string
	Recorded  func()
	// (ADR-0177 §4): the interaction is tagged, so it never counts as live use,
	// and its spend is recorded as eval spend with no routing trace. It is who
	// pays for the run (ADR-0156 §4): "member" names the caller as the spend's
	// owner, "collective" names no owner.
	TestPayer string
}

// EmitOutbox writes one outbox event of eventType (e.g. interaction.executed)
// and, when usage is non-nil and status is "ok" (or the usage lists calls already
// paid for, as a failed tool loop does), a paired llm.usage event.
// Best-effort on the usage leg: a metering miss must never fail the caller's
// own event, so its errors are logged, not propagated.
func (e *Emitter) EmitOutbox(
	ctx context.Context,
	collectiveID string,
	eventType string,
	agent Agent,
	callerID string,
	engagementLevel string,
	requestPayload json.RawMessage,
	responsePayload json.RawMessage,
	status string,
	safeguards any,
	usage *Usage,
) (string, error) {
	id := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)

	payload := map[string]any{
		"outbox_id":        id,
		"collective_id":    collectiveID,
		"caller_partner":   callerID,
		"agent_id":         agent.ID,
		"agent_name":       agent.Name,
		"owner_partner":    AttributedOwner(agent, callerID),
		"engagement_level": engagementLevel,
		"status":           status,
		"request_payload":  requestPayload,
		"response_payload": responsePayload,
		"occurred_at":      occurredAt,
	}
	if safeguards != nil {
		payload["safeguards"] = safeguards
	}
	if e.TestPayer != "" {
		payload["test"] = true
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if err := e.Outbox.InsertOutbox(ctx, id, collectiveID, eventType, payloadJSON); err != nil {
		return "", err
	}
	e.Logger.Info("outbox emitted", "id", id, "type", eventType, "agent", agent.Name, "status", status)
	if usage != nil && (status == "ok" || len(usage.Calls) > 0) {
		e.EmitLLMUsage(ctx, collectiveID, id, agent, callerID, occurredAt, usage)
	}
	return id, nil
}

// EmitLLMUsage records one LLM spend row to the ledger via a dedicated
// llm.usage outbox event (ADR-0117 §4), paired with the interaction.executed
// event it rides alongside (interaction_id links them). Best-effort: a
// metering miss must never fail the interaction, so errors are logged, not
// propagated.
func (e *Emitter) EmitLLMUsage(ctx context.Context, collectiveID, interactionID string, agent Agent, callerID, occurredAt string, usage *Usage) {
	if len(usage.Calls) > 0 {
		for i := range usage.Calls {
			c := usage.Calls[i]
			c.Calls = nil
			e.EmitLLMUsage(ctx, collectiveID, interactionID, agent, callerID, occurredAt, &c)
		}
		return
	}
	id := uuid.New().String()
	payload := map[string]any{
		"outbox_id":          id,
		"collective_id":      collectiveID,
		"source":             "gateway",
		"vendor":             usage.Vendor,
		"model":              usage.Model,
		"key_source":         usage.KeySource,
		"input_tokens":       usage.Tokens.Input,
		"cache_write_tokens": usage.Tokens.CacheWrite,
		"cache_read_tokens":  usage.Tokens.CacheRead,
		"output_tokens":      usage.Tokens.Output,
		"interaction_id":     interactionID,
		"caller_partner":     callerID,
		"agent_id":           agent.ID,
		"owner_partner":      AttributedOwner(agent, callerID),
		"occurred_at":        occurredAt,
	}
	if e.TestPayer != "" {
		payload["source"], payload["eval_kind"] = "eval", "agent"
		payload["payer"] = e.TestPayer
		if e.EvalRunID != "" {
			payload["eval_run_id"] = e.EvalRunID
		}
		// The cost split bills an agent's owner by owner_partner, so a test
		// names whoever pays for it, not the owner of the agent.
		payload["owner_partner"] = ""
		if e.TestPayer == "member" {
			payload["owner_partner"] = callerID
		}
	}
	// The dispatch trace stays absent on every non-routed llm.usage event, so
	// those events remain byte-identical to before ADR-0159 slice 1. A test
	// carries none either: it is not part of the routing statistics.
	if usage.RoutedSkillID != "" && e.TestPayer == "" {
		payload["routed_skill_id"] = usage.RoutedSkillID
		payload["routing_eval_id"] = usage.RoutingEvalID
		payload["routing_dial"] = usage.RoutingDial
		// ADR-0159 §6 (issue #505): what the Static ladder would have resolved
		// to, plus an ESTIMATED output-token count for that model and the
		// estimator that produced it, so a saving is never magic.
		if usage.CounterfactualVendor != "" {
			payload["counterfactual_vendor"] = usage.CounterfactualVendor
			payload["counterfactual_model"] = usage.CounterfactualModel
			if e.Counterfactual != nil {
				estTokens, estimator := e.Counterfactual(ctx, usage.RoutedSkillID, usage.CounterfactualModel, int64(usage.Tokens.Output))
				payload["counterfactual_output_tokens_est"] = estTokens
				payload["counterfactual_output_estimator"] = estimator
			}
		}
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		e.Logger.Error("llm.usage marshal failed", "err", err)
		return
	}
	if err := e.Outbox.InsertOutbox(ctx, id, collectiveID, "llm.usage", payloadJSON); err != nil {
		e.Logger.Error("llm.usage emit failed", "err", err, "interaction", interactionID)
		return
	}
	if e.Recorded != nil {
		e.Recorded()
	}
}
