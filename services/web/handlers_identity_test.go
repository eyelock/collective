package main

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const identitiesPath = "/v1/partners/alice/identity-links"

// identityPage renders the profile with the given links, carrying any cookies.
func identityPage(t *testing.T, links, target string, cookies ...*http.Cookie) string {
	t.Helper()
	reg := newFake().on(http.MethodGet, identitiesPath, http.StatusOK, `{"identities":[`+links+`]}`)
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodGet, target, "", nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return run(t, s.handleProfile, r).Body.String()
}

func link(id, adapter, integrationID, state string) string {
	return `{"identity_id":"` + id + `","adapter":"` + adapter + `","address":"handle-` + id + `",` +
		`"integration_id":"` + integrationID + `","integration_name":"Acme","state":"` + state + `"}`
}

func TestProfileIdentityStates(t *testing.T) {
	const prove = `/proof">`
	cases := []struct {
		name, link string
		want, not  []string
	}{
		{"proven", link("a", "slack", "i1", "proven"),
			[]string{"badge-success\">Proven", "Messages already credited to you stay yours"}, []string{prove, "Prove <code>"}},
		{"not proven", link("b", "slack", "i1", "not_proven"),
			[]string{"Not proven", "/workspace/identity-links/b/proof\""}, []string{"Prove <code>"}},
		{"held", link("c", "github", "i1", "held"),
			[]string{"Already proven by another member", "/workspace/identity-links/c/proof\""}, []string{"Prove <code>"}},
		{"an old link with no integration", link("d", "github", "", "not_proven"),
			[]string{"Remove it and link again", "/workspace/identity-links/d/delete"}, []string{"/identity-links/d/proof"}},
		{"an email link needs no integration", link("e", "email", "", "not_proven"),
			[]string{"/workspace/identity-links/e/proof\""}, []string{"Remove it and link again"}},
		{"waiting for a slack code", link("f", "slack", "i1", "waiting"),
			[]string{"/identity-links/f/proof/confirm", `name="code"`, "Send a new code"}, []string{"Line to post"}},
		{"waiting for an email code", link("g", "email", "", "waiting"),
			[]string{"/identity-links/g/proof/confirm"}, []string{"Line to post"}},
		{"waiting for a comment, line no longer held", link("h", "jira", "i1", "waiting"),
			[]string{"get a new one", "Get a new line"}, []string{"proof/confirm", "Line to post"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := identityPage(t, c.link, "/profile")
			for _, w := range c.want {
				if !strings.Contains(body, w) {
					t.Errorf("page lacks %q", w)
				}
			}
			for _, n := range c.not {
				if strings.Contains(body, n) {
					t.Errorf("page has %q", n)
				}
			}
		})
	}
}

func TestProfileLinksEmailWithoutAnIntegration(t *testing.T) {
	body := identityPage(t, "", "/profile")
	if !strings.Contains(body, `<option value="email">`) {
		t.Error("email should be offered with no integration bound")
	}
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleAddIdentity,
		ctxReq(http.MethodPost, "/workspace/identity-links", "integration=email&address=a%40example.com", nil))
	sent := reg.lastTo(http.MethodPost, identitiesPath)
	if sent == nil || !strings.Contains(string(sent.body), `"adapter":"email"`) || !strings.Contains(string(sent.body), `"integration_id":""`) {
		t.Fatalf("registry call = %+v", sent)
	}
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "notice=identity_linked") {
		t.Errorf("Location = %q", loc)
	}
}

// renderRedirect renders the page a redirect leads to, with the cookies it set.
func renderRedirect(t *testing.T, rec *httptest.ResponseRecorder, links string) string {
	t.Helper()
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || loc.Query().Get("tab") != "integration-identities" {
		t.Fatalf("code=%d Location=%q, want the identities tab", rec.Code, rec.Header().Get("Location"))
	}
	return identityPage(t, links, loc.RequestURI(), rec.Result().Cookies()...)
}

func TestProveByLine(t *testing.T) {
	const line = "Collective link: member alice, code ABCD2345"
	gw := newFake().on(http.MethodPost, "/v1/identity-links/h/proof", http.StatusOK,
		`{"status":"ok","method":"comment","line":"`+line+`","expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := run(t, s.handleProveIdentity,
		ctxReq(http.MethodPost, "/workspace/identity-links/h/proof", "", map[string]string{"identity_id": "h"}))
	body := renderRedirect(t, rec, link("h", "github", "i1", "waiting"))
	for _, want := range []string{line, "GitHub issue or discussion", "Check again", "Post the line below"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	// The line belongs to its own link, and only while that link waits.
	cookie := &http.Cookie{Name: proofCookie + "h", Value: base64.RawURLEncoding.EncodeToString([]byte(line))}
	for _, other := range []string{link("z", "github", "i1", "waiting"), link("h", "github", "i1", "proven")} {
		if strings.Contains(identityPage(t, other, "/profile", cookie), line) {
			t.Errorf("line shown for %s", other)
		}
	}
}

func TestProveByCode(t *testing.T) {
	gw := newFake().
		on(http.MethodPost, "/v1/identity-links/f/proof", http.StatusOK, `{"status":"ok","method":"code","expires_at":"2030-01-01T00:00:00Z"}`).
		on(http.MethodPost, "/v1/identity-links/f/proof/confirm", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)
	ids := map[string]string{"identity_id": "f"}
	body := renderRedirect(t, run(t, s.handleProveIdentity,
		ctxReq(http.MethodPost, "/workspace/identity-links/f/proof", "", ids)), link("f", "slack", "i1", "waiting"))
	if !strings.Contains(body, "Code sent. Enter it below.") || !strings.Contains(body, `name="code"`) {
		t.Error("page should say the code was sent and ask for it")
	}
	body = renderRedirect(t, run(t, s.handleConfirmIdentity,
		ctxReq(http.MethodPost, "/workspace/identity-links/f/proof/confirm", "code=+abcd2345+", ids)), link("f", "slack", "i1", "proven"))
	if !strings.Contains(body, "Handle proven.") {
		t.Error("page should say the handle is proven")
	}
	sent := gw.lastTo(http.MethodPost, "/v1/identity-links/f/proof/confirm")
	if sent == nil || string(sent.body) != `{"code":"abcd2345"}` {
		t.Errorf("confirm body = %+v", sent)
	}
}

func TestIdentityRefusalsAreShown(t *testing.T) {
	ids := map[string]string{"identity_id": "f"}
	const confirm = "/v1/identity-links/f/proof/confirm"
	refused := func(status int, reason string) *fakeCaller {
		body := `{"status":"denied","reason":"` + reason + `"}`
		return newFake().
			on(http.MethodPost, "/v1/identity-links/f/proof", status, body).
			on(http.MethodPost, confirm, status, body).
			on(http.MethodPost, identitiesPath, status, body).
			on(http.MethodDelete, "/v1/identity-links/f", status, body)
	}
	cases := []struct {
		name   string
		status int
		reason string
		call   func(*server) http.HandlerFunc
		req    *http.Request
		want   string
	}{
		{"wrong code", 400, "wrong code", func(s *server) http.HandlerFunc { return s.handleConfirmIdentity },
			ctxReq(http.MethodPost, confirm, "code=AAAA", ids), "Wrong code."},
		{"expired code", 400, "no code is waiting for this link; ask for a new one", func(s *server) http.HandlerFunc { return s.handleConfirmIdentity },
			ctxReq(http.MethodPost, confirm, "code=AAAA", ids), "No code is waiting for this link; ask for a new one."},
		{"held by another", 409, "already proven by another member", func(s *server) http.HandlerFunc { return s.handleConfirmIdentity },
			ctxReq(http.MethodPost, confirm, "code=AAAA", ids), "Already proven by another member."},
		{"too many starts", 429, "too many codes or lines asked for in the last hour; try again later", func(s *server) http.HandlerFunc { return s.handleProveIdentity },
			ctxReq(http.MethodPost, "/x", "", ids), "Too many codes or lines"},
		{"link refused", 400, "name the slack integration this handle is in", func(s *server) http.HandlerFunc { return s.handleAddIdentity },
			ctxReq(http.MethodPost, "/x", "integration=slack&address=U1", nil), "Name the slack integration this handle is in."},
		{"remove refused", 404, "identity not found or not yours", func(s *server) http.HandlerFunc { return s.handleDeleteIdentity },
			ctxReq(http.MethodPost, "/x", "", ids), "Identity not found or not yours."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := refused(c.status, c.reason)
			s := newTestServer(t, fake, fake, nil)
			body := renderRedirect(t, run(t, c.call(s), c.req), "")
			if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, c.want) {
				t.Errorf("page lacks the refusal %q", c.want)
			}
		})
	}
	t.Run("service unreachable", func(t *testing.T) {
		gw := newFake().onErr(http.MethodPost, "/v1/identity-links/f/proof", errors.New("dial tcp: refused"))
		s := newTestServer(t, nil, gw, nil)
		body := renderRedirect(t, run(t, s.handleProveIdentity, ctxReq(http.MethodPost, "/x", "", ids)), "")
		if !strings.Contains(body, "start proving that handle") || strings.Contains(body, "dial tcp") {
			t.Error("page should show a plain message, not the transport error")
		}
	})
}

func TestNotificationsLinkToHandles(t *testing.T) {
	for _, kind := range []string{"external_identity_unproven", "external_identity_ended"} {
		gw := newFake().onList(http.MethodGet, "/v1/notifications", http.StatusOK,
			`[{"id":"n1","notification_type":"`+kind+`","subject_id":"s1","title":"Prove your linked handles","preview":"p","created_at":"2026-01-01T00:00:00Z"}]`, "")
		s := newTestServer(t, nil, gw, nil)
		body := run(t, s.handleNotifications, ctxReq(http.MethodGet, "/notifications", "", nil)).Body.String()
		if !strings.Contains(body, `href="/profile?tab=integration-identities"`) {
			t.Errorf("%s should link to the handles tab", kind)
		}
	}
}
