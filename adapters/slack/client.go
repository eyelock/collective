// Package slack is the unified Slack integration package (ADR-0066 slice 1).
//
// It consolidates two previously independent Slack HTTP clients:
//   - services/notifier/channels/slack.go  (C7 ChannelAdapter — notification delivery)
//   - services/gateway/slack_mirror.go     (forum outbound mirror)
//
// Both consumers now share one HTTP client, one retry/error policy, and one
// chat.postMessage call site. The Webhook type provides the inbound
// signature-verifying handler (gated; no HTTP route wired until slice 2).
package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// RetryError wraps errors that are transient — 429, 5xx, network blips.
// Callers use IsRetry to decide whether to retry the operation.
type RetryError struct{ cause error }

func (e *RetryError) Error() string { return e.cause.Error() }
func (e *RetryError) Unwrap() error { return e.cause }

// IsRetry reports whether err signals a transient failure that should be retried.
func IsRetry(err error) bool {
	var r *RetryError
	return errors.As(err, &r)
}

// Client is the unified Slack HTTP client. One instance should be shared by
// every caller in a process — it owns the underlying *http.Client.
type Client struct {
	apiBase string
	token   string
	client  *http.Client
}

// NewClient returns a Client bound to apiBase and token. A nil httpClient
// defaults to one with a 10-second timeout. An empty apiBase defaults to
// "https://slack.com/api".
func NewClient(apiBase, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	if apiBase == "" {
		apiBase = "https://slack.com/api"
	}
	return &Client{apiBase: apiBase, token: token, client: httpClient}
}

// Available reports whether a bot token is configured. Callers should check
// this before calling Post; an unconfigured client will return a permanent error.
func (c *Client) Available() bool { return c.token != "" }

// WorkspaceInfo is the subset of auth.test we keep: the workspace's web base
// URL (e.g. "https://acme.slack.com") and team id. Used to build correct
// deep-links to channels and messages (archives links need the workspace host).
type WorkspaceInfo struct {
	URL    string // workspace web base, trailing slash trimmed
	TeamID string
	Team   string // human-readable workspace name
}

// AuthTest calls auth.test to confirm the token works and capture the
// workspace identity. Returns a plain error on {"ok":false}; a *RetryError on
// transient transport/5xx failures so callers can distinguish "bad token" from
// "Slack was briefly down".
func (c *Client) AuthTest(ctx context.Context) (WorkspaceInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/auth.test", nil)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.client.Do(req)
	if err != nil {
		return WorkspaceInfo{}, &RetryError{cause: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return WorkspaceInfo{}, &RetryError{cause: fmt.Errorf("slack HTTP %d", resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return WorkspaceInfo{}, fmt.Errorf("slack HTTP %d", resp.StatusCode)
	}

	var out struct {
		OK     bool   `json:"ok"`
		URL    string `json:"url"`
		Team   string `json:"team"`
		TeamID string `json:"team_id"`
		Error  string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return WorkspaceInfo{}, fmt.Errorf("slack response decode: %w", err)
	}
	if !out.OK {
		return WorkspaceInfo{}, fmt.Errorf("slack error: %s", out.Error)
	}
	return WorkspaceInfo{URL: strings.TrimRight(out.URL, "/"), TeamID: out.TeamID, Team: out.Team}, nil
}

// PostCustomized sends text to channelID via chat.postMessage, optionally
// overriding the posting display name (username) and avatar (iconURL). A
// non-empty username/iconURL requires the Slack app's chat:write.customize
// scope; callers treat customization as best-effort and fall back to a plain
// Post when the workspace lacks the scope (ADR-0135). An empty threadTS starts a
// new thread; a non-empty threadTS replies within it. Returns the posted
// message's ts on success.
//
// Error classification:
//   - transport error, 429, 5xx → *RetryError (transient; caller should retry)
//   - 200 + {"ok":false,...}    → plain error  (permanent; config/channel issue)
//   - any other non-200 status  → plain error  (permanent)
func (c *Client) PostCustomized(ctx context.Context, channelID, threadTS, text, username, iconURL string) (string, error) {
	payload := map[string]string{"channel": channelID, "text": text}
	if threadTS != "" {
		payload["thread_ts"] = threadTS
	}
	if username != "" {
		payload["username"] = username
	}
	if iconURL != "" {
		payload["icon_url"] = iconURL
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.apiBase+"/chat.postMessage", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.client.Do(req)
	if err != nil {
		return "", &RetryError{cause: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return "", &RetryError{cause: fmt.Errorf("slack HTTP %d", resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("slack HTTP %d", resp.StatusCode)
	}

	var out struct {
		OK    bool   `json:"ok"`
		TS    string `json:"ts"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("slack response decode: %w", err)
	}
	if !out.OK {
		return "", fmt.Errorf("slack error: %s", out.Error)
	}
	return out.TS, nil
}

// PostAs is PostCustomized with a display-name override but the app's default
// avatar (ADR-0135 Labelled fallback).
func (c *Client) PostAs(ctx context.Context, channelID, threadTS, text, username string) (string, error) {
	return c.PostCustomized(ctx, channelID, threadTS, text, username, "")
}

// Post is PostCustomized with no overrides — posts as the app's default
// identity. Used by direct notification delivery (adapters/channels).
func (c *Client) Post(ctx context.Context, channelID, threadTS, text string) (string, error) {
	return c.PostCustomized(ctx, channelID, threadTS, text, "", "")
}

// SlackUser is the subset of users.info we surface for posting AS a member:
// their workspace display name and avatar URL (ADR-0135 Native).
type SlackUser struct {
	DisplayName string
	IconURL     string
}

// UserInfo calls users.info for a workspace user id, returning the member's
// display name (display_name → real_name → name) and avatar. Requires the
// users:read scope. A *RetryError signals a transient failure so callers can
// distinguish a missing scope/user from a blip.
func (c *Client) UserInfo(ctx context.Context, userID string) (SlackUser, error) {
	query := url.Values{"user": {userID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiBase+"/users.info?"+query.Encode(), nil)
	if err != nil {
		return SlackUser{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.client.Do(req)
	if err != nil {
		return SlackUser{}, &RetryError{cause: err}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return SlackUser{}, &RetryError{cause: fmt.Errorf("slack HTTP %d", resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return SlackUser{}, fmt.Errorf("slack HTTP %d", resp.StatusCode)
	}
	var out struct {
		OK   bool `json:"ok"`
		User struct {
			Name    string `json:"name"`
			Profile struct {
				RealName    string `json:"real_name"`
				DisplayName string `json:"display_name"`
				Image72     string `json:"image_72"`
			} `json:"profile"`
		} `json:"user"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return SlackUser{}, fmt.Errorf("slack response decode: %w", err)
	}
	if !out.OK {
		return SlackUser{}, fmt.Errorf("slack error: %s", out.Error)
	}
	name := out.User.Profile.DisplayName
	if name == "" {
		name = out.User.Profile.RealName
	}
	if name == "" {
		name = out.User.Name
	}
	return SlackUser{DisplayName: name, IconURL: out.User.Profile.Image72}, nil
}

// Channel is a minimal projection of a Slack channel from conversations.list.
type Channel struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	IsPrivate  bool   `json:"is_private"`
	Topic      string `json:"-"` // flattened from topic.value
	NumMembers int    `json:"num_members"`
}

// Channel-listing scan bounds (ADR-0066 §2.4 — the max-fetch ceiling). Slack's
// conversations.list applies `limit` to its RAW scan before dropping private
// channels the bot isn't in, so pages come back short and a small limit misses
// channels entirely. ListChannels therefore always scans full-size raw pages and
// keeps following the cursor until it has enough matches — bounded by a page
// ceiling and a wall clock so a huge workspace can't stall the binding UI.
const (
	channelScanPageSize = 200             // raw page size (Slack's reliable max for this endpoint)
	channelScanMaxPages = 5               // ceiling: at most 5 pages (1000 channels) per call
	channelScanMaxWall  = 5 * time.Second // ceiling: stop paging after this, return what we have
)

// ListChannels returns channels visible to the bot token whose names contain
// nameFilter (case-insensitive; empty matches all). It pages through
// conversations.list internally, accumulating whole raw pages of matches until
// it has at least `limit` (it may overshoot by up to one raw page — truncating
// would orphan matches behind the returned cursor), a scan ceiling trips, or
// the workspace is exhausted. The returned cursor resumes where the scan
// stopped ("" when exhausted). A short result with a non-empty cursor therefore
// means "ceiling hit", not "no more matches".
func (c *Client) ListChannels(ctx context.Context, nameFilter, cursor string, limit int) ([]Channel, string, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	start := time.Now()
	var channels []Channel
	for page := 0; page < channelScanMaxPages; page++ {
		raw, next, err := c.listChannelsPage(ctx, cursor)
		if err != nil {
			return nil, "", err
		}
		for _, ch := range raw {
			if nameFilter != "" && !strings.Contains(strings.ToLower(ch.Name), strings.ToLower(nameFilter)) {
				continue
			}
			channels = append(channels, ch)
		}
		cursor = next
		if cursor == "" || len(channels) >= limit || time.Since(start) > channelScanMaxWall {
			break
		}
	}
	return channels, cursor, nil
}

// listChannelsPage fetches ONE raw page of conversations.list (no filtering).
func (c *Client) listChannelsPage(ctx context.Context, cursor string) ([]Channel, string, error) {
	query := url.Values{
		"limit":            {strconv.Itoa(channelScanPageSize)},
		"types":            {"public_channel,private_channel"},
		"exclude_archived": {"true"},
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiBase+"/conversations.list?"+query.Encode(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, "", &RetryError{cause: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("slack conversations.list: HTTP %d", resp.StatusCode)
	}

	var out struct {
		OK               bool `json:"ok"`
		ResponseMetadata struct {
			NextCursor string `json:"next_cursor"`
		} `json:"response_metadata"`
		Channels []struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			IsPrivate bool   `json:"is_private"`
			Topic     struct {
				Value string `json:"value"`
			} `json:"topic"`
			NumMembers int `json:"num_members"`
		} `json:"channels"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, "", fmt.Errorf("slack response decode: %w", err)
	}
	if !out.OK {
		return nil, "", fmt.Errorf("slack error: %s", out.Error)
	}

	channels := make([]Channel, 0, len(out.Channels))
	for _, ch := range out.Channels {
		channels = append(channels, Channel{
			ID:         ch.ID,
			Name:       ch.Name,
			IsPrivate:  ch.IsPrivate,
			Topic:      ch.Topic.Value,
			NumMembers: ch.NumMembers,
		})
	}
	return channels, out.ResponseMetadata.NextCursor, nil
}
