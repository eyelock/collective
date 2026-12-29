// Package jira provides a JIRA TaskAdapter (ADR-0070 Slice 3).
//
// It connects Collective's Tickets spine to Atlassian JIRA Cloud via the
// Atlassian REST API v3. One Client owns the HTTP connection, the OAuth 2.0
// refresh token, and an in-memory access token cache; the Adapter implements
// domain/task.TaskAdapter on top; the Webhook handler verifies HMAC-SHA256
// and dispatches events to a task.SpineWriter.
//
// Credential model:
//
//	credentials["refresh_token"] — OAuth 2.0 refresh token (production)
//	credentials["token"]         — API token (skips OAuth)
//	credentials["account_email"] — the Atlassian account the API token belongs
//	                               to; with it the token is sent as Basic
//	                               authentication, without it as Bearer
//	credentials["client_id"]     — OAuth app client ID
//	credentials["client_secret"] — OAuth app client secret
//	credentials["site_url"]      — https://{tenant}.atlassian.net
//	                               (SiteURL also accepts the older "api_base")
//
// ExternalRef conventions:
//
//	ThreadRef  = "{issueKey}"      (e.g. "PROJ-42") — globally unique per site
//	MessageRef = "{commentId}"     (e.g. "12345")
//
// ContainerRef.Ref = "{projectKey}"  (e.g. "PROJ")
package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const atlassianTokenURL = "https://auth.atlassian.com/oauth/token"

// Client is the JIRA REST API v3 HTTP client. Thread-safe; one instance per
// adapter. Handles OAuth 2.0 token refresh transparently.
type Client struct {
	siteURL      string
	refreshToken string
	clientID     string
	clientSecret string
	pat          string // API token; skips OAuth
	accountEmail string // the account the API token belongs to
	httpClient   *http.Client

	mu          sync.Mutex
	accessToken string
	tokenExpiry time.Time
}

// SiteURL returns the site address in a credential map. Older web forms saved it
// as api_base, which counts only where no site_url is set.
func SiteURL(creds map[string]string) string {
	if a := strings.TrimSpace(creds["site_url"]); a != "" {
		return a
	}
	return strings.TrimSpace(creds["api_base"])
}

// NewClient builds a Client from the credential map produced by
// GetPartnerIntegrationCreds. Accepts either an API token (credentials["token"]
// with credentials["account_email"]) or
// OAuth 2.0 (credentials["refresh_token"] + client_id + client_secret).
func NewClient(creds map[string]string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		siteURL:      strings.TrimRight(SiteURL(creds), "/"),
		refreshToken: creds["refresh_token"],
		clientID:     creds["client_id"],
		clientSecret: creds["client_secret"],
		pat:          creds["token"],
		accountEmail: strings.TrimSpace(creds["account_email"]),
		httpClient:   httpClient,
	}
}

// Available reports whether enough credentials are present to make API calls.
func (c *Client) Available() bool {
	return c.siteURL != "" && (c.pat != "" || c.refreshToken != "")
}

// --- token management --------------------------------------------------------

// bearerToken returns a valid access token. If a PAT is configured it is
// returned directly. Otherwise the cached OAuth access token is returned,
// refreshing it first if it has expired or is absent.
func (c *Client) bearerToken(ctx context.Context) (string, error) {
	if c.pat != "" {
		return c.pat, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accessToken != "" && time.Now().Before(c.tokenExpiry) {
		return c.accessToken, nil
	}
	return c.refresh(ctx)
}

// authorize signs req. An API token with its account email is sent as Basic
// authentication, which is how Atlassian documents it; any other token is sent
// as Bearer.
func (c *Client) authorize(ctx context.Context, req *http.Request) error {
	if c.pat != "" && c.accountEmail != "" {
		req.SetBasicAuth(c.accountEmail, c.pat)
		return nil
	}
	token, err := c.bearerToken(ctx)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

// statusError is the error for a response whose status was not the one wanted.
// A refused API token with no account email says what to add.
func (c *Client) statusError(call string, status int) error {
	err := fmt.Errorf("jira %s: HTTP %d", call, status)
	if c.pat != "" && c.accountEmail == "" && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		return fmt.Errorf("%w — add the account email to this Jira credential: an API token signs in with it", err)
	}
	return err
}

// refresh exchanges the stored refresh token for a new access token.
// Must be called with c.mu held.
func (c *Client) refresh(ctx context.Context) (string, error) {
	if c.refreshToken == "" {
		return "", fmt.Errorf("jira: no refresh token configured")
	}
	body := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {c.clientID},
		"client_secret": {c.clientSecret},
		"refresh_token": {c.refreshToken},
	}.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, atlassianTokenURL, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("jira: token refresh: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("jira: token refresh HTTP %d", resp.StatusCode)
	}

	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return "", fmt.Errorf("jira: token refresh decode: %w", err)
	}
	c.accessToken = tok.AccessToken
	// Subtract 30 s from TTL so we refresh before the token actually expires.
	expiry := tok.ExpiresIn - 30
	if expiry < 60 {
		expiry = 60
	}
	c.tokenExpiry = time.Now().Add(time.Duration(expiry) * time.Second)
	return c.accessToken, nil
}

// --- Projects ----------------------------------------------------------------

// Project is a minimal JIRA project projection.
type Project struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// ListProjects returns JIRA projects accessible to the credentials.
func (c *Client) ListProjects(ctx context.Context, startAt, maxResults int) ([]Project, bool, error) {
	if maxResults <= 0 || maxResults > 50 {
		maxResults = 50
	}
	var result struct {
		Values []Project `json:"values"`
		IsLast bool      `json:"isLast"`
	}
	path := fmt.Sprintf("/rest/api/3/project/search?startAt=%d&maxResults=%d", startAt, maxResults)
	if err := c.getJSON(ctx, path, &result); err != nil {
		return nil, false, err
	}
	return result.Values, result.IsLast, nil
}

// --- Issues ------------------------------------------------------------------

// Issue is a minimal JIRA issue projection.
type Issue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary     string `json:"summary"`
		Description any    `json:"description"` // ADF or string
		Status      struct {
			Name string `json:"name"`
		} `json:"status"`
	} `json:"fields"`
}

// CreateIssue opens a new JIRA issue in the given project.
func (c *Client) CreateIssue(ctx context.Context, projectKey, summary, body string, labels []string) (Issue, error) {
	payload := map[string]any{
		"fields": map[string]any{
			"project":     map[string]string{"key": projectKey},
			"summary":     summary,
			"description": adf(body),
			"issuetype":   map[string]string{"name": "Task"},
		},
	}
	if len(labels) > 0 {
		payload["fields"].(map[string]any)["labels"] = labels
	}
	var issue Issue
	return issue, c.postJSON(ctx, "/rest/api/3/issue", payload, &issue)
}

// UpdateIssue patches summary and/or description on an existing issue.
func (c *Client) UpdateIssue(ctx context.Context, issueKey string, summary, body *string) error {
	fields := map[string]any{}
	if summary != nil {
		fields["summary"] = *summary
	}
	if body != nil {
		fields["description"] = adf(*body)
	}
	if len(fields) == 0 {
		return nil
	}
	return c.putJSON(ctx, "/rest/api/3/issue/"+issueKey, map[string]any{"fields": fields})
}

// Transition is a JIRA workflow transition.
type Transition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ListTransitions returns available workflow transitions for an issue.
func (c *Client) ListTransitions(ctx context.Context, issueKey string) ([]Transition, error) {
	var result struct {
		Transitions []Transition `json:"transitions"`
	}
	if err := c.getJSON(ctx, "/rest/api/3/issue/"+issueKey+"/transitions", &result); err != nil {
		return nil, err
	}
	return result.Transitions, nil
}

// CloseIssue transitions an issue to Done/Closed — whichever transition
// matches those names first. If no match is found, returns an error.
func (c *Client) CloseIssue(ctx context.Context, issueKey string) error {
	transitions, err := c.ListTransitions(ctx, issueKey)
	if err != nil {
		return err
	}
	for _, t := range transitions {
		name := strings.ToLower(t.Name)
		if name == "done" || name == "close" || name == "closed" || name == "resolve" || name == "resolved" {
			return c.postJSON(ctx, "/rest/api/3/issue/"+issueKey+"/transitions",
				map[string]any{"transition": map[string]string{"id": t.ID}}, nil)
		}
	}
	return fmt.Errorf("jira: no Done/Closed transition found for %s", issueKey)
}

// --- Comments ----------------------------------------------------------------

// Comment is a minimal JIRA comment projection.
type Comment struct {
	ID string `json:"id"`
}

// AddComment adds a comment to a JIRA issue.
func (c *Client) AddComment(ctx context.Context, issueKey, body string) (Comment, error) {
	var comment Comment
	return comment, c.postJSON(ctx, "/rest/api/3/issue/"+issueKey+"/comment",
		map[string]any{"body": adf(body)}, &comment)
}

// UpdateComment replaces the body of an existing comment.
func (c *Client) UpdateComment(ctx context.Context, issueKey, commentID, body string) error {
	return c.putJSON(ctx, "/rest/api/3/issue/"+issueKey+"/comment/"+commentID,
		map[string]any{"body": adf(body)})
}

// DeleteComment removes a comment.
func (c *Client) DeleteComment(ctx context.Context, issueKey, commentID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		c.siteURL+"/rest/api/3/issue/"+issueKey+"/comment/"+commentID, nil)
	if err != nil {
		return err
	}
	if err := c.authorize(ctx, req); err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent {
		return c.statusError("DELETE comment", resp.StatusCode)
	}
	return nil
}

// --- helpers -----------------------------------------------------------------

func (c *Client) getJSON(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.siteURL+path, nil)
	if err != nil {
		return err
	}
	if err := c.authorize(ctx, req); err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return c.statusError("GET "+path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}

func (c *Client) postJSON(ctx context.Context, path string, body, dst any) error {
	return c.writeJSON(ctx, http.MethodPost, path, body, dst, http.StatusCreated)
}

func (c *Client) putJSON(ctx context.Context, path string, body any) error {
	return c.writeJSON(ctx, http.MethodPut, path, body, nil, http.StatusNoContent)
}

func (c *Client) writeJSON(ctx context.Context, method, path string, body, dst any, expectStatus int) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.siteURL+path, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	if err := c.authorize(ctx, req); err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != expectStatus {
		return c.statusError(method+" "+path, resp.StatusCode)
	}
	if dst != nil && resp.ContentLength != 0 {
		return json.NewDecoder(resp.Body).Decode(dst)
	}
	return nil
}

// adf wraps plain text in the minimal Atlassian Document Format required by
// the JIRA REST API v3 for description and comment body fields.
func adf(text string) map[string]any {
	return map[string]any{
		"version": 1,
		"type":    "doc",
		"content": []map[string]any{
			{
				"type": "paragraph",
				"content": []map[string]any{
					{"type": "text", "text": text},
				},
			},
		},
	}
}

// --- ExternalRef helpers -----------------------------------------------------

// ParseThreadRef splits "{issueKey}" — the issue key is already unique within
// a JIRA site (e.g., "PROJ-42"). It validates the format and returns the key.
func ParseThreadRef(ref string) (issueKey string, err error) {
	if ref == "" || !strings.Contains(ref, "-") {
		return "", fmt.Errorf("invalid jira thread ref %q (want PROJECT-N)", ref)
	}
	return ref, nil
}

// CommentMessageRef formats a comment ID as-is (JIRA uses opaque string IDs).
func CommentMessageRef(id string) string { return id }
