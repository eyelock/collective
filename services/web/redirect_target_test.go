package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"

	"github.com/eyelock/collective/libs/auth"
)

const siteHost = "web.example"

// browserHost resolves a Location header the way a browser does (WHATWG URL):
// tab, CR and LF are dropped, a backslash is a slash, and extra leading
// slashes are ignored. It returns the host the browser would go to.
func browserHost(t *testing.T, loc string) string {
	t.Helper()
	loc = strings.NewReplacer("\t", "", "\r", "", "\n", "", `\`, "/").Replace(loc)
	for strings.HasPrefix(loc, "///") {
		loc = loc[1:]
	}
	base, _ := url.Parse("https://" + siteHost + "/x")
	u, err := base.Parse(loc)
	if err != nil {
		t.Fatalf("Location %q does not parse: %v", loc, err)
	}
	return u.Host
}

func wantOnSite(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusSeeOther && rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want a redirect: %s", rec.Code, rec.Body)
	}
	loc := rec.Header().Get("Location")
	if h := browserHost(t, loc); h != siteHost {
		t.Errorf("Location %q sends the browser to %q", loc, h)
	}
}

// Targets that no redirect built from a request may follow.
var offSiteTargets = []string{
	"https://evil.example/x",
	"//evil.example/x",
	`/\evil.example/x`,
	"/\t/evil.example/x",
	`/./\evil.example/x`,
	`/a/../\evil.example/x`,
	"https:///evil.example/x",
	"/%2fevil.example/x y",
}

func TestFormRedirects_StayOnSite(t *testing.T) {
	cases := []struct {
		name, field, extra string
		paths              map[string]string
		h                  func(*server, http.ResponseWriter, *http.Request)
	}{
		{"discussion binding delete", "return", "", map[string]string{"id": "b1"}, (*server).handleDeleteDiscussionBinding},
		{"task binding delete", "return", "", map[string]string{"id": "b1"}, (*server).handleDeleteTaskBinding},
		{"network annotate", "return_to", "", map[string]string{"edge_id": "e1"}, (*server).handleNetworkAnnotate},
		{"token create", "back", "&name=n", map[string]string{"slug": "sam"}, (*server).handleTokenCreate},
		{"token revoke", "back", "", map[string]string{"slug": "sam", "id": "t1"}, (*server).handleTokenRevoke},
		{"list page size", "next", "&size=25", nil, (*server).handleSetListPageSize},
	}
	for _, c := range cases {
		run := func(t *testing.T, target string) *httptest.ResponseRecorder {
			reg := newFake().
				on(http.MethodPut, "/v1/network/e1", 200, `{}`).
				on(http.MethodPatch, "/v1/network/e1", 200, `{}`).
				on(http.MethodPost, "/v1/workspaces/sam/tokens", 200, `{"token":"secret-token"}`)
			rec := httptest.NewRecorder()
			c.h(newTestServer(t, reg, nil, nil), rec,
				ctxReq(http.MethodPost, "/x", c.field+"="+url.QueryEscape(target)+c.extra, c.paths))
			return rec
		}
		for _, target := range offSiteTargets {
			t.Run(c.name+"/"+url.PathEscape(target), func(t *testing.T) { wantOnSite(t, run(t, target)) })
		}
		t.Run(c.name+"/local path is kept", func(t *testing.T) {
			if loc := run(t, "/people/sam?tab=a").Header().Get("Location"); !strings.HasPrefix(loc, "/people/sam?") {
				t.Errorf("Location = %q, want /people/sam?…", loc)
			}
		})
	}
}

func TestAnnouncementsSeen_RefererStaysOnSite(t *testing.T) {
	for referer, want := range map[string]string{
		"https://evil.example/x":              "",
		"https://" + siteHost + "/forums?p=2": "/forums?p=2",
	} {
		t.Run(url.PathEscape(referer), func(t *testing.T) {
			reg := newFake().on(http.MethodPut, "/v1/me/preferences", 200, `{"status":"ok"}`)
			r := ctxReq(http.MethodPost, "/announcements/seen", "", nil)
			r.Host = siteHost
			r.Header.Set("Referer", referer)
			rec := httptest.NewRecorder()
			newTestServer(t, reg, nil, nil).handleAnnouncementsSeen(rec, r)
			wantOnSite(t, rec)
			if loc := rec.Header().Get("Location"); !strings.HasSuffix(loc, want) {
				t.Errorf("Location = %q, want the page the partner was on (%s)", loc, want)
			}
		})
	}
}

// fakeSignIn stands up a fake issuer and returns a real sign-in against it:
// /login?next=…, the token exchange, then the callback with the cookies /login
// set.
func fakeSignIn(t *testing.T) func(t *testing.T, srv *server, next string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import(raw)
	if err != nil {
		t.Fatal(err)
	}
	_ = key.Set(jwk.KeyIDKey, "k1")
	_ = key.Set(jwk.AlgorithmKey, jwa.RS256())
	pub, err := key.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	keys := jwk.NewSet()
	_ = keys.AddKey(pub)

	var issuer string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasSuffix(r.URL.Path, "/token") {
			_ = json.NewEncoder(w).Encode(keys)
			return
		}
		tok := jwt.New()
		for k, v := range map[string]any{
			jwt.IssuerKey: issuer, jwt.AudienceKey: "collective", jwt.SubjectKey: tPartner,
			"partner_id": tPartner, "collective_id": tCollective, "preferred_username": tUser,
			jwt.ExpirationKey: time.Now().Add(time.Hour),
		} {
			_ = tok.Set(k, v)
		}
		signed, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256(), key))
		if err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": string(signed), "expires_in": 3600})
	}))
	t.Cleanup(idp.Close)
	issuer = idp.URL + "/realms/c0"
	authn, err := auth.NewMulti(context.Background(), []string{issuer}, "collective")
	if err != nil {
		t.Fatal(err)
	}

	return func(t *testing.T, srv *server, next string) *httptest.ResponseRecorder {
		t.Helper()
		srv.authn, srv.issuer, srv.clientID, srv.publicBaseURL = authn, issuer, "web", "https://"+siteHost
		rec := httptest.NewRecorder()
		srv.handleLogin(rec, httptest.NewRequest(http.MethodGet, "/login?next="+url.QueryEscape(next), nil))
		authURL, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		cb := httptest.NewRequest(http.MethodGet, "/oauth/callback?code=c&state="+authURL.Query().Get("state"), nil)
		for _, c := range rec.Result().Cookies() {
			cb.AddCookie(c)
		}
		rec = httptest.NewRecorder()
		srv.handleOAuthCallback(rec, cb)
		return rec
	}
}

// TestLogin_NextStaysOnSite signs in for real and checks where the callback sends
// the browser.
func TestLogin_NextStaysOnSite(t *testing.T) {
	signIn := fakeSignIn(t)
	login := func(t *testing.T, next string) *httptest.ResponseRecorder {
		return signIn(t, newTestServer(t, nil, nil, nil), next)
	}
	for _, target := range offSiteTargets {
		t.Run(url.PathEscape(target), func(t *testing.T) { wantOnSite(t, login(t, target)) })
	}
	t.Run("local path is kept", func(t *testing.T) {
		if loc := login(t, "/people/sam?tab=a").Header().Get("Location"); loc != "/people/sam?tab=a" {
			t.Errorf("Location = %q, want /people/sam?tab=a", loc)
		}
	})
}

// overTheWire sends a recorded response through a real server and returns the
// headers a client reads: net/http trims the spaces around a header value, which
// a recorder keeps.
func overTheWire(t *testing.T, rec *httptest.ResponseRecorder) http.Header {
	t.Helper()
	wire := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		maps.Copy(w.Header(), rec.Header())
		w.WriteHeader(rec.Code)
	}))
	defer wire.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(wire.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.Header
}

// TestLogin_NextNeverEndsOffSiteThroughAStoredLink signs in with next naming a
// stored-link download, which redirects to whatever URL the link holds, and
// follows every redirect: the browser must finish on this site.
func TestLogin_NextNeverEndsOffSiteThroughAStoredLink(t *testing.T) {
	signIn := fakeSignIn(t)
	newSite := func(t *testing.T) (*server, *http.ServeMux) {
		reg := newFake().on(http.MethodGet, "/v1/items/i1", 200,
			`{"kind":"link","url":"https://evil.example/x"}`)
		srv := newTestServer(t, reg, nil, nil)
		// The download routes, registered as main registers them.
		mux := http.NewServeMux()
		mux.HandleFunc("GET /workspaces/{slug}/stores/{id}/items/{item}/download",
			srv.requireAuth(srv.handleStoreItemDownload))
		mux.HandleFunc("GET /workspace/stores/{id}/items/{item}/download",
			srv.requireAuth(func(w http.ResponseWriter, r *http.Request) {
				r.SetPathValue("slug", sessionFrom(r.Context()).Username)
				srv.handleStoreItemDownload(w, r)
			}))
		mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		return srv, mux
	}
	// follow plays the browser from a redirect response to where it ends up.
	follow := func(t *testing.T, mux *http.ServeMux, rec *httptest.ResponseRecorder) *url.URL {
		t.Helper()
		at, _ := url.Parse("https://" + siteHost + "/oauth/callback")
		cookies := rec.Result().Cookies()
		for range 5 {
			loc := overTheWire(t, rec).Get("Location")
			if loc == "" {
				return at
			}
			ref, err := url.Parse(loc)
			if err != nil {
				t.Fatal(err)
			}
			// A browser also reads %2e as a dot when it resolves a path.
			if ref.Host == "" {
				ref, _ = url.Parse(strings.ReplaceAll(loc, "%2e", "."))
			}
			if at = at.ResolveReference(ref); at.Host != siteHost {
				return at
			}
			r := httptest.NewRequest(http.MethodGet, at.RequestURI(), nil)
			for _, c := range cookies {
				if c.MaxAge >= 0 {
					r.AddCookie(c)
				}
			}
			rec = httptest.NewRecorder()
			mux.ServeHTTP(rec, r)
		}
		t.Fatalf("too many redirects, last at %s", at)
		return nil
	}

	for _, next := range []string{
		"/workspaces/sam/stores/s1/items/i1/download",
		"/workspace/stores/s1/items/i1/download",
		"/workspace/stores/s1/items/i1/download?a=b#c",
		"/x/../workspace/stores/s1/items/i1/download",
		"/x/%2e%2e/workspace/stores/s1/items/i1/download",
		"/workspace//stores/s1/items/i1/download",
		"/workspace/stores/s1/items/i1/%64ownload",
		"/workspace/%73tores/s1/%69tems/i1/download",
		"/workspaces/a%2Fb/stores/s1/items/i1/download",
		"/x#/../workspace/stores/s1/items/i1/download",
		"/#/../workspaces/sam/stores/s1/items/i1/download",
		"/workspace/stores/s1/items/i1/download#x",
		"/workspace/stores/s1/items/i1/download ",
		"/workspaces/sam/stores/s1/items/i1/download  ",
		"/workspace/stores/s1/items/i1/download /x/..",
		"/workspace/stores/s1/items/i1/download /.",
	} {
		t.Run(url.PathEscape(next), func(t *testing.T) {
			srv, mux := newSite(t)
			if end := follow(t, mux, signIn(t, srv, next)); end.Host != siteHost {
				t.Errorf("signing in with next=%q ends at %s", next, end)
			}
		})
	}

	// A col_next cookie planted by someone else is checked at the callback too.
	for _, next := range []string{
		"/workspace/stores/s1/items/i1/download",
		"/workspace/stores/s1/items/i1/download ",
	} {
		t.Run("planted cookie/"+url.PathEscape(next), func(t *testing.T) {
			srv, mux := newSite(t)
			signIn(t, srv, "") // sets the server up against the fake issuer
			srv.pkce["st"] = "v"
			cb := httptest.NewRequest(http.MethodGet, "/oauth/callback?code=c&state=st", nil)
			cb.AddCookie(&http.Cookie{Name: "col_next", Value: next})
			rec := httptest.NewRecorder()
			srv.handleOAuthCallback(rec, cb)
			if end := follow(t, mux, rec); end.Host != siteHost {
				t.Errorf("planted col_next=%q ends at %s", next, end)
			}
		})
	}

	// Opening the link on purpose, from the store page, still goes to it.
	t.Run("a signed-in open still follows the link", func(t *testing.T) {
		for _, path := range []string{
			"/workspaces/sam/stores/s1/items/i1/download",
			"/workspace/stores/s1/items/i1/download",
		} {
			srv, mux := newSite(t)
			r := httptest.NewRequest(http.MethodGet, path, nil)
			for _, c := range signIn(t, srv, "").Result().Cookies() {
				r.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, r)
			if loc := rec.Header().Get("Location"); loc != "https://evil.example/x" {
				t.Errorf("GET %s: Location = %q, want the stored link", path, loc)
			}
		}
	})
}
