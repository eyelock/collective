// handlers_stream.go — browser-facing SSE relays for live forum + notification
// updates (ADR-0141, Slice 1b). Web is a DB-less presentation tier, so it can't
// LISTEN itself; instead each browser SSE connection is relayed 1:1 to a gateway
// SSE stream carrying the user's bearer (the gateway holds the LISTEN + fan-out).
// The stream carries signal-only pings; the browser fetches the actual content
// from the 1a since-cursor endpoints on each ping.
package main

import (
	"net/http"
	"net/url"
	"time"

	"github.com/eyelock/collective/libs/svcclient"
)

func (s *server) handleDiscussionStreamRelay(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	discussionID := r.PathValue("id")
	s.relaySSE(w, r, "/v1/discussions/"+url.PathEscape(discussionID)+"/stream", sess)
}

func (s *server) handleNotificationStreamRelay(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.relaySSE(w, r, "/v1/notifications/stream", sess)
}

// relaySSE opens the upstream gateway SSE stream as the user and pipes it to the
// browser, flushing each chunk. Returns (closing the upstream) when either side
// disconnects. A non-200 upstream is surfaced as an error before any stream
// headers are written, so the browser's EventSource errors and HTMX falls back
// to polling.
func (s *server) relaySSE(w http.ResponseWriter, r *http.Request, gwPath string, sess *session) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	// Clear web's server WriteTimeout for this long-lived response (mirrors the
	// concierge handler). Best-effort.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	resp, err := s.gateway.Stream(r.Context(), gwPath, svcclient.Identity{Bearer: sess.AccessToken})
	if err != nil {
		http.Error(w, "stream unavailable", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		http.Error(w, "stream rejected", resp.StatusCode)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	buf := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			flusher.Flush()
		}
		if rerr != nil {
			return
		}
	}
}
