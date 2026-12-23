// Package slackmirror is the outbound Slack mirror for discussion forums
// (ADR-0050 §3, generalised by ADR-0066 slice 1; extracted ADR-0176 Tier 1).
// The spine is the system of record; this is a best-effort projection — a
// failed mirror is logged, never fatal to the post.
package slackmirror

import (
	"context"

	"github.com/eyelock/collective/adapters/slack"
)

// Poster is the minimal interface the forum mirror requires. *slack.Client
// satisfies it directly; a fake in tests satisfies it without HTTP.
type Poster interface {
	Post(ctx context.Context, channelID, threadTS, text string) (string, error)
	// PostAs is Post with a per-author display-name override (ADR-0135). Requires
	// the workspace app's chat:write.customize scope; the mirror falls back to
	// Post when it's absent.
	PostAs(ctx context.Context, channelID, threadTS, text, username string) (string, error)
}

// NewPoster returns a *slack.Client when a bot token is configured, or nil
// when not — callers guard on nil to skip mirroring in dev/test.
func NewPoster(apiBase, token string) Poster {
	if token == "" {
		return nil
	}
	return slack.NewClient(apiBase, token, nil)
}
