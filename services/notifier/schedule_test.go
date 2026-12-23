package main

import "testing"

// The event_type → notification_type vocabulary is the schedule projection's
// contract with the gateway feed writer and the web inbox renderer.
func TestScheduleNotificationType(t *testing.T) {
	cases := map[string]string{
		"hold":      "booking_hold",
		"confirmed": "booking_confirmed",
		"declined":  "booking_declined",
		"cancelled": "booking_cancelled",
		"escalated": "booking_escalated", // ADR-0162 S5: ask-for-a-human
		"expired":   "",                  // no feed row is written for lazy expiry in S1
		"":          "",
	}
	for in, want := range cases {
		if got := scheduleNotificationType(in); got != want {
			t.Errorf("scheduleNotificationType(%q) = %q, want %q", in, got, want)
		}
	}
}
