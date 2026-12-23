// Phase 3 #4 — discussion-forum notification fan-out (ADR-0051 §4).
//
// The gateway computes a forum message's audience at post time and emits a
// discussion.message event; the logger lands it in discussion_message_events
// with the recipient set. This projection turns each feed row into one
// idempotent notification per recipient — keeping the notifier a dumb
// per-recipient fan-out that reads a feed, never the forum domain tables.
package main

import (
	"encoding/json"
)

// discussionRecipient is one entry in a discussion.message event's recipient
// set: a Partner to notify and why ("message" — a new post in a thread they
// follow/participate in; "mention" — they were @mentioned).
type discussionRecipient struct {
	PartnerID string `json:"partner_id"`
	Type      string `json:"type"`
}

// deriveDiscussionNotifications expands one feed row's recipient set into
// per-recipient notifications. Pure — no DB — so the fan-out is unit-testable.
// notification_type is discussion_message / discussion_mention; subject_id is
// the discussion id (ADR-0022 idempotency holds via the unique index).
func deriveDiscussionNotifications(recipientsJSON []byte, discussionID, preview string) []derivedNotification {
	var rs []discussionRecipient
	if err := json.Unmarshal(recipientsJSON, &rs); err != nil {
		return nil
	}
	out := make([]derivedNotification, 0, len(rs))
	for _, r := range rs {
		if r.PartnerID == "" {
			continue
		}
		typ := "discussion_message"
		if r.Type == "mention" {
			typ = "discussion_mention"
		}
		out = append(out, derivedNotification{
			RecipientPartner: r.PartnerID,
			Type:             typ,
			SubjectID:        discussionID,
			Preview:          preview,
		})
	}
	return out
}
