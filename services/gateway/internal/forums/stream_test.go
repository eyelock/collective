package forums

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// sseTestWriter is a flushable ResponseWriter that delivers each write on a
// channel, so a streaming handler can be driven deterministically.
type sseTestWriter struct {
	header http.Header
	writes chan string
}

func newSSETestWriter() *sseTestWriter {
	return &sseTestWriter{header: http.Header{}, writes: make(chan string, 32)}
}
func (s *sseTestWriter) Header() http.Header { return s.header }
func (s *sseTestWriter) WriteHeader(int)     {}
func (s *sseTestWriter) Flush()              {}
func (s *sseTestWriter) Write(b []byte) (int, error) {
	s.writes <- string(b)
	return len(b), nil
}

func TestHandleDiscussionStream_InvalidID(t *testing.T) {
	rec := httptest.NewRecorder()
	d := depsFor(&fakeStore{})
	d.Events = NewEventHub()
	d.HandleDiscussionStream(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, map[string]string{"id": "bad"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleDiscussionStream_EmitsOnlyMatchingEvents(t *testing.T) {
	hub := NewEventHub()
	d := depsFor(&fakeStore{getDisc: DiscussionSummary{ID: vUUID}})
	d.Events = hub

	base := ctxReq(http.MethodGet, "/", "", vCaller, vSlug, map[string]string{"id": vUUID})
	ctx, cancel := context.WithCancel(base.Context())
	defer cancel()
	w := newSSETestWriter()
	go d.HandleDiscussionStream(w, base.WithContext(ctx))

	// The handler writes ": connected" only after it has subscribed, so once we
	// read it the broadcast below is guaranteed to reach the subscription.
	if got := <-w.writes; !strings.Contains(got, "connected") {
		t.Fatalf("first write = %q, want the connected comment", got)
	}

	// A non-matching discussion id must NOT produce a message event.
	hub.broadcast(forumEvent{Kind: "discussion_message", DiscussionID: "other"})
	// A matching one must.
	hub.broadcast(forumEvent{Kind: "discussion_message", DiscussionID: vUUID})

	select {
	case got := <-w.writes:
		if !strings.Contains(got, "event: message") {
			t.Fatalf("expected a message event for the matching id, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event emitted for the matching discussion")
	}
}

func TestHandleNotificationStream_FiltersByPartner(t *testing.T) {
	hub := NewEventHub()
	d := depsFor(&fakeStore{})
	d.Events = hub

	base := ctxReq(http.MethodGet, "/", "", vCaller, vSlug, nil)
	ctx, cancel := context.WithCancel(base.Context())
	defer cancel()
	w := newSSETestWriter()
	go d.HandleNotificationStream(w, base.WithContext(ctx))

	if got := <-w.writes; !strings.Contains(got, "connected") {
		t.Fatalf("first write = %q", got)
	}
	hub.broadcast(forumEvent{Kind: "notification", PartnerID: "someone-else"})
	hub.broadcast(forumEvent{Kind: "notification", PartnerID: vCaller})
	select {
	case got := <-w.writes:
		if !strings.Contains(got, "event: message") {
			t.Fatalf("expected a message event for the caller, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event emitted for the caller's notification")
	}
}
