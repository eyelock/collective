package main

import "testing"

func TestDeriveDiscussionNotifications(t *testing.T) {
	t.Run("fans out per recipient with type-mapped notification", func(t *testing.T) {
		js := []byte(`[
			{"partner_id":"p1","type":"message"},
			{"partner_id":"p2","type":"mention"}
		]`)
		got := deriveDiscussionNotifications(js, "d1", "hello")
		if len(got) != 2 {
			t.Fatalf("want 2, got %d", len(got))
		}
		if got[0].Type != "discussion_message" || got[0].SubjectID != "d1" || got[0].Preview != "hello" {
			t.Errorf("first wrong: %+v", got[0])
		}
		if got[1].Type != "discussion_mention" || got[1].RecipientPartner != "p2" {
			t.Errorf("second wrong: %+v", got[1])
		}
	})
	t.Run("skips blank partner ids", func(t *testing.T) {
		got := deriveDiscussionNotifications([]byte(`[{"partner_id":"","type":"message"}]`), "d1", "x")
		if len(got) != 0 {
			t.Fatalf("want 0, got %d", len(got))
		}
	})
	t.Run("bad json yields nothing", func(t *testing.T) {
		if got := deriveDiscussionNotifications([]byte(`not json`), "d1", "x"); got != nil {
			t.Fatalf("want nil, got %+v", got)
		}
	})
	t.Run("unknown type defaults to message", func(t *testing.T) {
		got := deriveDiscussionNotifications([]byte(`[{"partner_id":"p1","type":"weird"}]`), "d1", "x")
		if len(got) != 1 || got[0].Type != "discussion_message" {
			t.Fatalf("got %+v", got)
		}
	})
}
