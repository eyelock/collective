package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/svcclient"
)

// errMeterDown is a canned transport error for the onErr fake route.
var errMeterDown = errors.New("meter unreachable")

// Shared test scaffolding for the ADR-0030/ADR-0029 web seam. web is an HTTP
// proxy — its only outbound dependency is the svcclient.Caller to each peer
// (registry/gateway/meter). fakeCaller stands in for those so handlers can be
// driven against canned upstream responses with no live services, mirroring
// how the gateway tests invokeAgent via httptest.

const (
	tPartner    = "11111111-1111-1111-1111-111111111111"
	tUser       = "alice"
	tCollective = "c-uuid"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeReq records one upstream call so a test can assert identity/body wiring.
type fakeReq struct {
	method string
	path   string
	body   []byte
	id     svcclient.Identity
}

// fakeResp is the canned answer for a route.
type fakeResp struct {
	body   string
	status int
	link   string // optional RFC 8288 Link header value (ADR-0139 list reads)
	total  string // optional X-Total-Count header value (ADR-0139 §8)
	err    error
}

// fakeCaller is a programmable svcclient.Caller. Routes are keyed by
// "METHOD /path" (query stripped); unmatched calls fall back to def. Every
// call is recorded in seen.
type fakeCaller struct {
	routes map[string]fakeResp
	def    fakeResp
	seen   []fakeReq
	// streamBody / streamErr / streamStatus drive Stream() for relay tests.
	streamBody   string
	streamErr    error
	streamStatus int
}

func newFake() *fakeCaller {
	return &fakeCaller{routes: map[string]fakeResp{}, def: fakeResp{status: http.StatusOK, body: "{}"}}
}

// on registers a canned response for METHOD path (path matched without query).
func (f *fakeCaller) on(method, path string, status int, body string) *fakeCaller {
	f.routes[method+" "+path] = fakeResp{status: status, body: body}
	return f
}

// onList registers a bare-array list response (ADR-0139) with an optional Link
// header value (empty = last page). Read back via CallResp / svcclient.NextLink.
func (f *fakeCaller) onList(method, path string, status int, body, link string) *fakeCaller {
	f.routes[method+" "+path] = fakeResp{status: status, body: body, link: link}
	return f
}

// onTotal registers a bare-array list response (ADR-0139) carrying an
// X-Total-Count header — the collection total read back via svcclient.TotalCount.
func (f *fakeCaller) onTotal(method, path string, status int, body, total string) *fakeCaller {
	f.routes[method+" "+path] = fakeResp{status: status, body: body, total: total}
	return f
}

// onErr registers a transport error for METHOD path.
func (f *fakeCaller) onErr(method, path string, err error) *fakeCaller {
	f.routes[method+" "+path] = fakeResp{err: err}
	return f
}

// lookup tries an EXACT method+path match first (query included) — this is
// what lets onList register a second page at its literal "?limit=&offset="
// URL (see onNextPage) so a registryListAll walk actually advances instead of
// re-fetching the same canned page-1 response forever. Falling back to the
// query-stripped match preserves every existing single-page registration.
func (f *fakeCaller) lookup(method, path string) fakeResp {
	if r, ok := f.routes[method+" "+path]; ok {
		return r
	}
	clean := path
	if i := strings.IndexByte(clean, '?'); i >= 0 {
		clean = clean[:i]
	}
	if r, ok := f.routes[method+" "+clean]; ok {
		return r
	}
	return f.def
}

// onNextPage registers the exact URL a Link: rel="next" header points at
// (query included) as its own route — the continuation page of a multi-page
// registryListAll walk. Pass link="" on this page's response to end the walk
// (no further Link header), or another onNextPage URL to chain a third page.
func (f *fakeCaller) onNextPage(method, nextURL string, status int, body, link string) *fakeCaller {
	f.routes[method+" "+nextURL] = fakeResp{status: status, body: body, link: link}
	return f
}

func (f *fakeCaller) Call(_ context.Context, method, path string, body []byte, id svcclient.Identity) ([]byte, int, error) {
	f.seen = append(f.seen, fakeReq{method: method, path: path, body: body, id: id})
	r := f.lookup(method, path)
	if r.err != nil {
		return nil, 0, r.err
	}
	return []byte(r.body), r.status, nil
}

// CallWithContentType records the same way Call does — the content type is
// irrelevant to the fakes' route lookup (multipart uploads still match by path).
func (f *fakeCaller) CallWithContentType(ctx context.Context, method, path string, body []byte, _ string, id svcclient.Identity) ([]byte, int, error) {
	return f.Call(ctx, method, path, body, id)
}

// CallResp records the same way Call does; the canned fakes carry no Link
// header (pagination-header behaviour is exercised in svcclient's own tests).
func (f *fakeCaller) CallResp(ctx context.Context, method, path string, body []byte, id svcclient.Identity) (svcclient.Response, error) {
	b, status, err := f.Call(ctx, method, path, body, id)
	if err != nil {
		return svcclient.Response{}, err
	}
	hdr := http.Header{}
	r := f.lookup(method, path)
	if r.link != "" {
		hdr.Set("Link", r.link)
	}
	if r.total != "" {
		hdr.Set("X-Total-Count", r.total)
	}
	return svcclient.Response{Body: b, Status: status, Header: hdr}, nil
}

func (f *fakeCaller) GetJSON(ctx context.Context, path string, id svcclient.Identity) (map[string]any, error) {
	body, status, err := f.Call(ctx, http.MethodGet, path, nil, id)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", status, string(body))
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (f *fakeCaller) Stream(ctx context.Context, path string, id svcclient.Identity) (*http.Response, error) {
	f.seen = append(f.seen, fakeReq{method: http.MethodGet, path: path, id: id})
	if f.streamErr != nil {
		return nil, f.streamErr
	}
	status := f.streamStatus
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(f.streamBody)),
		Header:     http.Header{},
	}, nil
}

// lastTo returns the most recent recorded call whose path (query stripped)
// equals path, or nil.
func (f *fakeCaller) lastTo(method, path string) *fakeReq {
	for i := len(f.seen) - 1; i >= 0; i-- {
		c := f.seen[i]
		clean := c.path
		if j := strings.IndexByte(clean, '?'); j >= 0 {
			clean = clean[:j]
		}
		if c.method == method && clean == path {
			return &f.seen[i]
		}
	}
	return nil
}

// newTestServer builds a *server with real templates and the given fakes wired
// in for registry / gateway / meter. Pass nil for a peer to get a default fake.
func newTestServer(t *testing.T, reg, gw, meter *fakeCaller) *server {
	t.Helper()
	tpls, err := parseTemplates()
	if err != nil {
		t.Fatalf("parseTemplates: %v", err)
	}
	if reg == nil {
		reg = newFake()
	}
	if gw == nil {
		gw = newFake()
	}
	if meter == nil {
		meter = newFake()
	}
	return &server{
		logger:    discardLogger(),
		registry:  reg,
		gateway:   gw,
		meter:     meter,
		templates: tpls,
		sessions:  map[string]*session{},
		pkce:      map[string]string{},
	}
}

func testSession() *session {
	return &session{
		AccessToken:  "test.jwt.token",
		PartnerID:    tPartner,
		Username:     tUser,
		CollectiveID: tCollective,
	}
}

// ctxReq builds a request carrying the test session in context (as requireAuth
// would) plus any path values, ready to hand straight to a handler.
func ctxReq(method, target, body string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	ctx := context.WithValue(r.Context(), sessionCtxKey{}, testSession())
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}
