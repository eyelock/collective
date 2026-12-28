package main

// A caller can leave before the agent has answered. The run stops with the
// request, but what it already spent is still recorded and metered
// (collective #277).

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const (
	// statusCancelled is the interaction status of a run whose caller left
	// before it was answered.
	statusCancelled = "cancelled"
	// recordTimeout bounds writing the record once the request no longer does.
	recordTimeout = 10 * time.Second
)

// callerLeft reports whether ctx was cancelled, as opposed to running out of
// time.
func callerLeft(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.Canceled)
}

// recordContext is what a run is recorded with: the request's values without
// its cancellation.
func recordContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
}

// cancelledResult is the response payload of a cancelled run. usage holds the
// model calls that finished, or is nil when none did. A call still running has
// no token counts, so nothing is listed or metered for it.
func cancelledResult(usage *LLMResponse) json.RawMessage {
	out := map[string]any{"error": "cancelled before the agent answered"}
	if usage != nil {
		out["model"] = usage.Model
		out["tokens"] = usage.Tokens
		out["calls"] = callSummaries(usage)
	}
	body, _ := json.Marshal(out)
	return body
}
