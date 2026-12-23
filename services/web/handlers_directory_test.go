package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/svcclient"
)

// directoryFixture wires a registry with two members (one Partner, one
// Associate), two agents (one partner-owned, one collective-scoped via
// owner_scope), and a /v1/members/counts breakdown. seam_test.go's fakeCaller
// ignores query params when routing (matches by path only), so this fixture
// is only valid for tests that don't depend on ?tier=/?limit=/?offset=
// actually narrowing what comes back — see dirQueryFakeCaller below for those.
func directoryFixture() *fakeCaller {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[
		{"partner_id":"p-kai","username":"kai","display_name":"Kai Tanaka","tier":"partner"},
		{"partner_id":"p-noor","username":"noor","display_name":"Noor Hassan","tier":"associate"}
	]`)
	reg.on(http.MethodGet, "/v1/members/counts", http.StatusOK, `{"partner":1,"associate":1}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[
		{"agent_id":"ag-1","name":"site-photos","owner_username":"kai","owner_scope":"partner"},
		{"agent_id":"ag-2","name":"concierge","owner_scope":"collective"}
	]`)
	return reg
}

// renderDirectory runs handleDirectory (via newTestServer's *fakeCaller) and
// returns the rendered body.
func renderDirectory(t *testing.T, reg *fakeCaller, query string) string {
	t.Helper()
	s := newTestServer(t, reg, nil, nil)
	return renderDirectoryOn(t, s, query)
}

// renderDirectoryOn runs handleDirectory against an already-built server
// (needed for dirQueryFakeCaller, which doesn't satisfy newTestServer's
// *fakeCaller parameter type) and returns the rendered body.
func renderDirectoryOn(t *testing.T, s *server, query string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleDirectory(rec, ctxReq(http.MethodGet, "/directory"+query, "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	return rec.Body.String()
}

// dirTestServer builds a minimal server around a dirQueryFakeCaller.
func dirTestServer(t *testing.T, reg *dirQueryFakeCaller) *server {
	t.Helper()
	tpls, err := parseTemplates()
	if err != nil {
		t.Fatalf("parseTemplates: %v", err)
	}
	return &server{
		logger:    discardLogger(),
		registry:  reg,
		gateway:   newFake(),
		meter:     newFake(),
		templates: tpls,
		sessions:  map[string]*session{},
		pkce:      map[string]string{},
	}
}

// The default view lists everyone and everything, with tier/type badges and
// links to each context. No UUIDs anywhere (standing product rule).
func TestDirectory_listsTieredPeopleAndAgents(t *testing.T) {
	body := renderDirectory(t, directoryFixture(), "")

	for _, want := range []string{
		"Kai Tanaka", "Noor Hassan", // people by display name
		"site-photos", "concierge", // agents by name
		// Rows tag themselves as the provenance (ADR-0098); agents are
		// owner-qualified, collective-scoped under the reserved segment.
		`href="/people/kai?from=directory"`, `href="/people/noor?from=directory"`,
		`href="/agents/kai/site-photos?from=directory"`, `href="/agents/collective/concierge?from=directory"`,
		">Partner<", ">Associate<", // tier badges
	} {
		if !strings.Contains(body, want) {
			t.Errorf("directory body missing %q\n---\n%s", want, body)
		}
	}

	// No UUIDs: the partner_id / agent_id values must never reach the markup.
	for _, uuid := range []string{"p-kai", "p-noor", "ag-1", "ag-2"} {
		if strings.Contains(body, uuid) {
			t.Errorf("directory leaked id %q into the UI\n---\n%s", uuid, body)
		}
	}
}

// owner_scope is honoured defensively: a collective-scoped agent renders as the
// collective's (no partner attribution); a partner-owned agent shows its owner.
func TestDirectory_collectiveAgentScope(t *testing.T) {
	body := renderDirectory(t, directoryFixture(), "")
	if !strings.Contains(body, "Collective agent") {
		t.Errorf("collective-scoped agent not labelled\n---\n%s", body)
	}
	if !strings.Contains(body, "by kai") {
		t.Errorf("partner-owned agent should attribute its owner\n---\n%s", body)
	}
}

// When /v1/agents rows carry no owner_scope (current develop, pre-ADR-0094),
// every agent degrades gracefully to partner-owned — never crashing, never
// rendering a collective badge it has no basis for.
func TestDirectory_ownerScopeAbsentDegradesGracefully(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/counts", http.StatusOK, `{"partner":0,"associate":0}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"ag-x","name":"helper","owner_username":"kai"}]`)
	body := renderDirectory(t, reg, "")
	if !strings.Contains(body, "helper") {
		t.Errorf("agent missing\n---\n%s", body)
	}
	if strings.Contains(body, "Collective agent") {
		t.Errorf("no owner_scope must NOT yield a collective badge\n---\n%s", body)
	}
}

// The directory is built from the registry, not interaction history: an entity
// the registry doesn't return simply isn't there. This is the structural
// resolvable-only guarantee (a deleted agent cannot be offered).
func TestDirectory_onlyRegistryResolvableEntities(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"p-kai","username":"kai","display_name":"Kai","tier":"partner"}]`)
	reg.on(http.MethodGet, "/v1/members/counts", http.StatusOK, `{"partner":1,"associate":0}`)
	// A withdrawn/deleted agent is absent from /v1/agents by construction.
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	body := renderDirectory(t, reg, "")
	if strings.Contains(body, "poem-of-the-day-e2e") {
		t.Errorf("a non-resolvable name must never appear\n---\n%s", body)
	}
	if !strings.Contains(body, `href="/people/kai?from=directory"`) {
		t.Errorf("resolvable member should be listed\n---\n%s", body)
	}
}

// A failed source degrades to a Note, never a broken page (best-effort render).
func TestDirectory_sourceFailureShowsNote(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusInternalServerError, `{}`)
	reg.on(http.MethodGet, "/v1/members/counts", http.StatusOK, `{"partner":0,"associate":0}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	body := renderDirectory(t, reg, "")
	// html/template escapes the apostrophe, so match the unambiguous tail.
	if !strings.Contains(body, "load members right now") {
		t.Errorf("expected a members-failure note\n---\n%s", body)
	}
}

// dirQueryFakeCaller is a registry fake that routes by the FULL request
// (path + query), unlike seam_test.go's fakeCaller (path only) — needed here
// because #599's per-tier fetch is the same /v1/members path with a different
// ?tier= value, and a query-blind fake can't tell those apart.
type dirQueryFakeCaller struct {
	responses map[string]struct {
		status int
		body   string
		link   string
		total  string
	}
	seen []string
}

func newDirQueryFake() *dirQueryFakeCaller {
	return &dirQueryFakeCaller{responses: map[string]struct {
		status int
		body   string
		link   string
		total  string
	}{}}
}

func (f *dirQueryFakeCaller) on(fullPath string, status int, body string) *dirQueryFakeCaller {
	f.responses[fullPath] = struct {
		status int
		body   string
		link   string
		total  string
	}{status, body, "", ""}
	return f
}

func (f *dirQueryFakeCaller) onPaged(fullPath string, status int, body, link, total string) *dirQueryFakeCaller {
	f.responses[fullPath] = struct {
		status int
		body   string
		link   string
		total  string
	}{status, body, link, total}
	return f
}

func (f *dirQueryFakeCaller) lookup(path string) (int, string, string, string) {
	f.seen = append(f.seen, path)
	if r, ok := f.responses[path]; ok {
		return r.status, r.body, r.link, r.total
	}
	return http.StatusOK, "{}", "", ""
}

func (f *dirQueryFakeCaller) Call(_ context.Context, _, path string, _ []byte, _ svcclient.Identity) ([]byte, int, error) {
	status, body, _, _ := f.lookup(path)
	return []byte(body), status, nil
}
func (f *dirQueryFakeCaller) CallWithContentType(ctx context.Context, method, path string, body []byte, _ string, id svcclient.Identity) ([]byte, int, error) {
	return f.Call(ctx, method, path, body, id)
}
func (f *dirQueryFakeCaller) CallResp(_ context.Context, _, path string, _ []byte, _ svcclient.Identity) (svcclient.Response, error) {
	status, body, link, total := f.lookup(path)
	hdr := http.Header{}
	if link != "" {
		hdr.Set("Link", link)
	}
	if total != "" {
		hdr.Set("X-Total-Count", total)
	}
	return svcclient.Response{Body: []byte(body), Status: status, Header: hdr}, nil
}
func (f *dirQueryFakeCaller) GetJSON(ctx context.Context, path string, id svcclient.Identity) (map[string]any, error) {
	body, status, err := f.Call(ctx, http.MethodGet, path, nil, id)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, errors.New(http.StatusText(status))
	}
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	return m, nil
}
func (f *dirQueryFakeCaller) Stream(_ context.Context, _ string, _ svcclient.Identity) (*http.Response, error) {
	return nil, nil
}

// The filter narrows to one tier/type, paged over the registry's own
// filtered query (#599) — not a client-side slice of one mixed page. Each
// filter's fixture response differs by tier so a wrong query param would be
// caught (unlike a query-blind fake, which can't distinguish them).
func TestDirectory_filtersPageOverTheRegistrysFilteredQuery(t *testing.T) {
	reg := newDirQueryFake().
		on("/v1/members/counts", http.StatusOK, `{"partner":1,"associate":1}`).
		on("/v1/agents?limit=1", http.StatusOK, `[]`).
		onPaged("/v1/members?tier=partner", http.StatusOK,
			`[{"username":"kai","display_name":"Kai Tanaka","tier":"partner"}]`, "", "1").
		onPaged("/v1/members?tier=associate", http.StatusOK,
			`[{"username":"noor","display_name":"Noor Hassan","tier":"associate"}]`, "", "1").
		onPaged("/v1/agents", http.StatusOK,
			`[{"agent_id":"ag-1","name":"site-photos","owner_username":"kai","owner_scope":"partner"},{"agent_id":"ag-2","name":"concierge","owner_scope":"collective"}]`,
			"", "2")

	cases := []struct {
		filter        string
		want, notWant []string
	}{
		{"?filter=partners", []string{"Kai Tanaka"}, []string{"Noor Hassan", "site-photos", "concierge"}},
		{"?filter=associates", []string{"Noor Hassan"}, []string{"Kai Tanaka", "site-photos", "concierge"}},
		{"?filter=agents", []string{"site-photos", "concierge"}, []string{"Kai Tanaka", "Noor Hassan"}},
	}
	s := dirTestServer(t, reg)
	for _, c := range cases {
		body := renderDirectoryOn(t, s, c.filter)
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q\n---\n%s", c.filter, w, body)
			}
		}
		for _, nw := range c.notWant {
			if strings.Contains(body, `>`+nw+`<`) || strings.Contains(body, `<strong>`+nw+`</strong>`) {
				t.Errorf("%s: should not list %q\n---\n%s", c.filter, nw, body)
			}
		}
	}
}

// A single-tier filter gets a real numbered pager (buildPager), built from
// that tier's own X-Total-Count — never the unfiltered grand total.
func TestDirectory_filteredViewGetsARealPager(t *testing.T) {
	reg := newDirQueryFake().
		on("/v1/members/counts", http.StatusOK, `{"partner":12,"associate":0}`).
		on("/v1/agents?limit=1", http.StatusOK, `[]`).
		onPaged("/v1/members?limit=5&offset=5&tier=partner", http.StatusOK,
			`[{"username":"u5","tier":"partner"}]`, "", "12")

	body := renderDirectoryOn(t, dirTestServer(t, reg), "?filter=partners&limit=5&offset=5")
	if !strings.Contains(body, `href="/directory?filter=partners&amp;limit=5&amp;offset=0"`) {
		t.Errorf("expected a Previous link preserving filter=partners\n---\n%s", body)
	}
	if !strings.Contains(body, `href="/directory?filter=partners&amp;limit=5&amp;offset=10"`) {
		t.Errorf("expected a Next link preserving filter=partners\n---\n%s", body)
	}
}

// The unfiltered "All" view stays a defensive-cap render (CONTRIBUTING.md):
// first page of each source, concatenated, no page-N nav — never a merge-pager.
func TestDirectory_unfilteredAllViewIsCappedNotPaged(t *testing.T) {
	reg := newDirQueryFake().
		on("/v1/members/counts", http.StatusOK, `{"partner":2,"associate":0}`).
		on("/v1/agents?limit=1", http.StatusOK, `[]`).
		on("/v1/agents", http.StatusOK, `[]`).
		onPaged("/v1/members", http.StatusOK,
			`[{"username":"kai","tier":"partner"}]`,
			`</v1/members?offset=1>; rel="next"`, "2")

	body := renderDirectoryOn(t, dirTestServer(t, reg), "")
	// The pager partial's own current-page marker (col-pager's span), not the
	// unrelated sidebar-nav "current page" indicator (base.html also emits
	// aria-current="page" for the active nav item) — a bare aria-current="page"
	// substring check would false-positive on that.
	if strings.Contains(body, `class="col-pager"`) {
		t.Errorf("unfiltered All view must not render a numbered pager\n---\n%s", body)
	}
	if !strings.Contains(body, "Showing the first page of people and agents") {
		t.Errorf("expected the capped-view note\n---\n%s", body)
	}
	if !strings.Contains(body, "kai") {
		t.Errorf("expected the first page of members concatenated in\n---\n%s", body)
	}
}
