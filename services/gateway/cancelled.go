package main

// A caller can leave before the agent has answered. The run stops with the
// request, but what it already spent is still recorded and metered
// (collective #277).

import (
	"encoding/json"

	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
)

// statusCancelled, callerLeft and recordContext are shared with the forum
// reactions, which record the same way.
const statusCancelled = outboxemit.StatusCancelled

var (
	callerLeft    = outboxemit.CallerLeft
	recordContext = outboxemit.RecordContext
)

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
