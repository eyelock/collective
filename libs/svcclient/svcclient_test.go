package svcclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// captured records what the upstream server saw, so each test can assert the
// client wired identity through correctly.
type captured struct {
	method string
	path   string
	rawQ   string
	auth   string
	ctype  string
	body   string
}

// newServer returns a Client pointed at an httptest server that records the
// request and replies with status/respBody.
func newServer(t *testing.T, status int, respBody string) (*Client, *captured) {
	t.Helper()
	got := &captured{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method = r.Method
		got.path = r.URL.Path
		got.rawQ = r.URL.RawQuery
		got.auth = r.Header.Get("Authorization")
		got.ctype = r.Header.Get("Content-Type")
		b := make([]byte, r.ContentLength)
		if r.ContentLength > 0 {
			_, _ = r.Body.Read(b)
		}
		got.body = string(b)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	}))
	t.Cleanup(ts.Close)
	return New(ts.URL), got
}

func TestCall_QueryIdentityMerged(t *testing.T) {
	c, got := newServer(t, http.StatusOK, "ok")
	id := Identity{Query: url.Values{"collective_id": {"c0"}, "caller": {"p1"}}}
	// path already carries a query param — identity must merge, not clobber.
	_, status, err := c.Call(context.Background(), http.MethodDelete, "/v1/workspaces/acme?force=true", nil, id)
	if err != nil {
		t.Fatalf("Call err: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if got.method != http.MethodDelete {
		t.Errorf("method = %q", got.method)
	}
	q, _ := url.ParseQuery(got.rawQ)
	if q.Get("collective_id") != "c0" || q.Get("caller") != "p1" || q.Get("force") != "true" {
		t.Errorf("query not merged: %q", got.rawQ)
	}
	if got.auth != "" {
		t.Errorf("unexpected auth header %q", got.auth)
	}
}

func TestCall_BearerIdentityAndBody(t *testing.T) {
	c, got := newServer(t, http.StatusOK, "{}")
	_, _, err := c.Call(context.Background(), http.MethodPost, "/v1/interactions", []byte(`{"q":1}`), Identity{Bearer: "tok"})
	if err != nil {
		t.Fatalf("Call err: %v", err)
	}
	if got.auth != "Bearer tok" {
		t.Errorf("auth = %q", got.auth)
	}
	if got.ctype != "application/json" {
		t.Errorf("content-type = %q", got.ctype)
	}
	if got.body != `{"q":1}` {
		t.Errorf("body = %q", got.body)
	}
}

func TestCall_NoIdentity(t *testing.T) {
	c, got := newServer(t, http.StatusOK, "csv,data")
	body, status, err := c.Call(context.Background(), http.MethodGet, "/v1/usage?format=csv", nil, Identity{})
	if err != nil {
		t.Fatalf("Call err: %v", err)
	}
	if status != http.StatusOK || string(body) != "csv,data" {
		t.Errorf("got status=%d body=%q", status, body)
	}
	if got.auth != "" {
		t.Errorf("unexpected auth %q", got.auth)
	}
	if got.rawQ != "format=csv" {
		t.Errorf("query = %q", got.rawQ)
	}
}

func TestGetJSON_OK(t *testing.T) {
	c, _ := newServer(t, http.StatusOK, `{"workspace_id":"w1","n":2}`)
	m, err := c.GetJSON(context.Background(), "/v1/workspaces/acme", Identity{})
	if err != nil {
		t.Fatalf("GetJSON err: %v", err)
	}
	if m["workspace_id"] != "w1" {
		t.Errorf("workspace_id = %v", m["workspace_id"])
	}
}

func TestGetJSON_Non200IsError(t *testing.T) {
	c, _ := newServer(t, http.StatusForbidden, "denied")
	if _, err := c.GetJSON(context.Background(), "/v1/x", Identity{}); err == nil {
		t.Fatal("expected error on 403")
	}
}

func TestGetJSON_BadBodyIsError(t *testing.T) {
	c, _ := newServer(t, http.StatusOK, "not json")
	if _, err := c.GetJSON(context.Background(), "/v1/x", Identity{}); err == nil {
		t.Fatal("expected error on unparseable body")
	}
}

func TestCall_TransportErrorSurfaces(t *testing.T) {
	c := New("http://127.0.0.1:0") // nothing listening
	if _, _, err := c.Call(context.Background(), http.MethodGet, "/x", nil, Identity{}); err == nil {
		t.Fatal("expected transport error")
	}
}

func TestNextLink(t *testing.T) {
	cases := []struct {
		name, header, want string
	}{
		{"absent", "", ""},
		{"simple next", `</v1/items?after=abc>; rel="next"`, "/v1/items?after=abc"},
		{"unquoted rel", `</v1/items?after=abc>; rel=next`, "/v1/items?after=abc"},
		// our sort param is comma-separated — the comma is inside the href and must
		// not be mistaken for the separator between two Link entries.
		{"comma in url", `</v1/x?sort=-created_at,id&after=z>; rel="next"`, "/v1/x?sort=-created_at,id&after=z"},
		{"next among many", `</v1/x?after=5>; rel="next", </v1/x>; rel="first"`, "/v1/x?after=5"},
		{"next after prev", `</v1/x>; rel="prev", </v1/x?after=5>; rel="next"`, "/v1/x?after=5"},
		{"prev only", `</v1/x?before=1>; rel="prev"`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			if tc.header != "" {
				h.Set("Link", tc.header)
			}
			if got := NextLink(h); got != tc.want {
				t.Errorf("NextLink(%q) = %q, want %q", tc.header, got, tc.want)
			}
		})
	}
}

// TestListAll_FollowsChain serves three pages of a bare JSON array, each but the
// last advertising the next via a root-relative rel="next" Link, and asserts
// ListAll concatenates every row and stops when the link is gone.
func TestListAll_FollowsChain(t *testing.T) {
	var paths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		switch r.URL.Query().Get("after") {
		case "":
			w.Header().Set("Link", `</items?after=2>; rel="next"`)
			_, _ = w.Write([]byte(`[1,2]`))
		case "2":
			w.Header().Set("Link", `</items?after=4>; rel="next"`)
			_, _ = w.Write([]byte(`[3,4]`))
		default: // after=4 — last page, no Link
			_, _ = w.Write([]byte(`[5]`))
		}
	}))
	t.Cleanup(ts.Close)

	rows, err := ListAll(context.Background(), New(ts.URL), "/items", Identity{})
	if err != nil {
		t.Fatalf("ListAll err: %v", err)
	}
	if got := len(rows); got != 5 {
		t.Fatalf("got %d rows, want 5 (%v)", got, paths)
	}
	if len(paths) != 3 {
		t.Errorf("walked %d pages, want 3: %v", len(paths), paths)
	}
}

func TestListAll_NonArrayBodyErrors(t *testing.T) {
	c, _ := newServer(t, http.StatusOK, `{"not":"an array"}`)
	if _, err := ListAll(context.Background(), c, "/items", Identity{}); err == nil {
		t.Fatal("expected error on non-array page body")
	}
}

func TestTotalCount(t *testing.T) {
	cases := []struct {
		name   string
		header string
		want   int
	}{
		{"absent", "", -1},
		{"valid", "42", 42},
		{"zero", "0", 0},
		{"unparseable", "not-a-number", -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			if tc.header != "" {
				h.Set("X-Total-Count", tc.header)
			}
			if got := TotalCount(h); got != tc.want {
				t.Errorf("TotalCount = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestStream_DoesNotFollowRedirect guards against a peer's auth layer bouncing
// an unauthenticated stream request to a login page: if the client followed
// that 3xx transparently, relaySSE (services/web/handlers_stream.go) would
// see a 200 and pipe the login page's HTML straight to the browser's
// EventSource instead of rejecting the stream. Stream must hand back the
// redirect response itself, unfollowed, so the caller's status check catches it.
func TestStream_DoesNotFollowRedirect(t *testing.T) {
	loginHit := false
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loginHit = true
		_, _ = w.Write([]byte("<html>Sign in to your account</html>"))
	}))
	t.Cleanup(login.Close)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, login.URL, http.StatusFound)
	}))
	t.Cleanup(ts.Close)

	resp, err := New(ts.URL).Stream(context.Background(), "/v1/discussions/d1/stream", Identity{Bearer: "stale"})
	if err != nil {
		t.Fatalf("Stream err: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusFound {
		t.Errorf("status = %d, want %d (redirect unfollowed)", resp.StatusCode, http.StatusFound)
	}
	if loginHit {
		t.Error("Stream followed the redirect to the login server — it must not")
	}
}

func TestCallResp_SurfacesHeader(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `</items?after=9>; rel="next"`)
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(ts.Close)
	resp, err := New(ts.URL).CallResp(context.Background(), http.MethodGet, "/items", nil, Identity{})
	if err != nil {
		t.Fatalf("CallResp err: %v", err)
	}
	if NextLink(resp.Header) != "/items?after=9" {
		t.Errorf("header not surfaced: %q", resp.Header.Get("Link"))
	}
}
