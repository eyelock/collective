package channels

import "testing"

func TestSubject(t *testing.T) {
	tests := []struct {
		notifType string
		want      string
	}{
		{"question_received", "[Collective] You have a new question"},
		{"question_answered", "[Collective] Your question was answered"},
		{"ask_answered", "[Collective] Your agent answered an ask"},
		{"ask_conversation_answered", "[Collective] Your agent answered in a conversation"},
		{"review_opened", "[Collective] A new review thread was opened"},
		{"review_turn", "[Collective] New reply on your review thread"},
		{"review_resolved", "[Collective] A review thread was resolved"},
		{"booking_hold", "[Collective] Someone wants to book your time"},
		{"booking_confirmed", "[Collective] Your booking was confirmed"},
		{"booking_declined", "[Collective] Your booking was declined"},
		{"booking_cancelled", "[Collective] A booking was cancelled"},
		{"something_unknown", "[Collective] Notification"},
		{"", "[Collective] Notification"},
	}
	for _, tt := range tests {
		t.Run(tt.notifType, func(t *testing.T) {
			if got := Subject(tt.notifType); got != tt.want {
				t.Errorf("Subject(%q) = %q, want %q", tt.notifType, got, tt.want)
			}
		})
	}
}

func TestDeepLink(t *testing.T) {
	const base = "https://c0.collective.local"
	tests := []struct {
		name      string
		notifType string
		subjectID string
		want      string
	}{
		{"question routes to inbox", "question_received", "q-123", base + "/inbox"},
		{"answered routes to inbox", "question_answered", "q-123", base + "/inbox"},
		{"ask_answered routes to the ask thread", "ask_answered", "ask-7", base + "/collab/ask/ask-7"},
		{"ask_conversation_answered routes to the conversation page", "ask_conversation_answered", "conv-9", base + "/collab/conversation/conv-9"},
		{"review_opened routes to thread", "review_opened", "r-9", base + "/reviews/r-9"},
		{"review_turn routes to thread", "review_turn", "r-9", base + "/reviews/r-9"},
		{"review_resolved routes to thread", "review_resolved", "r-9", base + "/reviews/r-9"},
		{"unproven handles route to the profile", "external_identity_unproven", "p-1", base + "/profile?tab=integration-identities"},
		{"ended handle proofs route to the profile", "external_identity_ended", "x-1", base + "/profile?tab=integration-identities"},
		{"unknown falls back to notifications", "mystery", "x", base + "/notifications"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DeepLink(base, tt.notifType, tt.subjectID); got != tt.want {
				t.Errorf("DeepLink(%q,%q,%q) = %q, want %q", base, tt.notifType, tt.subjectID, got, tt.want)
			}
		})
	}
}
