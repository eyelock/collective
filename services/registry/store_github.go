// github-repo store backend (ADR-0079 + ADR-0070).
//
// A github-repo store references a partner's OWN repository. The platform reads and
// references the material; it does not warehouse it (ADR-0003). At rung 1 the backend
// is read/reference only (CanWrite=false) — read/list is the promise; write is a
// future rung. Credentials come from the owner's partner_integrations row (ADR-0070),
// resolved + decrypted by the store layer and handed in as a bearer token.
//
// The backend depends on a small githubContents seam (not the full GitHub client) so
// the read/reference capability set is unit-testable without live GitHub: the e2e
// cannot reach a real repo, so store_github_test.go exercises this with a fake.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// githubContents is the minimal GitHub Contents API surface the backend needs:
// list a repo path and fetch one file. A fake implements this in tests.
type githubContents interface {
	// ListPath returns the file entries at a repo path ("" = root).
	ListPath(ctx context.Context, repo, path string) ([]githubEntry, error)
	// GetFile returns the raw bytes of a file at a repo path.
	GetFile(ctx context.Context, repo, path string) ([]byte, githubEntry, error)
}

type githubEntry struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Type string `json:"type"` // "file" | "dir"
	Size int64  `json:"size"`
}

// githubRepoBackend reads/references a partner's repo over the Contents API.
type githubRepoBackend struct {
	client githubContents
}

func (githubRepoBackend) Type() string { return "github-repo" }

// Caps: read/reference only at rung 1 — list + get, no write.
func (githubRepoBackend) Caps() BackendCaps {
	return BackendCaps{CanList: true, CanGet: true, CanWrite: false}
}

func (b githubRepoBackend) List(ctx context.Context, ref StoreRef) ([]BackendItem, error) {
	entries, err := b.client.ListPath(ctx, ref.Repo, "")
	if err != nil {
		return nil, err
	}
	out := make([]BackendItem, 0, len(entries))
	for _, e := range entries {
		if e.Type != "file" {
			continue
		}
		out = append(out, BackendItem{Key: e.Path, Title: e.Name, SizeBytes: e.Size})
	}
	return out, nil
}

func (b githubRepoBackend) Get(ctx context.Context, ref StoreRef, key string) (io.ReadCloser, BackendItem, error) {
	body, e, err := b.client.GetFile(ctx, ref.Repo, key)
	if err != nil {
		return nil, BackendItem{}, err
	}
	return io.NopCloser(strings.NewReader(string(body))), BackendItem{Key: e.Path, Title: e.Name, SizeBytes: e.Size}, nil
}

// Put / Delete are unsupported at rung 1 (read/reference promise).
func (githubRepoBackend) Put(context.Context, StoreRef, string, io.Reader, BackendItem) (BackendItem, error) {
	return BackendItem{}, ErrUnsupported
}

func (githubRepoBackend) Delete(context.Context, StoreRef, string) error {
	return ErrUnsupported
}

// --- real HTTP Contents client ----------------------------------------------

// githubHTTPContents is the live GitHub Contents API client. token is the partner's
// decrypted credential (ADR-0070). apiBase is overridable for tests.
type githubHTTPContents struct {
	apiBase string
	token   string
	client  *http.Client
}

func newGithubHTTPContents(apiBase, token string, hc *http.Client) githubHTTPContents {
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	return githubHTTPContents{apiBase: apiBase, token: token, client: hc}
}

type ghContentsResp struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Size     int64  `json:"size"`
	Content  string `json:"content"`  // base64 for a single file
	Encoding string `json:"encoding"` // "base64"
}

func (c githubHTTPContents) ListPath(ctx context.Context, repo, path string) ([]githubEntry, error) {
	u := fmt.Sprintf("%s/repos/%s/contents/%s", c.apiBase, repo, url.PathEscape(strings.TrimPrefix(path, "/")))
	body, err := c.do(ctx, u)
	if err != nil {
		return nil, err
	}
	var arr []ghContentsResp
	if err := json.Unmarshal(body, &arr); err != nil {
		// A single-file path returns an object, not an array — not a directory listing.
		return nil, fmt.Errorf("github-repo: list %s: not a directory", path)
	}
	out := make([]githubEntry, 0, len(arr))
	for _, e := range arr {
		out = append(out, githubEntry{Path: e.Path, Name: e.Name, Type: e.Type, Size: e.Size})
	}
	return out, nil
}

func (c githubHTTPContents) GetFile(ctx context.Context, repo, path string) ([]byte, githubEntry, error) {
	u := fmt.Sprintf("%s/repos/%s/contents/%s", c.apiBase, repo, url.PathEscape(strings.TrimPrefix(path, "/")))
	body, err := c.do(ctx, u)
	if err != nil {
		return nil, githubEntry{}, err
	}
	var obj ghContentsResp
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, githubEntry{}, fmt.Errorf("github-repo: get %s: %w", path, err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(obj.Content, "\n", ""))
	if err != nil {
		return nil, githubEntry{}, fmt.Errorf("github-repo: decode %s: %w", path, err)
	}
	return raw, githubEntry{Path: obj.Path, Name: obj.Name, Type: "file", Size: obj.Size}, nil
}

func (c githubHTTPContents) do(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github-repo: %s -> %d", u, resp.StatusCode)
	}
	return body, nil
}
