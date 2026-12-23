package channels

import (
	"context"
	"fmt"
	"net/http"

	"github.com/eyelock/collective/adapters/slack"
)

// SlackAdapter delivers notifications to a Slack channel via chat.postMessage.
// HTTP, retry semantics, and error classification are owned by the unified
// adapters/slack package; this type maps the result onto the ChannelAdapter
// status vocabulary.
type SlackAdapter struct {
	client *slack.Client
}

// NewSlackAdapter constructs a SlackAdapter backed by the unified slack.Client.
// A nil httpClient defaults to one with a 10-second timeout inside the slack package.
func NewSlackAdapter(apiBase, token string, httpClient *http.Client) *SlackAdapter {
	return &SlackAdapter{client: slack.NewClient(apiBase, token, httpClient)}
}

// NewSlackAdapterFromCreds builds a SlackAdapter from a Slack integration's
// decrypted credential map (the same keys the gateway forum fan-out reads:
// api_base + bot_token). This is the factory the gateway registers — each
// delivery binds to its route's own Slack integration (ADR-0122).
func NewSlackAdapterFromCreds(creds map[string]string, httpClient *http.Client) *SlackAdapter {
	return NewSlackAdapter(creds["api_base"], creds["bot_token"], httpClient)
}

func (*SlackAdapter) Type() string { return "slack" }

func (s *SlackAdapter) Deliver(ctx context.Context, d DeliveryRequest) (string, error) {
	if !s.client.Available() {
		return StatusPermanentFailure, fmt.Errorf("slack not configured (bot token unset)")
	}
	text := fmt.Sprintf("*%s*\n%s\n<%s|View in Collective> — %s",
		Subject(d.Type), d.Preview, d.DeepLink, d.CollectiveSlug)
	if _, err := s.client.Post(ctx, d.Address, "", text); err != nil {
		if slack.IsRetry(err) {
			return StatusRetry, err
		}
		return StatusPermanentFailure, err
	}
	return StatusOK, nil
}
