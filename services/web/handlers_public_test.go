package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlePublicCollectivePage(t *testing.T) {
	t.Run("registry unreachable → friendly error page", func(t *testing.T) {
		reg := newFake().onErr(http.MethodGet, "/v1/public/collective", errMeterDown)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handlePublicCollectivePage(rec, httptest.NewRequest(http.MethodGet, "/public", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Please try again later") {
			t.Errorf("expected friendly error, got: %s", rec.Body.String())
		}
	})

	t.Run("registry 404 → collective does not have a public profile", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/public/collective", http.StatusNotFound, `{"reason":"not found"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handlePublicCollectivePage(rec, httptest.NewRequest(http.MethodGet, "/public", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "does not have a public profile") {
			t.Errorf("expected not-found message, got: %s", rec.Body.String())
		}
	})

	t.Run("registry non-200 non-404 → unexpected error", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/public/collective", http.StatusInternalServerError, `{}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handlePublicCollectivePage(rec, httptest.NewRequest(http.MethodGet, "/public", nil))
		if !strings.Contains(rec.Body.String(), "Unexpected error") {
			t.Errorf("expected unexpected-error message, got: %s", rec.Body.String())
		}
	})

	t.Run("registry 200 → renders collective name tagline and agents", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/public/collective", http.StatusOK,
			`{"name":"Acme Collective","tagline":"We build things","agents":[{"name":"Helper","description":"Answers questions","classification":"open"}]}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handlePublicCollectivePage(rec, httptest.NewRequest(http.MethodGet, "/public", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"Acme Collective", "We build things", "Helper"} {
			if !strings.Contains(body, want) {
				t.Errorf("page missing %q", want)
			}
		}
	})

	t.Run("registry 200 with bad JSON → unexpected response", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/public/collective", http.StatusOK, `not-json`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handlePublicCollectivePage(rec, httptest.NewRequest(http.MethodGet, "/public", nil))
		if !strings.Contains(rec.Body.String(), "Unexpected response") {
			t.Errorf("expected unexpected-response message, got: %s", rec.Body.String())
		}
	})

	t.Run("host-resolved slug forwarded; client collective_id ignored", func(t *testing.T) {
		// The tenant is the request host's collective (resolveCollective stamps it),
		// never a visitor-supplied ?collective_id — a c1 visitor must not pull c0 by
		// query. This is the c0-on-c1 host-leak guard for the public page.
		reg := newFake().on(http.MethodGet, "/v1/public/collective", http.StatusOK,
			`{"name":"C-One","tagline":"","agents":[]}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		r := stampCollective(httptest.NewRequest(http.MethodGet, "/public?collective_id=c0", nil),
			"https://c1.collectives.eyelock.net")
		s.handlePublicCollectivePage(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		c := reg.lastTo(http.MethodGet, "/v1/public/collective")
		if c == nil {
			t.Fatal("registry not called")
		}
		if !strings.Contains(c.path, "collective_id=c1") {
			t.Errorf("host slug not forwarded, got path %q", c.path)
		}
		if strings.Contains(c.path, "c0") {
			t.Errorf("client-supplied collective_id leaked to registry: %q", c.path)
		}
		// anonymous call — no bearer token sent
		if c.id.Bearer != "" {
			t.Errorf("public call should have no bearer, got %q", c.id.Bearer)
		}
	})
}

func TestHandlePublicActivate(t *testing.T) {
	// A well-formed activation submit that reaches the gateway. The form carries a
	// token + chosen username + a confirmed >=8 char password so the handler's own
	// validation passes and the gateway response is what's under test.
	activateReq := func() *http.Request {
		body := "invite=tok123&username=jsmith&display_name=Jane&password=longenough&password_confirm=longenough"
		r := httptest.NewRequest(http.MethodPost, "/public/activate", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return r
	}
	loc := func(rec *httptest.ResponseRecorder) string { return rec.Header().Get("Location") }

	// The crux of the fix: each upstream status maps to a DISTINCT, honest reason.
	// A backend failure must never be reported to the invitee as a spent invite.
	cases := []struct {
		name       string
		gwStatus   int
		gwBody     string
		wantErr    string // err= code expected in the redirect (empty = success)
		wantNotInv bool   // assert it did NOT collapse to err=invalid
	}{
		{"503 provisioning unavailable → server, not invalid", http.StatusServiceUnavailable, `{"reason":"account provisioning unavailable"}`, "server", true},
		{"502 keycloak/accept failed → server, not invalid", http.StatusBadGateway, `{"reason":"accept failed"}`, "server", true},
		{"404 unknown token → notfound, not invalid", http.StatusNotFound, `{"reason":"invitation not acceptable"}`, "notfound", true},
		// The gateway substitutes its own terse reason for a spent invite — "not
		// acceptable", deliberately free of "use"/"email" so the taken-split below
		// doesn't misfire. (Asserting the real gateway wording, not the registry's.)
		{"409 spent invite → invalid (genuinely not acceptable)", http.StatusConflict, `{"reason":"invitation not acceptable"}`, "invalid", false},
		{"409 username/email taken → taken", http.StatusConflict, `{"reason":"that username or email is already in use"}`, "taken", false},
		{"200 → activated, off to login", http.StatusOK, `{"status":"ok"}`, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := newFake().on(http.MethodPost, "/v1/invitations/accept", tc.gwStatus, tc.gwBody)
			s := newTestServer(t, nil, gw, nil)
			rec := httptest.NewRecorder()
			s.handlePublicActivate(rec, activateReq())
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("code = %d, want 303", rec.Code)
			}
			if tc.wantErr == "" {
				if !strings.HasPrefix(loc(rec), "/login") {
					t.Errorf("success should go to /login, got %q", loc(rec))
				}
				return
			}
			if !strings.Contains(loc(rec), "err="+tc.wantErr) {
				t.Errorf("Location = %q, want err=%s", loc(rec), tc.wantErr)
			}
			if tc.wantNotInv && strings.Contains(loc(rec), "err=invalid") {
				t.Errorf("backend failure wrongly reported as invalid invitation: %q", loc(rec))
			}
		})
	}

	t.Run("transport error → unreachable", func(t *testing.T) {
		gw := newFake().onErr(http.MethodPost, "/v1/invitations/accept", errMeterDown)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handlePublicActivate(rec, activateReq())
		if !strings.Contains(loc(rec), "err=unreachable") {
			t.Errorf("Location = %q, want err=unreachable", loc(rec))
		}
	})

	t.Run("the new reasons read distinctly and never say used/expired", func(t *testing.T) {
		if activateErrMsg("notfound") == activateErrMsg("invalid") {
			t.Error("notfound must not reuse the used/revoked/expired copy")
		}
		if msg := activateErrMsg("server"); strings.Contains(strings.ToLower(msg), "expired") || strings.Contains(strings.ToLower(msg), "revoked") {
			t.Errorf("server reason must not blame the invitation: %q", msg)
		}
	})
}

func TestHandleProfileUpdateVisibility(t *testing.T) {
	// FR69: profile update also PATCHes visibility when the field is present.
	t.Run("profile_visibility forwarded as separate PATCH", func(t *testing.T) {
		reg := newFake().
			on(http.MethodPut, "/v1/partners/alice/profile", http.StatusOK, `{"status":"ok"}`).
			on(http.MethodPatch, "/v1/partners/alice", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleProfileUpdate, ctxReq(http.MethodPost, "/profile",
			"availability=available&skills=Go&contact=a@x.io&profile_visibility=public", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		c := reg.lastTo(http.MethodPatch, "/v1/partners/alice")
		if c == nil {
			t.Fatal("visibility PATCH not sent")
		}
		if !strings.Contains(string(c.body), `"public"`) {
			t.Errorf("visibility not in patch body: %s", string(c.body))
		}
	})

	t.Run("no profile_visibility → visibility PATCH skipped", func(t *testing.T) {
		reg := newFake().
			on(http.MethodPut, "/v1/partners/alice/profile", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleProfileUpdate, ctxReq(http.MethodPost, "/profile",
			"availability=available&skills=Go&contact=a@x.io", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		if c := reg.lastTo(http.MethodPatch, "/v1/partners/alice"); c != nil {
			t.Error("visibility PATCH should not be sent when field absent")
		}
	})
}
