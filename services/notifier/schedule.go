// schedule.go — booking → notification projection (ADR-0162 S1, riding the
// ADR-0122 one-model). The gateway writes schedule_events in the same tx as
// the booking write (recipient computed there — only the handler knows the
// counterparty); schedule_store.go drains them into notifications + channel
// deliveries.
package main

// scheduleConsumerName is the schedule feed's row in notifier_checkpoint.
const scheduleConsumerName = "notifier-schedule"

// scheduleNotificationType maps a schedule_events.event_type to its
// notification_type. Pure function so the vocabulary is testable.
// Unknown types map to "" (skip) — the projection must not crash on a feed
// row written by a newer gateway.
func scheduleNotificationType(eventType string) string {
	switch eventType {
	case "hold":
		// The hold awaiting confirmation — the bookee's inbox item (ADR-0122);
		// the preview carries the booking's purpose markdown.
		return "booking_hold"
	case "confirmed":
		return "booking_confirmed"
	case "declined":
		return "booking_declined"
	case "cancelled":
		return "booking_cancelled"
	case "escalated":
		// The requester demanded a human (ADR-0162 §2 S5) — the bookee's
		// attention is exactly what the fail-open invariant needs to surface.
		return "booking_escalated"
	}
	return ""
}
