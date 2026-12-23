package main

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDeriveNotifications_GroupsOnlyByUUID(t *testing.T) {
	const conv = "6f1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	for _, tc := range []struct{ name, conversationID, wantType, wantSubject string }{
		{"uuid", conv, "ask_conversation_answered", conv},
		{"other text", "conv-1", "ask_answered", "outbox-1"},
	} {
		req, _ := json.Marshal(map[string]any{"question": "q", "conversation_id": tc.conversationID})
		got := deriveNotifications("assistant", "ok", "caller", "owner", "outbox-1", "agent", req, nil, nil)
		if len(got) != 1 || got[0].Type != tc.wantType || got[0].SubjectID != tc.wantSubject {
			t.Errorf("%s: got %+v", tc.name, got)
		}
	}
}

func TestPreviewsKeepWholeCharacters(t *testing.T) {
	long := strings.Repeat("a", 199) + "é and more"
	req, _ := json.Marshal(map[string]any{"question": long, "text": long})
	rc := &reviewContext{threadID: "t", otherParty: "p"}
	for name, got := range map[string][]derivedNotification{
		"ask":    deriveNotifications("assistant", "ok", "caller", "owner", "o", "agent", req, nil, nil),
		"review": deriveNotifications("review", "turn", "caller", "owner", "o", "agent", req, nil, rc),
		"consultancy": deriveNotifications("consultancy", "turn", "caller", "owner", "o", "agent", req,
			json.RawMessage(`{"engagement_id":"e","other_party":"p"}`), nil),
	} {
		if len(got) != 1 || !utf8.ValidString(got[0].Preview) || len(got[0].Preview) > previewLimit {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}
