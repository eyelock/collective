package forums

import (
	"context"
	"testing"
	"time"
)

func TestDecodeForumNotify(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    forumEvent
		ok      bool
	}{
		{"discussion message", `{"type":"discussion_message","discussion_id":"d1"}`, forumEvent{Kind: "discussion_message", DiscussionID: "d1"}, true},
		{"notification", `{"type":"notification","partner_id":"p1"}`, forumEvent{Kind: "notification", PartnerID: "p1"}, true},
		{"unrelated type dropped", `{"type":"inbox","partner_id":"p1"}`, forumEvent{}, false},
		{"malformed dropped", `not json`, forumEvent{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := decodeForumNotify(c.payload)
			if ok != c.ok || got != c.want {
				t.Errorf("decodeForumNotify(%q) = %+v,%v want %+v,%v", c.payload, got, ok, c.want, c.ok)
			}
		})
	}
}

func TestForumEventHub_FanOutAndUnsubscribe(t *testing.T) {
	hub := NewEventHub()
	ch1, unsub1 := hub.subscribe()
	ch2, unsub2 := hub.subscribe()

	ev := forumEvent{Kind: "discussion_message", DiscussionID: "d1"}
	hub.broadcast(ev)
	for i, ch := range []<-chan forumEvent{ch1, ch2} {
		select {
		case got := <-ch:
			if got != ev {
				t.Errorf("sub %d got %+v, want %+v", i, got, ev)
			}
		default:
			t.Errorf("sub %d received nothing", i)
		}
	}

	// After unsubscribe, that subscriber's channel is closed and no longer fed.
	unsub1()
	hub.broadcast(forumEvent{Kind: "notification", PartnerID: "p1"})
	if _, open := <-ch1; open {
		t.Error("unsubscribed channel should be closed")
	}
	select {
	case got := <-ch2:
		if got.PartnerID != "p1" {
			t.Errorf("live sub got %+v", got)
		}
	default:
		t.Error("live sub should still receive after the other unsubscribed")
	}
	unsub2()
}

// TestListenEventsOnce_BadDSNFailsFast exercises listenEventsOnce's pgx.Connect
// error path without a live database — a malformed DSN fails synchronously in
// pgconn.ParseConfig, before any network dial.
func TestListenEventsOnce_BadDSNFailsFast(t *testing.T) {
	err := listenEventsOnce(context.Background(), "not a valid dsn", NewEventHub(), discardLogger())
	if err == nil {
		t.Fatal("expected a parse error for a malformed DSN, got nil")
	}
}

// TestListenEvents_RetriesThenStopsOnCancel drives the reconnect loop: the bad
// DSN fails immediately, ListenEvents logs+backs off, and the loop exits as
// soon as ctx is cancelled instead of waiting out the full backoff.
func TestListenEvents_RetriesThenStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		ListenEvents(ctx, "not a valid dsn", NewEventHub(), discardLogger())
		close(done)
	}()
	// Let it fail at least once and enter the backoff select before cancelling.
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ListenEvents did not return promptly after ctx cancellation")
	}
}

func TestForumEventHub_SlowConsumerDropsNotBlocks(t *testing.T) {
	hub := NewEventHub()
	_, unsub := hub.subscribe() // never drained
	defer unsub()
	// Broadcasting far past the buffer must not block the listener.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			hub.broadcast(forumEvent{Kind: "discussion_message", DiscussionID: "d"})
		}
		close(done)
	}()
	<-done
}
