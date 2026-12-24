package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func run(t *testing.T, h http.HandlerFunc, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h(rec, r)
	return rec
}

// FR69: the profile_visibility PATCH is best-effort. When it fails the profile
// fields are already saved, so the handler logs and still redirects rather than
// surfacing an error to the partner.
func TestHandleProfileUpdate_VisibilityPatchBestEffort(t *testing.T) {
	reg := newFake()
	reg.on("PUT", "/v1/partners/alice/profile", http.StatusOK, "{}")
	reg.onErr("PATCH", "/v1/partners/alice", errors.New("registry down"))
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleProfileUpdate,
		ctxReq(http.MethodPost, "/profile", "availability=available&profile_visibility=public", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303 (a failed visibility patch must not block the save)", rec.Code)
	}
}

func TestHandleNetwork(t *testing.T) {
	// The Network page renders the rolodex (cards) + My Associates. The associate
	// rows enrich from the caller's projects (members + shares).
	reg := newFake().
		on("GET", "/v1/workspaces/alice/cards", 200,
			`[{"card_id":"cd1","name":"Dev the florist","skills":["floristry"],"status":"active"}]`).
		on("GET", "/v1/workspaces/alice/network", 200,
			`[{"member_username":"dana","member_display_name":"Dana","tier":"associate","edge_id":"e1","status":"active","created_at":"2026-01-01T00:00:00Z"}]`).
		on("GET", "/v1/projects", 200, `{"projects":[{"slug":"bridge","display_name":"Bridge"}]}`).
		on("GET", "/v1/projects/bridge", 200, `{"partner_members":[{"username":"dana","display_name":"Dana"}]}`).
		on("GET", "/v1/projects/bridge/shares", 200,
			`{"shares":[{"agent_id":"a1","agent_name":"bookkeeper","member_username":"dana"}]}`).
		on("GET", "/v1/workspaces/alice/invitations", 200, `[]`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleNetwork, ctxReq(http.MethodGet, "/network", "", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Dev the florist") {
		t.Error("rolodex should list the card")
	}
	// The associate row shows the person, their project, and the shared agent.
	if !strings.Contains(body, "dana") || !strings.Contains(body, "Bridge") || !strings.Contains(body, "bookkeeper") {
		t.Error("the associate row should fold in the project + shared agent")
	}
}

// #600 — Cards and Associates page independently via namespaced params
// (cards_limit/cards_offset vs assoc_limit/assoc_offset), each with a real
// pager, exact counts from X-Total-Count.
func TestHandleNetwork_Pagination(t *testing.T) {
	baseReg := func() *fakeCaller {
		return newFake().
			on("GET", "/v1/projects", 200, `{"projects":[]}`).
			on("GET", "/v1/workspaces/alice/invitations", 200, `[]`)
	}

	t.Run("Cards pager + count from X-Total-Count, Link header present", func(t *testing.T) {
		reg := baseReg().
			on("GET", "/v1/workspaces/alice/network", 200, `[]`)
		// onList/onTotal each set only one of {link, total} — this case needs
		// both at once, so build the combined fakeResp directly rather than
		// have a second registration silently drop the first's field.
		reg.routes["GET /v1/workspaces/alice/cards"] = fakeResp{
			status: 200,
			body:   `[{"card_id":"cd1","name":"A","status":"active"}]`,
			link:   `</v1/workspaces/alice/cards?limit=1&offset=1>; rel="next"`,
			total:  "5",
		}
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleNetwork, ctxReq(http.MethodGet, "/network?cards_limit=1", "", nil))
		if rec.Code != 200 {
			t.Fatalf("code = %d", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `Contacts <span class="badge-secondary col-count">5</span>`) {
			t.Errorf("Contacts count not sourced from X-Total-Count (want 5)\n---\n%s", body)
		}
		if !strings.Contains(body, "cards_limit=1&amp;cards_offset=1") {
			t.Errorf("expected a Cards pager link namespaced under cards_, got: %s", body)
		}
	})

	t.Run("Associates pager + count from X-Total-Count, Link header present", func(t *testing.T) {
		reg := baseReg().
			on("GET", "/v1/workspaces/alice/cards", 200, `[]`)
		reg.routes["GET /v1/workspaces/alice/network"] = fakeResp{
			status: 200,
			body:   `[{"member_username":"dana","member_display_name":"Dana","tier":"associate","edge_id":"e1","status":"active","created_at":"2026-01-01T00:00:00Z"}]`,
			link:   `</v1/workspaces/alice/network?limit=1&offset=1>; rel="next"`,
			total:  "3",
		}
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handleNetwork, ctxReq(http.MethodGet, "/network?assoc_limit=1", "", nil))
		if rec.Code != 200 {
			t.Fatalf("code = %d", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `My Associates <span class="badge-secondary col-count">3</span>`) {
			t.Errorf("Associates count not sourced from X-Total-Count (want 3)\n---\n%s", body)
		}
		if !strings.Contains(body, "assoc_limit=1&amp;assoc_offset=1") {
			t.Errorf("expected an Associates pager link namespaced under assoc_, got: %s", body)
		}
	})

	t.Run("a namespaced cursor is forwarded to the registry as plain limit/offset", func(t *testing.T) {
		reg := baseReg().
			on("GET", "/v1/workspaces/alice/cards", 200, `[]`).
			on("GET", "/v1/workspaces/alice/network", 200, `[]`)
		s := newTestServer(t, reg, nil, nil)
		run(t, s.handleNetwork, ctxReq(http.MethodGet, "/network?cards_limit=5&cards_offset=5&assoc_limit=2&assoc_offset=2", "", nil))
		if c := reg.lastTo("GET", "/v1/workspaces/alice/cards"); c == nil || c.path != "/v1/workspaces/alice/cards?limit=5&offset=5" {
			t.Errorf("cards call = %+v, want cards_ cursor forwarded as plain limit/offset", c)
		}
		if c := reg.lastTo("GET", "/v1/workspaces/alice/network"); c == nil || c.path != "/v1/workspaces/alice/network?limit=2&offset=2" {
			t.Errorf("network call = %+v, want assoc_ cursor forwarded as plain limit/offset", c)
		}
	})
}

// FR8 migration seam (ADR-0162 §7): a rolodex card brought on board carries a
// real partner identity, so the Network page enriches it with the structured
// weekly-availability summary instead of the retired freetext field.
func TestHandleNetwork_CardScheduleSummary(t *testing.T) {
	reg := newFake().
		on("GET", "/v1/workspaces/alice/cards", 200,
			`[{"card_id":"cd1","name":"Dev the florist","member_partner_id":"p-dev","status":"active"}]`).
		on("GET", "/v1/workspaces/alice/network", 200, `[]`).
		on("GET", "/v1/workspaces/alice/invitations", 200, `[]`)
	gw := newFake().onList(http.MethodGet, "/v1/schedule/partners/p-dev/slots", 200,
		`[{"starts_at":"2026-08-04T09:00:00Z","ends_at":"2026-08-04T09:30:00Z"}]`, "")
	s := newTestServer(t, reg, gw, nil)
	rec := run(t, s.handleNetwork, ctxReq(http.MethodGet, "/network", "", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Tue") || !strings.Contains(body, "mornings") {
		t.Errorf("card should render its schedule summary, got body without it: %s", body)
	}
}

func TestHandleCardCreate(t *testing.T) {
	s := newTestServer(t, nil, nil, nil) // default fake → 200
	rec := run(t, s.handleCardCreate, ctxReq(http.MethodPost, "/network/cards",
		"name=Dev&skills=floristry,styling&annotation=keep+their+number", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	got := newFakeLast(s, http.MethodPost, "/v1/workspaces/alice/cards")
	if got == nil {
		t.Fatal("should POST to the workspace cards endpoint")
	}
	// Skills must be sent as a JSON array, annotation as the FR6 note.
	if !strings.Contains(string(got.body), `"floristry"`) || !strings.Contains(string(got.body), "keep their number") {
		t.Errorf("card body missing skills/annotation: %s", got.body)
	}
}

func TestHandleCardArchive(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := run(t, s.handleCardArchive, ctxReq(http.MethodPost, "/network/cards/cd1/archive", "", map[string]string{"id": "cd1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	if got := newFakeLast(s, http.MethodDelete, "/v1/cards/cd1"); got == nil {
		t.Error("archive should DELETE the card")
	}
}

func TestHandleProfileGetAndUpdate(t *testing.T) {
	reg := newFake().on("GET", "/v1/partners/alice/profile", 200,
		`{"partner_id":"p","username":"alice","availability":"limited","skills":["Go","Rust"],"contact":"a@x.io"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleProfile, ctxReq(http.MethodGet, "/profile", "", nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Go, Rust") {
		t.Fatalf("profile page missing joined skills in the edit form: code=%d", rec.Code)
	}
	// The redesigned page shows a view-mode card with skills as chips and availability pill.
	if !strings.Contains(body, "col-classification") || !strings.Contains(body, "limited") {
		t.Error("profile should render the view card with skill chips and availability")
	}
	rec = run(t, s.handleProfileUpdate, ctxReq(http.MethodPost, "/profile", "availability=available&skills=Go,+styling&contact=a@x.io", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("update code = %d, want 303", rec.Code)
	}
}

func TestHandleMessages(t *testing.T) {
	reg := newFake().on("GET", "/v1/network/e1/messages", 200,
		`{"messages":[{"author_username":"dana","body":"hi","posted_at":"now"}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleNetworkMessages, ctxReq(http.MethodGet, "/network/e1/messages", "", map[string]string{"edge_id": "e1"}))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "hi") {
		t.Fatalf("messages page missing body: code=%d", rec.Code)
	}
	rec = run(t, s.handleNetworkMessagePost, ctxReq(http.MethodPost, "/network/e1/messages", "body=hello", map[string]string{"edge_id": "e1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("post code = %d, want 303", rec.Code)
	}
}

func TestHandleProjectShares(t *testing.T) {
	// Sharing one of MY agents with a project member, and revoking it, go to the
	// project shares collection (ADR-0077 §3).
	s := newTestServer(t, nil, nil, nil) // default fake → 200
	rec := run(t, s.handleProjectShareCreate,
		ctxReq(http.MethodPost, "/projects/bridge/shares", "agent_id=a1&member_username=dana&level=bounded", map[string]string{"slug": "bridge"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("share create code = %d, want 303", rec.Code)
	}
	got := newFakeLast(s, http.MethodPost, "/v1/projects/bridge/shares")
	if got == nil || !strings.Contains(string(got.body), `"bounded"`) {
		t.Errorf("share should POST agent+member+level: %+v", got)
	}
	rec = run(t, s.handleProjectShareRevoke,
		ctxReq(http.MethodPost, "/projects/bridge/shares/revoke", "agent_id=a1&member_username=dana", map[string]string{"slug": "bridge"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("share revoke code = %d, want 303", rec.Code)
	}
	if got := newFakeLast(s, http.MethodDelete, "/v1/projects/bridge/shares"); got == nil {
		t.Error("revoke should DELETE on the project shares collection")
	}
}

func TestHandleInvitationsCreateShowsTokenOnce(t *testing.T) {
	// Bring-on-board strikes an invite FROM a card (card_id), then re-renders
	// Network with the once-shown activation token.
	reg := newFake().
		on("POST", "/v1/workspaces/alice/invitations", 200, `{"status":"ok","invitation_id":"i1","token":"raw-secret"}`).
		on("GET", "/v1/workspaces/alice/cards", 200, `[]`).
		on("GET", "/v1/workspaces/alice/network", 200, `[]`).
		on("GET", "/v1/projects", 200, `{"projects":[]}`).
		on("GET", "/v1/workspaces/alice/invitations", 200, `[]`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleInvitationCreate, ctxReq(http.MethodPost, "/network/cards/cd1/onboard", "card_id=cd1", map[string]string{"id": "cd1"}))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "raw-secret") {
		t.Error("the activation link with the raw token should be shown once")
	}
	// The invite must carry card_id, not tier/engagement_id.
	if got := newFakeLast(s, http.MethodPost, "/v1/workspaces/alice/invitations"); got == nil || !strings.Contains(string(got.body), `"card_id":"cd1"`) {
		t.Errorf("bring-on-board should post card_id: %+v", got)
	}
}

// #328: the registry returns every invitation ever struck from this workspace
// (pending/accepted/revoked/expired); the "Pending invitations" section must
// only show ones actually still pending, or a settled invite sits there with
// a stale label and no actionable path.
func TestHandleNetwork_InvitationsFilteredToPending(t *testing.T) {
	reg := newFake().
		on("GET", "/v1/workspaces/alice/cards", 200, `[]`).
		on("GET", "/v1/workspaces/alice/network", 200, `[]`).
		on("GET", "/v1/projects", 200, `{"projects":[]}`).
		on("GET", "/v1/workspaces/alice/invitations", 200, `[
			{"invitation_id":"i1","status":"accepted","expires_at":"2026-01-01T00:00:00Z","card_id":"cd1"},
			{"invitation_id":"i2","status":"pending","expires_at":"2026-02-01T00:00:00Z","card_id":"cd2"}
		]`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleNetwork, ctxReq(http.MethodGet, "/network", "", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "/invitations/i1/") {
		t.Error("an already-accepted invitation must not render actions under Pending invitations")
	}
	if !strings.Contains(body, "/invitations/i2/revoke") || !strings.Contains(body, "/invitations/i2/resend") {
		t.Error("a genuinely pending invitation should offer both Resend and Revoke")
	}
}

// #328: Resend has no "re-send the same token" primitive — the raw token is
// never stored — so it revokes the stale invitation and mints a fresh one
// from the same card, composing the two pre-existing, already-authorized
// invitation endpoints.
func TestHandleInvitationResend(t *testing.T) {
	reg := newFake().
		on("POST", "/v1/workspaces/alice/invitations/i2/revoke", 200, `{"status":"ok"}`).
		on("POST", "/v1/workspaces/alice/invitations", 200, `{"status":"ok","invitation_id":"i3","token":"fresh-secret"}`).
		on("GET", "/v1/workspaces/alice/cards", 200, `[]`).
		on("GET", "/v1/workspaces/alice/network", 200, `[]`).
		on("GET", "/v1/projects", 200, `{"projects":[]}`).
		on("GET", "/v1/workspaces/alice/invitations", 200, `[]`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleInvitationResend,
		ctxReq(http.MethodPost, "/invitations/i2/resend", "card_id=cd2", map[string]string{"id": "i2"}))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "fresh-secret") {
		t.Error("the freshly-minted activation link should be shown once")
	}
	if got := newFakeLast(s, http.MethodPost, "/v1/workspaces/alice/invitations/i2/revoke"); got == nil {
		t.Error("resend should revoke the stale invitation first")
	}
	if got := newFakeLast(s, http.MethodPost, "/v1/workspaces/alice/invitations"); got == nil || !strings.Contains(string(got.body), `"card_id":"cd2"`) {
		t.Errorf("resend should re-strike from the same card: %+v", got)
	}
}

func TestHandleInvitationResend_NoCardID(t *testing.T) {
	reg := newFake().
		on("GET", "/v1/workspaces/alice/cards", 200, `[]`).
		on("GET", "/v1/workspaces/alice/network", 200, `[]`).
		on("GET", "/v1/projects", 200, `{"projects":[]}`).
		on("GET", "/v1/workspaces/alice/invitations", 200, `[]`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleInvitationResend,
		ctxReq(http.MethodPost, "/invitations/i2/resend", "", map[string]string{"id": "i2"}))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "no card on file") {
		t.Error("missing card_id should surface an inline error, not silently proceed")
	}
}

func TestHandleAssociateHome(t *testing.T) {
	// The Associate's face: projects they're on, agents shared with them, and who
	// introduced them — read-only.
	reg := newFake().
		on("GET", "/v1/projects", 200, `{"projects":[{"slug":"bridge","display_name":"Bridge","status":"active"}]}`).
		on("GET", "/v1/projects/bridge/shares", 200,
			`{"shares":[{"agent_id":"a1","agent_name":"bookkeeper","member_username":"alice"}]}`).
		on("GET", "/v1/me/introducer", 200, `{"username":"bob","display_name":"Bob","since":"2026-01-01T00:00:00Z"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleAssociateHome, ctxReq(http.MethodGet, "/associate", "", nil))
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	if !strings.Contains(body, "Bridge") || !strings.Contains(body, "bookkeeper") || !strings.Contains(body, "Bob") {
		t.Errorf("associate face should show project + shared agent + introducer: %s", body)
	}
}

// memberCtxReq is ctxReq with a member session (an invited Associate, ADR-0077)
// instead of a Partner — it drives the Associate-scoped chrome + /-redirect.
func memberCtxReq(method, target, body string) *http.Request {
	r := ctxReq(method, target, body, nil)
	sessionFrom(r.Context()).IsMember = true
	return r
}

// A member session hitting the Partner home is bounced to its own read-only face
// rather than rendering a stream that would 403/empty for an Associate.
func TestHandleHome_MemberRedirectedToAssociate(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := run(t, s.handleHome, memberCtxReq(http.MethodGet, "/", ""))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/associate" {
		t.Fatalf("member at / should redirect to /associate: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
}

// A member session gets the minimal Associate sidebar — only their own home, none
// of the Partner sections (Agents/Discover/Costs) or self-edit menu items.
func TestAssociateHome_MemberChromeIsMinimal(t *testing.T) {
	reg := newFake().
		on("GET", "/v1/projects", 200, `{"projects":[]}`).
		on("GET", "/v1/me/introducer", 404, `{}`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleAssociateHome, memberCtxReq(http.MethodGet, "/associate", ""))
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	for _, partnerOnly := range []string{`href="/workspace/agents"`, `href="/discover"`, `href="/costs"`, `href="/workspace/settings"`} {
		if strings.Contains(body, partnerOnly) {
			t.Errorf("member chrome should hide the Partner link %s", partnerOnly)
		}
	}
	if !strings.Contains(body, `href="/associate"`) {
		t.Errorf("member chrome should offer the Associate home link")
	}
}

// A Partner session is unchanged — the full sidebar still renders.
func TestHome_PartnerChromeUnchanged(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := run(t, s.handleHome, ctxReq(http.MethodGet, "/", "", nil))
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("partner home code = %d", rec.Code)
	}
	if !strings.Contains(body, `href="/workspace/agents"`) || !strings.Contains(body, `href="/discover"`) {
		t.Errorf("partner home should keep the full sidebar")
	}
}

func TestHandleNominationsForbidden(t *testing.T) {
	reg := newFake().on("GET", "/v1/nominations", 403, `{"reason":"denied"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleNominations, ctxReq(http.MethodGet, "/nominations", "", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "collective admin") {
		t.Fatalf("forbidden nominations should render the admin-only note: code=%d", rec.Code)
	}
}

func TestHandleNominationsList(t *testing.T) {
	reg := newFake().on("GET", "/v1/nominations", 200,
		`[{"nomination_id":"n1","associate_username":"dana","nominated_by_username":"alice","rationale":"great"}]`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleNominations, ctxReq(http.MethodGet, "/nominations", "", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "dana") {
		t.Fatalf("nominations page missing row: code=%d", rec.Code)
	}
}

func TestHandlePublicActivateCreatesLogin(t *testing.T) {
	// ADR-0120: activation creates a real Keycloak login (username + password) via
	// the gateway, then sends the invitee to /login — NO member session here.
	gw := newFake().on("POST", "/v1/invitations/accept", 200,
		`{"status":"ok","partner_id":"sub-123","username":"dana","collective":"c0","tier":"partner"}`)
	s := newTestServer(t, nil, gw, nil)
	r := httptest.NewRequest(http.MethodPost, "/public/activate", strings.NewReader("invite=raw-abc&username=dana&display_name=Dana+Lee&password=hunter2hunter&password_confirm=hunter2hunter"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := run(t, s.handlePublicActivate, r)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?notice=activated" {
		t.Fatalf("code=%d loc=%q, want redirect to /login", rec.Code, rec.Header().Get("Location"))
	}
	// No session cookie — the invitee signs in via real OIDC next.
	if cookies := rec.Result().Cookies(); len(cookies) > 0 && cookies[0].Name == sessionCookieName {
		t.Error("activation must NOT set a member session anymore (ADR-0120)")
	}
	// The username + password must be forwarded to the gateway.
	c := gw.lastTo("POST", "/v1/invitations/accept")
	if c == nil || !strings.Contains(string(c.body), `"dana"`) || !strings.Contains(string(c.body), `"password"`) {
		t.Errorf("username/password not forwarded: %+v", c)
	}
}

func TestHandlePublicActivateMissingUsername(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	r := httptest.NewRequest(http.MethodPost, "/public/activate", strings.NewReader("invite=raw-abc"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := run(t, s.handlePublicActivate, r)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/public?invite=raw-abc&err=username" {
		t.Fatalf("missing username should PRG back with err=username: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandlePublicActivatePasswordRules(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	t.Run("too short → err=password", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/public/activate", strings.NewReader("invite=raw-abc&username=dana&password=short&password_confirm=short"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := run(t, s.handlePublicActivate, r)
		if rec.Header().Get("Location") != "/public?invite=raw-abc&err=password" {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})
	t.Run("mismatch → err=password_mismatch", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/public/activate", strings.NewReader("invite=raw-abc&username=dana&password=hunter2hunter&password_confirm=different12"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := run(t, s.handlePublicActivate, r)
		if rec.Header().Get("Location") != "/public?invite=raw-abc&err=password_mismatch" {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})
}

func TestHandlePublicActivateTakenUsername(t *testing.T) {
	gw := newFake().on("POST", "/v1/invitations/accept", 409, `{"reason":"that username or email is already in use"}`)
	s := newTestServer(t, nil, gw, nil)
	r := httptest.NewRequest(http.MethodPost, "/public/activate", strings.NewReader("invite=raw-abc&username=dana&password=hunter2hunter&password_confirm=hunter2hunter"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := run(t, s.handlePublicActivate, r)
	if rec.Header().Get("Location") != "/public?invite=raw-abc&err=taken" {
		t.Fatalf("taken username should PRG with err=taken: loc=%q", rec.Header().Get("Location"))
	}
}

func TestHandleJoinRedirectsToPublic(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := run(t, s.handleJoin, httptest.NewRequest(http.MethodGet, "/join?token=abc", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/public?invite=abc" {
		t.Fatalf("old /join link should redirect to /public?invite=: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
}

// newFakeLast finds the most recent call the registry fake recorded.
func newFakeLast(s *server, method, path string) *fakeReq {
	f, ok := s.registry.(*fakeCaller)
	if !ok {
		return nil
	}
	return f.lastTo(method, path)
}

// partnerPage (ADR-0099): Partner-only surfaces bounce a member session to the
// Associate face; a Partner session passes straight through.
func TestPartnerPage_GatesMemberSessions(t *testing.T) {
	called := false
	h := (&server{}).partnerPage(func(w http.ResponseWriter, r *http.Request) { called = true })

	rec := httptest.NewRecorder()
	h(rec, memberCtxReq(http.MethodGet, "/forums", ""))
	if called || rec.Code != http.StatusFound || rec.Header().Get("Location") != "/associate" {
		t.Errorf("member session: called=%v code=%d loc=%q, want 302 → /associate", called, rec.Code, rec.Header().Get("Location"))
	}

	rec = httptest.NewRecorder()
	h(rec, ctxReq(http.MethodGet, "/forums", "", nil))
	if !called {
		t.Error("partner session should pass through to the handler")
	}
}

func TestProfileOffersJiraIdentityLink(t *testing.T) {
	reg := newFake().on("GET", "/v1/partners/alice/carriers", 200,
		`{"carriers":[{"id":"j1","name":"Acme Jira","scope":"collective"}]}`)
	s := newTestServer(t, reg, nil, nil)
	body := run(t, s.handleProfile, ctxReq(http.MethodGet, "/profile", "", nil)).Body.String()
	if !strings.Contains(body, `value="jira:j1"`) {
		t.Error("profile should offer a Jira integration to link an identity in")
	}
}
