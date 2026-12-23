// Package githubdiscussions provides a GitHub Discussions DiscussionAdapter
// (ADR-0068 Slice 2).
//
// It connects Collective's Discussion spine to GitHub Discussions via the
// GitHub GraphQL API. One Client owns the HTTP connection and token; the
// Adapter implements the domain/discussion.DiscussionAdapter contract on top;
// the Webhook handler verifies GitHub's HMAC-SHA256 signature and dispatches
// verified events to a discussion.SpineWriter.
//
// ExternalRef conventions:
//
//	ThreadRef  = "{owner}/{repo}/{number}"          (e.g. "acme/platform/5")
//	MessageRef = "comment:{graphqlNodeId}"          for discussion comments
//	MessageRef = "discussion:{graphqlNodeId}"       for the discussion body itself
//
// ContainerRef.Ref = "{owner}/{repo}#{categoryId}"  (e.g. "acme/platform#DIC_kwDOABC")
// where categoryId is the GraphQL node ID of the discussion category.
package githubdiscussions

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

// Client is the GitHub GraphQL API HTTP client. One instance per adapter.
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

// --- Discussion categories ---

// DiscussionCategory is one category returned by ListCategories.
type DiscussionCategory struct {
	ID   string `json:"id"`   // GraphQL node ID
	Name string `json:"name"` // human-readable
}

// ListCategories returns ALL discussion categories for a repository, paging
// through GitHub's connection (a repo with >50 categories used to silently
// truncate here — #488).
func (c *Client) ListCategories(ctx context.Context, owner, repo string) ([]DiscussionCategory, error) {
	var all []DiscussionCategory
	cursor := ""
	for {
		var data struct {
			Repository struct {
				DiscussionCategories struct {
					Nodes    []DiscussionCategory `json:"nodes"`
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
				} `json:"discussionCategories"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "name": repo}
		if cursor != "" {
			vars["after"] = cursor
		}
		err := c.graphql(ctx, `
			query ListCategories($owner: String!, $name: String!, $after: String) {
			  repository(owner: $owner, name: $name) {
			    discussionCategories(first: 50, after: $after) {
			      nodes { id name }
			      pageInfo { hasNextPage endCursor }
			    }
			  }
			}`, vars, &data)
		if err != nil {
			return nil, err
		}
		all = append(all, data.Repository.DiscussionCategories.Nodes...)
		if !data.Repository.DiscussionCategories.PageInfo.HasNextPage {
			break
		}
		cursor = data.Repository.DiscussionCategories.PageInfo.EndCursor
	}
	return all, nil
}

// --- Repository ID (needed for createDiscussion mutation) ---

// RepositoryID returns the GraphQL node ID for a repository.
func (c *Client) RepositoryID(ctx context.Context, owner, repo string) (string, error) {
	var data struct {
		Repository struct {
			ID string `json:"id"`
		} `json:"repository"`
	}
	err := c.graphql(ctx, `
		query RepoID($owner: String!, $name: String!) {
		  repository(owner: $owner, name: $name) { id }
		}`, map[string]any{"owner": owner, "name": repo}, &data)
	if err != nil {
		return "", err
	}
	return data.Repository.ID, nil
}

// --- Discussions ---

// Discussion is a minimal discussion projection.
type Discussion struct {
	ID     string `json:"id"`     // GraphQL node ID
	Number int    `json:"number"` // human-visible number
	URL    string `json:"url"`
}

// CreateDiscussion opens a new Discussion in the given category.
func (c *Client) CreateDiscussion(ctx context.Context, repoID, categoryID, title, body string) (Discussion, error) {
	var data struct {
		CreateDiscussion struct {
			Discussion Discussion `json:"discussion"`
		} `json:"createDiscussion"`
	}
	err := c.graphql(ctx, `
		mutation CreateDiscussion($repoId: ID!, $catId: ID!, $title: String!, $body: String!) {
		  createDiscussion(input: {repositoryId: $repoId, categoryId: $catId, title: $title, body: $body}) {
		    discussion { id number url }
		  }
		}`, map[string]any{
		"repoId": repoID,
		"catId":  categoryID,
		"title":  title,
		"body":   body,
	}, &data)
	return data.CreateDiscussion.Discussion, err
}

// DiscussionID returns the GraphQL node ID for a discussion identified by number.
func (c *Client) DiscussionID(ctx context.Context, owner, repo string, number int) (string, error) {
	var data struct {
		Repository struct {
			Discussion struct {
				ID string `json:"id"`
			} `json:"discussion"`
		} `json:"repository"`
	}
	err := c.graphql(ctx, `
		query DiscussionID($owner: String!, $name: String!, $num: Int!) {
		  repository(owner: $owner, name: $name) {
		    discussion(number: $num) { id }
		  }
		}`, map[string]any{"owner": owner, "name": repo, "num": number}, &data)
	if err != nil {
		return "", err
	}
	return data.Repository.Discussion.ID, nil
}

// UpdateDiscussion edits the body of a Discussion.
func (c *Client) UpdateDiscussion(ctx context.Context, discussionID, body string) error {
	return c.graphql(ctx, `
		mutation UpdateDiscussion($id: ID!, $body: String!) {
		  updateDiscussion(input: {discussionId: $id, body: $body}) {
		    discussion { id }
		  }
		}`, map[string]any{"id": discussionID, "body": body}, nil)
}

// CloseDiscussion closes a Discussion with RESOLVED reason.
func (c *Client) CloseDiscussion(ctx context.Context, discussionID string) error {
	return c.graphql(ctx, `
		mutation CloseDiscussion($id: ID!) {
		  closeDiscussion(input: {discussionId: $id, reason: RESOLVED}) {
		    discussion { number }
		  }
		}`, map[string]any{"id": discussionID}, nil)
}

// --- Comments ---

// DiscussionComment is a minimal comment projection.
type DiscussionComment struct {
	ID string `json:"id"` // GraphQL node ID
}

// AddComment appends a comment to a Discussion.
func (c *Client) AddComment(ctx context.Context, discussionID, body string) (DiscussionComment, error) {
	var data struct {
		AddDiscussionComment struct {
			Comment DiscussionComment `json:"comment"`
		} `json:"addDiscussionComment"`
	}
	err := c.graphql(ctx, `
		mutation AddComment($discussionId: ID!, $body: String!) {
		  addDiscussionComment(input: {discussionId: $discussionId, body: $body}) {
		    comment { id }
		  }
		}`, map[string]any{"discussionId": discussionID, "body": body}, &data)
	return data.AddDiscussionComment.Comment, err
}

// UpdateComment edits an existing comment.
func (c *Client) UpdateComment(ctx context.Context, commentID, body string) error {
	return c.graphql(ctx, `
		mutation UpdateComment($id: ID!, $body: String!) {
		  updateDiscussionComment(input: {commentId: $id, body: $body}) {
		    comment { id }
		  }
		}`, map[string]any{"id": commentID, "body": body}, nil)
}

// DeleteComment removes a comment.
func (c *Client) DeleteComment(ctx context.Context, commentID string) error {
	return c.graphql(ctx, `
		mutation DeleteComment($id: ID!) {
		  deleteDiscussionComment(input: {id: $id}) {
		    clientMutationId
		  }
		}`, map[string]any{"id": commentID}, nil)
}

// --- ExternalRef helpers ---

// ParseThreadRef splits "{owner}/{repo}/{number}" into its parts.
func ParseThreadRef(ref string) (owner, repo string, number int, err error) {
	parts := strings.SplitN(ref, "/", 3)
	if len(parts) != 3 {
		return "", "", 0, fmt.Errorf("invalid github-discussions thread ref %q", ref)
	}
	n, err := strconv.Atoi(parts[2])
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid discussion number in ref %q", ref)
	}
	return parts[0], parts[1], n, nil
}

// ThreadRef formats "{owner}/{repo}/{number}".
func ThreadRef(owner, repo string, number int) string {
	return fmt.Sprintf("%s/%s/%d", owner, repo, number)
}

// ParseContainerRef splits "{owner}/{repo}#{categoryId}" into its parts.
// Returns an error if the categoryId is missing.
func ParseContainerRef(ref string) (owner, repo, categoryID string, err error) {
	hashIdx := strings.LastIndex(ref, "#")
	if hashIdx < 0 {
		return "", "", "", fmt.Errorf("github-discussions container ref %q must include a category (owner/repo#categoryId)", ref)
	}
	repoRef := ref[:hashIdx]
	categoryID = ref[hashIdx+1:]
	parts := strings.SplitN(repoRef, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", fmt.Errorf("invalid github-discussions container ref %q", ref)
	}
	return parts[0], parts[1], categoryID, nil
}

// CommentMessageRef formats "comment:{nodeId}".
func CommentMessageRef(nodeID string) string { return "comment:" + nodeID }

// DiscussionMessageRef formats "discussion:{nodeId}".
func DiscussionMessageRef(nodeID string) string { return "discussion:" + nodeID }

// ParseMessageRef returns the node ID and whether it is a comment (vs
// discussion body) reference.
func ParseMessageRef(ref string) (nodeID string, isComment bool, err error) {
	if id, ok := strings.CutPrefix(ref, "comment:"); ok {
		return id, true, nil
	}
	if id, ok := strings.CutPrefix(ref, "discussion:"); ok {
		return id, false, nil
	}
	return "", false, fmt.Errorf("invalid github-discussions message ref %q", ref)
}

// --- internal GraphQL helper ---

func (c *Client) graphql(ctx context.Context, query string, variables map[string]any, dst any) error {
	payload, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": variables,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/graphql", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github graphql: HTTP %d", resp.StatusCode)
	}

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return err
	}
	if len(envelope.Errors) > 0 {
		msgs := make([]string, len(envelope.Errors))
		for i, e := range envelope.Errors {
			msgs[i] = e.Message
		}
		return fmt.Errorf("github graphql: %s", strings.Join(msgs, "; "))
	}
	if dst != nil && len(envelope.Data) > 0 {
		return json.Unmarshal(envelope.Data, dst)
	}
	return nil
}
