package outboxemit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
)

type capturedEvent struct {
	id, collectiveID, eventType string
	payload                     json.RawMessage
}

type fakeOutboxWriter struct {
	err    error
	events []capturedEvent
}

func (f *fakeOutboxWriter) InsertOutbox(_ context.Context, id, collectiveID, eventType string, payloadJSON []byte) error {
	if f.err != nil {
		return f.err
	}
	f.events = append(f.events, capturedEvent{id, collectiveID, eventType, payloadJSON})
	return nil
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestAttributedOwner(t *testing.T) {
	cases := []struct {
		name  string
		agent Agent
		want  string
	}{
		{"partner-owned falls to the owner", Agent{OwnerScope: "partner", OwnerPartner: "owner-1"}, "owner-1"},
		{"collective-owned falls to the caller", Agent{OwnerScope: "collective", OwnerPartner: ""}, "caller-1"},
		{"empty owner falls to the caller regardless of scope", Agent{OwnerScope: "partner", OwnerPartner: ""}, "caller-1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AttributedOwner(c.agent, "caller-1"); got != c.want {
				t.Errorf("AttributedOwner = %q, want %q", got, c.want)
			}
		})
	}
}

func TestEmitOutbox_WritesEventAndPairedUsage(t *testing.T) {
	ob := &fakeOutboxWriter{}
	e := &Emitter{Outbox: ob, Logger: discardLogger()}

	id, err := e.EmitOutbox(context.Background(), "c0", "interaction.executed",
		Agent{ID: "agent-1", Name: "Concierge", OwnerScope: "collective"},
		"caller-1", "assistant", json.RawMessage(`{"q":"hi"}`), json.RawMessage(`{"a":"hello"}`),
		"ok", nil, &Usage{Vendor: "anthropic", Model: "sonnet", Tokens: TokenUsage{Input: 10, Output: 20}})
	if err != nil {
		t.Fatalf("EmitOutbox: %v", err)
	}
	if id == "" {
		t.Fatal("expected a non-empty outbox id")
	}
	if len(ob.events) != 2 {
		t.Fatalf("events = %d, want 2 (interaction.executed + llm.usage)", len(ob.events))
	}
	if ob.events[0].eventType != "interaction.executed" {
		t.Errorf("first event type = %q, want interaction.executed", ob.events[0].eventType)
	}
	if ob.events[1].eventType != "llm.usage" {
		t.Errorf("second event type = %q, want llm.usage", ob.events[1].eventType)
	}
	var usagePayload map[string]any
	if err := json.Unmarshal(ob.events[1].payload, &usagePayload); err != nil {
		t.Fatalf("unmarshal llm.usage payload: %v", err)
	}
	if usagePayload["interaction_id"] != id {
		t.Errorf("llm.usage interaction_id = %v, want %v (must link to the paired event)", usagePayload["interaction_id"], id)
	}
	if usagePayload["owner_partner"] != "caller-1" {
		t.Errorf("owner_partner = %v, want caller-1 (collective-owned agent bills the caller)", usagePayload["owner_partner"])
	}
}

func TestEmitOutbox_NoUsageEventWhenStatusNotOK(t *testing.T) {
	ob := &fakeOutboxWriter{}
	e := &Emitter{Outbox: ob, Logger: discardLogger()}

	_, err := e.EmitOutbox(context.Background(), "c0", "interaction.executed", Agent{ID: "a1"}, "caller-1",
		"assistant", nil, nil, "denied", nil, &Usage{Vendor: "anthropic"})
	if err != nil {
		t.Fatalf("EmitOutbox: %v", err)
	}
	if len(ob.events) != 1 {
		t.Fatalf("events = %d, want 1 (usage must not fire on a non-ok status)", len(ob.events))
	}
}

func TestEmitOutbox_NoUsageEventWhenUsageNil(t *testing.T) {
	ob := &fakeOutboxWriter{}
	e := &Emitter{Outbox: ob, Logger: discardLogger()}

	_, err := e.EmitOutbox(context.Background(), "c0", "interaction.executed", Agent{ID: "a1"}, "caller-1",
		"assistant", nil, nil, "ok", nil, nil)
	if err != nil {
		t.Fatalf("EmitOutbox: %v", err)
	}
	if len(ob.events) != 1 {
		t.Fatalf("events = %d, want 1 (no usage supplied, nothing to meter)", len(ob.events))
	}
}

func TestEmitOutbox_InsertFailurePropagates(t *testing.T) {
	ob := &fakeOutboxWriter{err: errors.New("insert failed")}
	e := &Emitter{Outbox: ob, Logger: discardLogger()}

	_, err := e.EmitOutbox(context.Background(), "c0", "interaction.executed", Agent{ID: "a1"}, "caller-1",
		"assistant", nil, nil, "ok", nil, nil)
	if err == nil {
		t.Fatal("expected the outbox write error to propagate")
	}
}

func TestEmitLLMUsage_BestEffort_InsertFailureDoesNotPanic(t *testing.T) {
	ob := &fakeOutboxWriter{err: errors.New("down")}
	e := &Emitter{Outbox: ob, Logger: discardLogger()}

	// Must not panic or return an error — metering is best-effort.
	e.EmitLLMUsage(context.Background(), "c0", "interaction-1", Agent{ID: "a1"}, "caller-1", "2026-07-12T00:00:00Z", &Usage{Vendor: "anthropic"})
}

// TestEmitLLMUsage_CounterfactualFields pins ADR-0159 §6 (issue #505): the
// projected-saving fields ride only on routed llm.usage events, and the
// estimate comes from the injected estimator.
func TestEmitLLMUsage_CounterfactualFields(t *testing.T) {
	usagePayload := func(t *testing.T, e *Emitter, ob *fakeOutboxWriter, u *Usage) map[string]any {
		t.Helper()
		e.EmitLLMUsage(context.Background(), "c0", "interaction-1", Agent{ID: "a1"}, "caller-1", "2026-07-12T00:00:00Z", u)
		if len(ob.events) != 1 {
			t.Fatalf("events = %d, want 1", len(ob.events))
		}
		var p map[string]any
		if err := json.Unmarshal(ob.events[0].payload, &p); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return p
	}
	routed := func() *Usage {
		return &Usage{Vendor: "anthropic", Model: "haiku", Tokens: TokenUsage{Output: 40},
			RoutedSkillID: "skill-1", RoutingEvalID: "eval-1", RoutingDial: "pre_classify",
			CounterfactualVendor: "anthropic", CounterfactualModel: "sonnet"}
	}

	t.Run("non-routed event carries no counterfactual or trace fields", func(t *testing.T) {
		ob := &fakeOutboxWriter{}
		u := routed()
		u.RoutedSkillID = "" // routing did not choose this model
		p := usagePayload(t, &Emitter{Outbox: ob, Logger: discardLogger()}, ob, u)
		for _, k := range []string{"routed_skill_id", "counterfactual_vendor", "counterfactual_model", "counterfactual_output_tokens_est", "counterfactual_output_estimator"} {
			if _, ok := p[k]; ok {
				t.Errorf("non-routed llm.usage has %q; must stay byte-identical to pre-routing events", k)
			}
		}
	})

	t.Run("routed event with estimator carries the full counterfactual", func(t *testing.T) {
		ob := &fakeOutboxWriter{}
		var gotSkill, gotModel string
		var gotServed int64
		e := &Emitter{Outbox: ob, Logger: discardLogger(),
			Counterfactual: func(_ context.Context, skillID, model string, served int64) (int64, string) {
				gotSkill, gotModel, gotServed = skillID, model, served
				return 55, "historical_mean"
			}}
		p := usagePayload(t, e, ob, routed())
		if p["counterfactual_vendor"] != "anthropic" || p["counterfactual_model"] != "sonnet" {
			t.Errorf("counterfactual vendor/model = %v/%v, want anthropic/sonnet", p["counterfactual_vendor"], p["counterfactual_model"])
		}
		if p["counterfactual_output_tokens_est"] != float64(55) || p["counterfactual_output_estimator"] != "historical_mean" {
			t.Errorf("estimate = %v via %v, want 55 via historical_mean", p["counterfactual_output_tokens_est"], p["counterfactual_output_estimator"])
		}
		if gotSkill != "skill-1" || gotModel != "sonnet" || gotServed != 40 {
			t.Errorf("estimator called with (%q, %q, %d), want (skill-1, sonnet, 40)", gotSkill, gotModel, gotServed)
		}
	})

	t.Run("routed event without estimator omits only the estimate", func(t *testing.T) {
		ob := &fakeOutboxWriter{}
		p := usagePayload(t, &Emitter{Outbox: ob, Logger: discardLogger()}, ob, routed())
		if p["counterfactual_model"] != "sonnet" {
			t.Errorf("counterfactual_model = %v, want sonnet", p["counterfactual_model"])
		}
		if _, ok := p["counterfactual_output_tokens_est"]; ok {
			t.Error("estimate present with no estimator configured")
		}
	})
}

func TestEmitOutbox_ToolLoopWritesOneUsageRowPerCall(t *testing.T) {
	ob := &fakeOutboxWriter{}
	e := &Emitter{Outbox: ob, Logger: discardLogger()}
	calls := []Usage{
		{Vendor: "anthropic", Model: "m", Tokens: TokenUsage{Input: 1, Output: 2}},
		{Vendor: "anthropic", Model: "m", Tokens: TokenUsage{Input: 3, Output: 4}},
		{Vendor: "anthropic", Model: "m", Tokens: TokenUsage{Input: 5, Output: 6}},
	}
	id, err := e.EmitOutbox(context.Background(), "c0", "interaction.executed",
		Agent{ID: "a", Name: "n", OwnerPartner: "o"}, "caller", "assistant",
		json.RawMessage(`{}`), json.RawMessage(`{}`), "ok", nil,
		&Usage{Vendor: "anthropic", Model: "m", Tokens: TokenUsage{Input: 9, Output: 12}, Calls: calls})
	if err != nil {
		t.Fatal(err)
	}
	if len(ob.events) != 4 {
		t.Fatalf("events = %d, want 4 (interaction + 3 llm.usage)", len(ob.events))
	}
	seen := map[string]bool{}
	for i, ev := range ob.events[1:] {
		var p map[string]any
		_ = json.Unmarshal(ev.payload, &p)
		if ev.eventType != "llm.usage" || p["interaction_id"] != id {
			t.Errorf("event %d: type=%s interaction_id=%v", i, ev.eventType, p["interaction_id"])
		}
		if p["input_tokens"] != float64(calls[i].Tokens.Input) {
			t.Errorf("row %d input_tokens = %v, want its own call's %d", i, p["input_tokens"], calls[i].Tokens.Input)
		}
		seen[ev.id] = true
	}
	if len(seen) != 3 {
		t.Errorf("want 3 distinct ledger row ids, got %d", len(seen))
	}
}
