package channels

// Subject is the human-readable subject/title for a notification type, shared
// by the adapters that need a headline (email subject line, Slack bold lead).
func Subject(notifType string) string {
	switch notifType {
	case "question_received":
		return "[Collective] You have a new question"
	case "question_answered":
		return "[Collective] Your question was answered"
	case "ask_answered":
		// ADR-0074 C2 — "your agent handled something while you were away".
		return "[Collective] Your agent answered an ask"
	case "ask_conversation_answered":
		// ADR-0078 — the same identity moment, but the turns of one conversation
		// collapse to a single living notification.
		return "[Collective] Your agent answered in a conversation"
	case "review_opened":
		return "[Collective] A new review thread was opened"
	case "review_turn":
		return "[Collective] New reply on your review thread"
	case "review_resolved":
		return "[Collective] A review thread was resolved"
	case "external_identity_code":
		return "[Collective] Your code to prove a handle"
	case "external_identity_ended":
		return "[Collective] A handle must be proven again"
	case "booking_hold":
		return "[Collective] Someone wants to book your time"
	case "booking_confirmed":
		return "[Collective] Your booking was confirmed"
	case "booking_declined":
		return "[Collective] Your booking was declined"
	case "booking_cancelled":
		return "[Collective] A booking was cancelled"
	default:
		return "[Collective] Notification"
	}
}

// DeepLink builds the web-UI URL a notification should point at. The drain loop
// computes it once per delivery and stores it on the DeliveryRequest so every
// adapter links to the same place (the "conversations are not silos" property).
func DeepLink(webBase, notifType, subjectID string) string {
	switch notifType {
	case "question_received", "question_answered":
		return webBase + "/inbox"
	case "ask_answered":
		// subjectID is the ask's interaction outbox-id; the thread lives at
		// /collab/ask/{id} (ADR-0074 identity-moment surface).
		return webBase + "/collab/ask/" + subjectID
	case "ask_conversation_answered":
		// subjectID is the conversation_id; the stitched thread lives at
		// /collab/conversation/{id} (ADR-0078).
		return webBase + "/collab/conversation/" + subjectID
	case "review_opened", "review_turn", "review_resolved":
		return webBase + "/reviews/" + subjectID
	case "external_identity_unproven", "external_identity_ended":
		return webBase + "/profile?tab=integration-identities"
	default:
		return webBase + "/notifications"
	}
}
