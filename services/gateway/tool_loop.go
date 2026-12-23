// Bounded tool loop for agent answers (collective #989). An agent answer used
// to be one model call with no tools; with a toolSet it becomes a loop: call
// the model, run the tools it asks for, feed the results back, and repeat up
// to a hard iteration cap. Every model call keeps its own usage on
// LLMResponse.Calls so each gets its own ledger row (ADR-0117/0119), and the
// interaction record lists them all.
package main

import (
	"context"
	"encoding/json"
	"fmt"
)

// defaultMaxToolIterations caps model calls in one answer when a toolSet sets
// no cap of its own.
const defaultMaxToolIterations = 5

// toolCapNotice is the answer text when the cap is reached and the model still
// has produced no text — an honest stop, never a silent empty answer.
const toolCapNotice = "I couldn't finish within the tool-call limit for this answer."

// LLMTool is one tool offered to the model.
type LLMTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage // JSON Schema object; empty → no parameters
}

// LLMToolCall is one tool use the model asked for.
type LLMToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input,omitempty"`
}

// LLMToolResult is the outcome of running one LLMToolCall.
type LLMToolResult struct {
	CallID  string
	Content string
	IsError bool
}

// LLMTurn is one earlier tool-use turn: what the model said and asked for, and
// the results handed back.
type LLMTurn struct {
	Text    string
	Calls   []LLMToolCall
	Results []LLMToolResult
}

// toolSet is what an agent answer may call, and how. Run executes one call; an
// error becomes an is_error result the model can recover from.
type toolSet struct {
	Defs          []LLMTool
	Run           func(ctx context.Context, call LLMToolCall) (string, error)
	MaxIterations int
}

// agentToolSource returns the tools an agent may call, or nil for none (the
// single-shot path). It is the seam later slices (the retrieve tool) plug into.
var agentToolSource = func(registryAgent) *toolSet { return nil }

// runToolLoop drives the bounded loop. call performs one model call. At most
// MaxIterations model calls are made; the last forbids tool use so the
// model must answer. The returned response carries the final text, the summed
// tokens, and one Calls entry per model call.
func runToolLoop(ctx context.Context, call func(context.Context, LLMRequest) (*LLMResponse, error), req LLMRequest, ts *toolSet) (*LLMResponse, error) {
	maxIter := ts.MaxIterations
	if maxIter <= 0 {
		maxIter = defaultMaxToolIterations
	}
	var calls []LLMResponse
	var last *LLMResponse
	for i := 0; i < maxIter; i++ {
		r := req
		r.Tools = ts.Defs
		// Final allowed call: keep the definitions (the history holds tool_use
		// blocks, which the API rejects without them) but forbid a tool call, so
		// the model must answer.
		r.NoToolUse = i == maxIter-1
		resp, err := call(ctx, r)
		if err != nil {
			// The calls already made were paid for: hand back a partial response
			// so the caller can still write their ledger rows.
			return sumCalls(calls), err
		}
		calls = append(calls, *resp)
		last = resp
		if len(resp.ToolCalls) == 0 || r.NoToolUse {
			break
		}
		turn := LLMTurn{Text: resp.Text, Calls: resp.ToolCalls}
		for _, tc := range resp.ToolCalls {
			res := LLMToolResult{CallID: tc.ID}
			out, err := ts.Run(ctx, tc)
			if err != nil {
				res.Content, res.IsError = fmt.Sprintf("tool error: %v", err), true
			} else {
				res.Content = out
			}
			turn.Results = append(turn.Results, res)
		}
		req.History = append(append([]LLMTurn(nil), req.History...), turn)
	}
	final := *sumCalls(calls)
	final.Text = last.Text
	if final.Text == "" {
		final.Text = toolCapNotice
	}
	return &final, nil
}

// sumCalls builds the loop's response from its model calls: the last call's
// identity, the summed tokens, and every call under Calls. Nil for no calls.
func sumCalls(calls []LLMResponse) *LLMResponse {
	if len(calls) == 0 {
		return nil
	}
	final := calls[len(calls)-1]
	final.ToolCalls = nil
	final.Calls = calls
	final.Tokens = LLMTokenUsage{}
	for _, c := range calls {
		final.Tokens.Input += c.Tokens.Input
		final.Tokens.CacheWrite += c.Tokens.CacheWrite
		final.Tokens.CacheRead += c.Tokens.CacheRead
		final.Tokens.Output += c.Tokens.Output
		final.Tokens.Total += c.Tokens.Total
	}
	return &final
}

// callSummaries is the interaction-record view of the loop: one entry per model
// call with its model, tokens and the tools it asked for. Nil for a single-shot
// answer, so existing records are byte-identical.
func callSummaries(resp *LLMResponse) []map[string]any {
	if len(resp.Calls) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(resp.Calls))
	for _, c := range resp.Calls {
		names := []string{}
		for _, tc := range c.ToolCalls {
			names = append(names, tc.Name)
		}
		out = append(out, map[string]any{"model": c.Model, "tokens": c.Tokens, "tools": names})
	}
	return out
}
