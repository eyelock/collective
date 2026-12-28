package main

import (
	"context"
	"net/http"
	"time"
)

// A page action can wait on a model, which often takes longer than the server's
// WriteTimeout.

// slowReplyTimeout is how long a page action may take to reply: the gateway's
// bound on one agent run (2 minutes) and the time both services need to answer.
const slowReplyTimeout = 2*time.Minute + 20*time.Second

type replyControllerKey struct{}

// withReplyController lets a gateway call reach its page's response deadline.
func withReplyController(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), replyControllerKey{}, http.NewResponseController(w))
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// awaitSlowReply moves the write deadline of the request ctx belongs to, so the
// page can still be written after a slow gateway call.
func awaitSlowReply(ctx context.Context) {
	if reply, ok := ctx.Value(replyControllerKey{}).(*http.ResponseController); ok {
		// A writer without deadlines has none to move.
		_ = reply.SetWriteDeadline(time.Now().Add(slowReplyTimeout))
	}
}
