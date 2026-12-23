// Package svcclient is a small client for inter-service HTTP/JSON calls
// (ADR-0029). It exists so callers (gateway, web) share one way to reach a
// peer service.
//
// It carries no business logic and no domain types, and never touches a
// database (ADR-0029 anti-junk-drawer rules). The single thing that differs
// per peer — how the caller's identity is conveyed upstream — is captured by
// Identity and passed per call (identity is per-session, not per-client).
package svcclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Caller is the seam a consumer depends on, so tests can inject a fake instead
// of standing up an httptest server. *Client is the production implementation.
type Caller interface {
	Call(ctx context.Context, method, path string, body []byte, id Identity) ([]byte, int, error)
	// CallWithContentType is Call with an explicit upstream Content-Type, for the
	// rare non-JSON body (e.g. a multipart file upload the web proxies to the
	// registry's store-item endpoint). Empty contentType behaves like Call.
	CallWithContentType(ctx context.Context, method, path string, body []byte, contentType string, id Identity) ([]byte, int, error)
	// CallResp is Call that also surfaces the response headers — the list-read
	// path, which reads the RFC 8288 Link header for pagination (ADR-0139).
	CallResp(ctx context.Context, method, path string, body []byte, id Identity) (Response, error)
	GetJSON(ctx context.Context, path string, id Identity) (map[string]any, error)
	// Stream performs a GET and returns the LIVE response without reading or
	// closing its body — for long-lived responses (Server-Sent Events, ADR-0141).
	// The caller MUST close resp.Body; cancelling ctx terminates the stream.
	// Identity is conveyed exactly as Call does.
	Stream(ctx context.Context, path string, id Identity) (*http.Response, error)
}

// Response is a Call result that retains the response headers, for callers that
// need them (the list-read path reads the Link header — ADR-0139). A non-2xx
// Status is not an error; the caller decides, as with Call.
type Response struct {
	Body   []byte
	Status int
	Header http.Header
}

// Identity is how the caller is conveyed to the peer. Its zero value sends
// nothing (for a peer's public routes). Query params are merged into any query
// the path already carries; Bearer sets the Authorization header.
type Identity struct {
	Query  url.Values
	Bearer string
}

// Client is one configured peer: its base URL plus the http.Client to use. A
// nil HTTP falls back to http.DefaultClient, matching the prior hand-rolled
// helpers.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// New builds a Client for base. HTTP defaults to defaultClient.
func New(base string) *Client { return &Client{BaseURL: base} }

// defaultClient is the fallback when a Client has no HTTP set. It refuses to
// follow redirects: these are inter-service calls, so a 3xx (e.g. an
// auth-proxy in front of a peer bouncing an unauthenticated request to its
// login page) must surface as its real status to the caller, not be followed
// silently into a 200 carrying that login page's body. Callers already treat
// any non-2xx as the caller's problem to interpret (Call's doc comment);
// Stream in particular pipes its body straight to the browser, so a followed
// redirect there means literally forwarding someone else's login HTML.
var defaultClient = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

var _ Caller = (*Client)(nil)

// Call performs method against BaseURL+path, merging id.Query into the path's
// query string and setting the bearer header when present. It reads and
// returns the full body, the status code, and a transport error (a non-2xx
// status is NOT an error — callers decide, mirroring the helpers it replaces).
func (c *Client) Call(ctx context.Context, method, path string, body []byte, id Identity) ([]byte, int, error) {
	return c.CallWithContentType(ctx, method, path, body, "application/json", id)
}

// fullURL builds BaseURL+path with id.Query merged into the query string.
func (c *Client) fullURL(path string, q url.Values) (string, error) {
	full := strings.TrimRight(c.BaseURL, "/") + path
	if len(q) == 0 {
		return full, nil
	}
	u, err := url.Parse(full)
	if err != nil {
		return "", err
	}
	uq := u.Query()
	for k, vs := range q {
		for _, v := range vs {
			uq.Set(k, v)
		}
	}
	u.RawQuery = uq.Encode()
	return u.String(), nil
}

// CallWithContentType is Call with an explicit Content-Type for the request body.
func (c *Client) CallWithContentType(ctx context.Context, method, path string, body []byte, contentType string, id Identity) ([]byte, int, error) {
	r, err := c.do(ctx, method, path, body, contentType, id)
	return r.Body, r.Status, err
}

// CallResp is Call that also returns the response headers (ADR-0139 list reads).
func (c *Client) CallResp(ctx context.Context, method, path string, body []byte, id Identity) (Response, error) {
	return c.do(ctx, method, path, body, "application/json", id)
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, contentType string, id Identity) (Response, error) {
	full, err := c.fullURL(path, id.Query)
	if err != nil {
		return Response{}, err
	}

	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, full, bodyReader)
	if err != nil {
		return Response{}, err
	}
	if id.Bearer != "" {
		req.Header.Set("Authorization", "Bearer "+id.Bearer)
	}
	if body != nil && contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	httpc := c.HTTP
	if httpc == nil {
		httpc = defaultClient
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)
	return Response{Body: respBody, Status: resp.StatusCode, Header: resp.Header}, nil
}

// TotalCount reads the X-Total-Count header emitted by httpx.SetTotalCount.
// Returns -1 if absent or unparseable — callers should treat -1 as "unknown".
func TotalCount(hdr http.Header) int {
	v := hdr.Get("X-Total-Count")
	if v == "" {
		return -1
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return -1
	}
	return n
}

// StatusError carries the non-2xx HTTP status GetJSON collapses into an error,
// so a caller can distinguish a 401 (access token rejected — the session needs
// to re-authenticate) from any other failure without parsing the message
// string. Use errors.As to recover it.
type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body)
}

// BareListKey is where GetJSON stashes an ADR-0139 bare-array response body so
// callers built around a keyed map (e.g. web's listFromMap helper) can find it
// with a fallback lookup, the same way tools/demo-seed's client does. This is
// what lets GetJSON serve both the pre-ADR-0139 keyed-envelope shape and the
// current bare-array standard without every call site special-casing which
// endpoint uses which.
const BareListKey = "__bare_list__"

// GetJSON is the common case: GET expecting a 200 with a JSON body. A
// non-200 or unparseable body is returned as an error — a non-200 specifically
// as a *StatusError. A bare-array body (ADR-0139) is wrapped under
// BareListKey rather than rejected, so this one helper serves both response
// shapes.
func (c *Client) GetJSON(ctx context.Context, path string, id Identity) (map[string]any, error) {
	body, status, err := c.Call(ctx, http.MethodGet, path, nil, id)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, &StatusError{Status: status, Body: string(body)}
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var arr []any
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil, err
		}
		return map[string]any{BareListKey: arr}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// Stream issues a GET and hands back the live *http.Response without buffering or
// closing its body (cf. Call's io.ReadAll) — the seam for consuming an upstream
// SSE stream (ADR-0141). The caller owns resp.Body and must Close it; the request
// context terminates the stream. Uses the configured HTTP client (nil →
// defaultClient, which has no timeout — required for a long-lived stream — and
// does not follow redirects, see defaultClient).
func (c *Client) Stream(ctx context.Context, path string, id Identity) (*http.Response, error) {
	full, err := c.fullURL(path, id.Query)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, full, nil)
	if err != nil {
		return nil, err
	}
	if id.Bearer != "" {
		req.Header.Set("Authorization", "Bearer "+id.Bearer)
	}
	req.Header.Set("Accept", "text/event-stream")
	httpc := c.HTTP
	if httpc == nil {
		httpc = defaultClient
	}
	return httpc.Do(req)
}

// NextLink returns the href of the rel="next" link in an RFC 8288 Link header
// (ADR-0139), or "" if there is none — its absence is the "last page" signal.
//
// It extracts each href from inside its angle brackets before scanning params,
// so a URL that itself contains commas (our sort param is comma-separated, e.g.
// sort=-created_at,id) does not get mis-split into two links.
func NextLink(h http.Header) string {
	s := h.Get("Link")
	for len(s) > 0 {
		lt := strings.IndexByte(s, '<')
		if lt < 0 {
			break
		}
		gt := strings.IndexByte(s[lt+1:], '>')
		if gt < 0 {
			break
		}
		href := s[lt+1 : lt+1+gt]
		rest := s[lt+1+gt+1:]
		// Params for this link run until the next '<' (the next link) or the end.
		params := rest
		if nx := strings.IndexByte(rest, '<'); nx >= 0 {
			params, s = rest[:nx], rest[nx:]
		} else {
			s = ""
		}
		for _, p := range strings.Split(params, ";") {
			p = strings.TrimSpace(strings.Trim(strings.TrimSpace(p), ","))
			if p == `rel="next"` || p == "rel=next" {
				return href
			}
		}
	}
	return ""
}

// ListAll walks the rel="next" Link chain (ADR-0139) from path, GET-ing each
// page and concatenating the bare JSON arrays into one slice. It is for
// internal/background consumers that genuinely need every row (reconciliation,
// sweeps, aggregation) — interactive callers should page via the Link header
// instead. A non-200, a non-array body, or a transport error stops the walk
// with that error. maxPages is a runaway backstop, not a row cap.
func ListAll(ctx context.Context, c Caller, path string, id Identity) ([]json.RawMessage, error) {
	const maxPages = 10_000
	var all []json.RawMessage
	next := path
	for pages := 0; next != ""; pages++ {
		if pages >= maxPages {
			return nil, fmt.Errorf("svcclient.ListAll: exceeded %d pages walking %q — server may be looping rel=next", maxPages, path)
		}
		r, err := c.CallResp(ctx, http.MethodGet, next, nil, id)
		if err != nil {
			return nil, err
		}
		if r.Status != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d: %s", r.Status, string(r.Body))
		}
		var page []json.RawMessage
		if err := json.Unmarshal(r.Body, &page); err != nil {
			return nil, fmt.Errorf("svcclient.ListAll: page body is not a JSON array: %w", err)
		}
		all = append(all, page...)
		next = nextPath(NextLink(r.Header))
	}
	return all, nil
}

// nextPath reduces a Link href to the path+query CallResp expects (it prepends
// BaseURL). A root-relative href ("/v1/x?…", which our handlers emit) passes
// through; an absolute one is stripped to Path+RawQuery so the host/scheme from
// the header is not doubled onto BaseURL.
func nextPath(href string) string {
	if href == "" {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if u.RawQuery != "" {
		return u.Path + "?" + u.RawQuery
	}
	return u.Path
}
