package main

import (
	"context"
	"net/http"
	"time"
)

// The server keeps a short WriteTimeout. A model often takes longer than that,
// so a run pushes back the write deadline of the request it runs in.

const (
	// modelRunTimeout bounds one agent run: its model call, or every call of its
	// tool loop. The model and Partner-runtime clients may set lower limits.
	modelRunTimeout = 2 * time.Minute
	// replyGrace is the time left after a run to record it and write the answer.
	replyGrace = 10 * time.Second
)

type replyControllerKey struct{}

// withRunDeadlines lets a run deeper in the request reach its response deadline.
func withRunDeadlines(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), replyControllerKey{}, http.NewResponseController(w))
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// boundRun starts one agent run. The returned context ends with the request or
// after modelRunTimeout. Where ctx belongs to a request, its write deadline
// moves past that bound, so the answer can still be written. Background jobs
// have no response and get the bound alone.
func boundRun(ctx context.Context) (context.Context, context.CancelFunc) {
	if reply, ok := ctx.Value(replyControllerKey{}).(*http.ResponseController); ok {
		// A writer without deadlines has none to move.
		_ = reply.SetWriteDeadline(time.Now().Add(modelRunTimeout + replyGrace))
	}
	return context.WithTimeout(ctx, modelRunTimeout)
}
