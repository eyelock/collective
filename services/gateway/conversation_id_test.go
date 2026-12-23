package main

import (
	"encoding/json"
	"testing"
)

func TestValidConversationID(t *testing.T) {
	for payload, want := range map[string]bool{
		`{"conversation_id":"6f1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"}`: true,
		`{"conversation_id":""}`:       true,
		`{"conversation_id":null}`:     true,
		`{"query":"hi"}`:               true,
		`"plain text"`:                 true,
		`{"conversation_id":"conv-1"}`: false,
		`{"conversation_id":7}`:        false,
		`{"conversation_id":"urn:uuid:6f1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"}`: false,
	} {
		if got := validConversationID(json.RawMessage(payload)); got != want {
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
