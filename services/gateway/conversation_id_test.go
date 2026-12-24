package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestValidPayloadConversationID(t *testing.T) {
	for payload, want := range map[string]bool{
		`{"conversation_id":"6f1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"}`: true,
		`{"conversation_id":""}`:                                     true,
		`{"conversation_id":null}`:                                   true,
		`{"query":"hi"}`:                                             true,
		`"plain text"`:                                               true,
		`{"conversation_id":"conv-1"}`:                               false,
		`{"conversation_id":7}`:                                      false,
		`{"conversation_id":"urn:uuid:6f1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"}`: false,
	} {
		if got := validPayloadConversationID(json.RawMessage(payload)); got != want {
			t.Errorf("%s: got %v, want %v", payload, got, want)
		}
	}
}

func TestRuntimeResponsePayload_LeavesPendingIDToTheGate(t *testing.T) {
	for _, field := range []string{"answer", "pending_id"} {
		ir := invokeResponse{Result: map[string]any{"pending_id": "job-7", "result": "done", "answer": "hi"}}
		var got map[string]any
		if err := json.Unmarshal(runtimeResponsePayload(ir, field), &got); err != nil {
			t.Fatal(err)
		}
		if _, ok := got["pending_id"]; ok || got["answer"] != "hi" {
			t.Errorf("response field %s: got %v", field, got)
		}
	}
}

// The Concierge path stores a payload and records it on confirmation, so it
// holds to the same rule as POST /v1/interactions.
func TestConciergeHandoff_ValidatesPayloadConversationID(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"

	fc := &fakeConfirmationStore{}
	rec := checkReq(confirmationServer(nil, fc), vCaller,
		`{"agent_id":"`+vUUID+`","conversation_id":"conv-1","payload":{"conversation_id":"conv-1"}}`)
	if rec.Code != http.StatusBadRequest || fc.created != nil {
		t.Errorf("check: status = %d, created = %v, want 400 and no row", rec.Code, fc.created)
	}

	fc = &fakeConfirmationStore{
		rec: &confirmationRecord{
			ID: id, RequesterPartner: vCaller, Status: "pending", EngagementLevel: "assistant",
			RequestPayload: json.RawMessage(`{"conversation_id":"conv-1"}`), AgentSnapshot: jokeSnapshot(t),
		},
		confirmN: 1,
	}
	s := confirmationServer(nil, fc)
	s.outbox = &fakeOutboxStore{}
	if rec := decideReq(s, vCaller, id, "confirm"); rec.Code != http.StatusBadRequest {
		t.Errorf("confirm: status = %d, want 400", rec.Code)
	}
}
