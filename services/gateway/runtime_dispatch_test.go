package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/outbox"
)

// fakeRuntime is a seam stand-in for partnerRuntimeClient.
type fakeRuntime struct {
	resp       invokeResponse
	status     string
	err        error
	gotURL     string
	gotRequest invokeRequest
}

func (f *fakeRuntime) Invoke(_ context.Context, runtimeURL string, req invokeRequest, _ time.Duration) (invokeResponse, string, error) {
	f.gotURL = runtimeURL
	f.gotRequest = req
	return f.resp, f.status, f.err
}

func runtimeAccess(name, runtimeURL string) *registryAccessResponse {
	ar := allowedAccess(name)
	ar.Agent.RuntimeURL = runtimeURL
	ar.Agent.ResponseField = "answer"
	return ar
}

func runtimeServer(reg accessResolver, rt runtimeInvoker, ob outbox.Store) *server {
	return &server{
		logger:      discardLogger(),
		collectives: happyResolver(),
		registry:    reg,
		outbox:      ob,
		llm:         nopLLM,
		runtime:     rt,
	}
}

// --- pure helpers -----------------------------------------------------------

func TestBuildInvokeRequest(t *testing.T) {
	agent := registryAgent{ID: "agent-1", Name: "poet", RuntimeURL: "https://runtime.example"}
	req := apitypes.InteractRequest{EngagementLevel: "assistant", Payload: json.RawMessage(`{"q":"hi"}`)}
	ir := buildInvokeRequest("col-uuid", "c0", "caller-uuid", "kai", "req-1", agent, req)

	if ir.RequestID != "req-1" || ir.AgentID != "agent-1" || ir.AgentName != "poet" {
		t.Errorf("identity fields wrong: %+v", ir)
	}
	if ir.EngagementLevel != "assistant" {
		t.Errorf("engagement = %q", ir.EngagementLevel)
	}
	if ir.Caller.PartnerID != "caller-uuid" || ir.Caller.CollectiveID != "col-uuid" || ir.Caller.CollectiveSlug != "c0" {
		t.Errorf("caller wrong: %+v", ir.Caller)
	}
	if ir.Context.InteractionID != "req-1" || ir.Context.OccurredAt == "" {
		t.Errorf("context wrong: %+v", ir.Context)
	}
}

func TestRuntimeResponsePayload(t *testing.T) {
	ir := invokeResponse{
		Result:     map[string]any{"answer": "hi there"},
		Usage:      invokeUsage{Model: "m1", InputTokens: 10, OutputTokens: 5, CostUSD: 0.01, DurationMs: 42},
		Safeguards: map[string]any{"ai_declaration": "AI"},
	}
	var got map[string]any
	if err := json.Unmarshal(runtimeResponsePayload(ir, "answer"), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["answer"] != "hi there" {
		t.Errorf("answer not carried: %v", got["answer"])
	}
	if got["model"] != "m1" {
		t.Errorf("model = %v", got["model"])
	}
	tokens := got["tokens"].(map[string]any)
	if tokens["input_tokens"].(float64) != 10 || tokens["total_tokens"].(float64) != 15 {
		t.Errorf("tokens wrong: %v", tokens)
	}
	if got["cost_usd"].(float64) != 0.01 || got["duration_ms"].(float64) != 42 {
		t.Errorf("cost/duration wrong: %v %v", got["cost_usd"], got["duration_ms"])
	}
	if _, ok := got["runtime_safeguards"]; !ok {
		t.Errorf("runtime_safeguards not surfaced: %v", got)
	}
}

// --- the dispatch fork in handleInteract ------------------------------------

func TestHandleInteract_RuntimeDispatch_OK(t *testing.T) {
	reg := fakeAccessResolver{resp: runtimeAccess("poet", "https://runtime.example")}
	rt := &fakeRuntime{
		status: "ok",
		resp: invokeResponse{
			Result:     map[string]any{"answer": "roses are red"},
			Usage:      invokeUsage{Model: "mock-1", InputTokens: 3, OutputTokens: 4, CostUSD: 0.002, DurationMs: 9},
			Safeguards: map[string]any{"ai_declaration": "AI"},
		},
	}
	ob := &fakeOutboxStore{}
	s := runtimeServer(reg, rt, ob)

	rec := interact(s, vCaller, `{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{"q":"a poem"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp apitypes.InteractResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Status != "ok" {
		t.Errorf("status = %q", resp.Status)
	}
	// Dispatched to the Partner runtime, not the local path.
	if rt.gotURL != "https://runtime.example" {
		t.Errorf("runtime URL = %q", rt.gotURL)
	}
	if rt.gotRequest.AgentName != "poet" {
		t.Errorf("invoke request agent = %q", rt.gotRequest.AgentName)
	}
	// Usage recorded + gateway safeguards attached (assistant level).
	var result map[string]any
	_ = json.Unmarshal(resp.Result, &result)
	if result["model"] != "mock-1" {
		t.Errorf("usage model not recorded: %v", result)
	}
	if resp.Safeguards == nil || resp.Safeguards.AIDeclaration == "" {
		t.Errorf("gateway safeguards envelope missing")
	}
	// Partner-runtime usage is now metered: interaction.executed AND a paired
	// llm.usage ledger row (it used to emit nothing — the blind spot).
	if len(ob.events) != 2 {
		t.Fatalf("want interaction.executed + llm.usage, got %d events: %+v", len(ob.events), ob.events)
	}
	if ob.events[0].eventType != "interaction.executed" {
		t.Errorf("first event = %q, want interaction.executed", ob.events[0].eventType)
	}
	if ob.events[1].eventType != "llm.usage" {
		t.Fatalf("second event = %q, want llm.usage", ob.events[1].eventType)
	}
	var usage map[string]any
	if err := json.Unmarshal(ob.events[1].payload, &usage); err != nil {
		t.Fatalf("llm.usage payload: %v", err)
	}
	// Tokens + model from the runtime's reported usage; key_source=partner
	// (partner-hosted = partner-borne). Cost is NOT taken from the runtime's
	// self-reported cost_usd — it's priced from our own book downstream.
	if usage["key_source"] != "partner" {
		t.Errorf("key_source = %v, want partner", usage["key_source"])
	}
	if usage["model"] != "mock-1" {
		t.Errorf("metered model = %v, want mock-1", usage["model"])
	}
	if usage["input_tokens"].(float64) != 3 || usage["output_tokens"].(float64) != 4 {
		t.Errorf("metered tokens = in:%v out:%v, want 3/4", usage["input_tokens"], usage["output_tokens"])
	}
}

func TestHandleInteract_RuntimeDispatch_NonOKStatusRecorded(t *testing.T) {
	reg := fakeAccessResolver{resp: runtimeAccess("poet", "https://runtime.example")}
	rt := &fakeRuntime{status: "denied:partner_payment"}
	ob := &fakeOutboxStore{}
	s := runtimeServer(reg, rt, ob)

	rec := interact(s, vCaller, `{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{"q":"x"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	var resp apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Status != "denied:partner_payment" {
		t.Errorf("status = %q, want denied:partner_payment", resp.Status)
	}
	// Non-ok → no safeguards, error result body, still audited.
	if resp.Safeguards != nil {
		t.Errorf("safeguards should be nil on non-ok")
	}
	if len(ob.events) != 1 {
		t.Errorf("expected one outbox event, got %+v", ob.events)
	}
}

// Empty runtime_url must keep using the local path (no dispatch).
func TestHandleInteract_NoRuntimeURL_UsesLocalPath(t *testing.T) {
	reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
	rt := &fakeRuntime{status: "ok"}
	ob := &fakeOutboxStore{}
	s := runtimeServer(reg, rt, ob)

	rec := interact(s, vCaller, `{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{"q":"x"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	if rt.gotURL != "" {
		t.Errorf("runtime should not have been called, got URL %q", rt.gotURL)
	}
}
