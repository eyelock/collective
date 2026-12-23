// Package githubissues provides a GitHub Issues TaskAdapter (ADR-0066 slice 5).
//
// It connects Collective's Tickets spine to GitHub Issues via the GitHub REST
// API. One Client owns the HTTP connection and token; the Adapter implements
// the domain/task.TaskAdapter contract on top; the Webhook handler verifies
// GitHub's HMAC-SHA256 signature and dispatches verified events to a
// TaskSpineWriter.
//
// ExternalRef conventions:
//
//	ThreadRef  = "{owner}/{repo}/{number}"   (e.g. "acme/platform/42")
//	MessageRef = "{number}"                  for the issue itself
//	MessageRef = "comment:{id}"              for issue comments
//
// ContainerRef.Ref = "{owner}/{repo}"        (e.g. "acme/platform")
package githubissues

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Client is the GitHub REST API HTTP client. One instance per adapter; holds
// the PAT or installation token and the API base URL (overridable for tests).
type Client struct {
	apiBase string
	token   string
	client  *http.Client
}

// NewClient returns a Client. A nil httpClient defaults to one with a 15-second
// timeout. An empty apiBase defaults to "https://api.github.com".
func NewClient(apiBase, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	return &Client{apiBase: apiBase, token: token, client: httpClient}
}

// Available reports whether a token is configured.
func (c *Client) Available() bool { return c.token != "" }

// --- Repos ---

// Repo is a minimal repository projection from the GitHub API.
type Repo struct {
	FullName    string `json:"full_name"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
	Archived    bool   `json:"archived"`
}

// ListRepos returns the repositories visible to the configured token,
// optionally scoped to an owner. PageSize is a hint capped at 100 by GitHub.
// The owner may be an organisation OR a user account — GitHub serves them on
// different endpoints (/orgs vs /users), so a 404 on the org path retries as
// a user; the integration form promises "organization or user".
func (c *Client) ListRepos(ctx context.Context, org string, page, pageSize int) ([]Repo, string, error) {
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 30
	}
	var repos []Repo
	if org == "" {
		nextPage, err := c.getJSON(ctx, fmt.Sprintf("/user/repos?per_page=%d&page=%d", pageSize, page), &repos)
		return repos, nextPage, err
	}
	nextPage, err := c.getJSON(ctx, fmt.Sprintf("/orgs/%s/repos?type=all&per_page=%d&page=%d", org, pageSize, page), &repos)
	if err != nil && strings.HasSuffix(err.Error(), "HTTP 404") {
		// A user account, not an organisation. /users/{name}/repos serves only
		// PUBLIC repos — even to that user's own token — so list the token's
		// own view instead (private + collaborations included) and keep the
		// rows under the requested owner.
		repos = nil
		var mine []Repo
		nextPage, err = c.getJSON(ctx, fmt.Sprintf("/user/repos?per_page=100&page=%d", page), &mine)
		if err == nil {
			prefix := strings.ToLower(org) + "/"
			for _, r := range mine {
				if strings.HasPrefix(strings.ToLower(r.FullName), prefix) {
					repos = append(repos, r)
				}
			}
		}
	}
	return repos, nextPage, err
}

// --- Issues ---

// Issue is a minimal issue projection from the GitHub API.
type Issue struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	State   string `json:"state"` // "open" | "closed"
	HTMLURL string `json:"html_url"`
}

// CreateIssue opens a new issue in owner/repo.
func (c *Client) CreateIssue(ctx context.Context, owner, repo, title, body string, labels []string) (Issue, error) {
	payload := map[string]any{"title": title, "body": body}
	if len(labels) > 0 {
		payload["labels"] = labels
	}
	var issue Issue
	return issue, c.postJSON(ctx, fmt.Sprintf("/repos/%s/%s/issues", owner, repo), payload, &issue)
}

// UpdateIssue patches an existing issue. Nil fields are omitted.
func (c *Client) UpdateIssue(ctx context.Context, owner, repo string, number int, title, body, state *string, labels []string) (Issue, error) {
	payload := map[string]any{}
	if title != nil {
		payload["title"] = *title
	}
	if body != nil {
		payload["body"] = *body
	}
	if state != nil {
		payload["state"] = *state
	}
	if labels != nil {
		payload["labels"] = labels
	}
	var issue Issue
	return issue, c.patchJSON(ctx, fmt.Sprintf("/repos/%s/%s/issues/%d", owner, repo, number), payload, &issue)
}

// --- Comments ---

// IssueComment is a minimal comment projection.
type IssueComment struct {
	ID   int    `json:"id"`
	Body string `json:"body"`
}

// CreateComment adds a comment to an issue.
func (c *Client) CreateComment(ctx context.Context, owner, repo string, number int, body string) (IssueComment, error) {
	var comment IssueComment
	return comment, c.postJSON(ctx,
		fmt.Sprintf("/repos/%s/%s/issues/%d/comments", owner, repo, number),
		map[string]string{"body": body}, &comment)
}

// UpdateComment edits an existing comment.
func (c *Client) UpdateComment(ctx context.Context, owner, repo string, commentID int, body string) (IssueComment, error) {
	var comment IssueComment
	return comment, c.patchJSON(ctx,
		fmt.Sprintf("/repos/%s/%s/issues/comments/%d", owner, repo, commentID),
		map[string]string{"body": body}, &comment)
}

// DeleteComment removes a comment.
func (c *Client) DeleteComment(ctx context.Context, owner, repo string, commentID int) error {
	req, err := c.newRequest(ctx, http.MethodDelete,
		fmt.Sprintf("/repos/%s/%s/issues/comments/%d", owner, repo, commentID), nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("github DELETE comment: HTTP %d", resp.StatusCode)
	}
	return nil
}

// --- helpers ---

func (c *Client) getJSON(ctx context.Context, path string, dst any) (nextPage string, err error) {
	req, err := c.newRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("github GET %s: HTTP %d", path, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		return "", err
	}
	// Parse Link header for next-page cursor.
	if link := resp.Header.Get("Link"); strings.Contains(link, `rel="next"`) {
		for _, part := range strings.Split(link, ",") {
			if strings.Contains(part, `rel="next"`) {
				if start := strings.Index(part, "<"); start != -1 {
					if end := strings.Index(part[start:], ">"); end != -1 {
						nextPage = part[start+1 : start+end]
					}
				}
			}
		}
	}
	return nextPage, nil
}

func (c *Client) postJSON(ctx context.Context, path string, body, dst any) error {
	return c.writeJSON(ctx, http.MethodPost, path, body, dst, http.StatusCreated)
}

func (c *Client) patchJSON(ctx context.Context, path string, body, dst any) error {
	return c.writeJSON(ctx, http.MethodPatch, path, body, dst, http.StatusOK)
}

func (c *Client) writeJSON(ctx context.Context, method, path string, body, dst any, expectStatus int) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := c.newRequest(ctx, method, path, encoded)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != expectStatus {
		return fmt.Errorf("github %s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if dst != nil {
		return json.NewDecoder(resp.Body).Decode(dst)
	}
	return nil
}

func (c *Client) newRequest(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	var bodyReader *bytes.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	var req *http.Request
	var err error
	if bodyReader != nil {
		req, err = http.NewRequestWithContext(ctx, method, c.apiBase+path, bodyReader)
	} else {
		req, err = http.NewRequestWithContext(ctx, method, c.apiBase+path, nil)
	}
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	return req, nil
}

// --- ExternalRef helpers ---

// ParseThreadRef splits "owner/repo/number" into its parts.
func ParseThreadRef(ref string) (owner, repo string, number int, err error) {
	parts := strings.SplitN(ref, "/", 3)
	if len(parts) != 3 {
		return "", "", 0, fmt.Errorf("invalid github thread ref %q", ref)
	}
	n, err := strconv.Atoi(parts[2])
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid issue number in ref %q", ref)
	}
	return parts[0], parts[1], n, nil
}

// ThreadRef formats "owner/repo/number".
// ParseRepoRef splits a repo-only ref "{owner}/{repo}" (a trailing slash is
// tolerated — the binding picker's shape before any issue exists). Errors when
// the ref doesn't name exactly owner and repo.
func ParseRepoRef(ref string) (owner, repo string, err error) {
	parts := strings.Split(strings.TrimSuffix(ref, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("github ref %q is not owner/repo", ref)
	}
	return parts[0], parts[1], nil
}

func ThreadRef(owner, repo string, number int) string {
	return fmt.Sprintf("%s/%s/%d", owner, repo, number)
}

// ParseCommentMessageRef extracts a comment ID from "comment:12345".
func ParseCommentMessageRef(ref string) (int, error) {
	after, found := strings.CutPrefix(ref, "comment:")
	if !found {
		return 0, fmt.Errorf("not a comment ref: %q", ref)
	}
	return strconv.Atoi(after)
}

// CommentMessageRef formats "comment:12345".
func CommentMessageRef(id int) string {
	return fmt.Sprintf("comment:%d", id)
}
