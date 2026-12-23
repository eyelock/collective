package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Collective-direct Partner invites (ADR-0120) — the admin-gated on-ramp. The
// AcceptInvitation tier branch (workspace provisioning, no edge) is SQL-layer and
// owned by E2E (ADR-0036); these cover the handler contract + the collective:admin
// gate (NOT network:invite).
func TestHandleCollectiveInvitations(t *testing.T) {
	q := "/v1/admin/invitations?collective_id=c0"

	okBody := `{"email":"newpartner@example.com"}`

	t.Run("create as admin → 200 with one-time token", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleCreateCollectiveInvitation(rec, req(http.MethodPost, q, okBody, nil))
		assertCode(t, rec, 200)
		body := rec.Body.String()
		if !strings.Contains(body, `"token"`) || !strings.Contains(body, `"invitation_id":"inv1"`) {
			t.Errorf("expected token + invitation_id in body, got %s", body)
		}
	})

	t.Run("create as non-admin → 403 (collective:admin gate, not network:invite)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(false).handleCreateCollectiveInvitation(rec, req(http.MethodPost, q, okBody, nil))
		assertCode(t, rec, 403)
	})

	t.Run("create with ttl + email → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleCreateCollectiveInvitation(rec, req(http.MethodPost, q, `{"email":"x@y.io","ttl_hours":48}`, nil))
		assertCode(t, rec, 200)
	})

	t.Run("create missing/invalid email → 400 (ADR-0120: email required)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleCreateCollectiveInvitation(rec, req(http.MethodPost, q, `{"ttl_hours":48}`, nil))
		assertCode(t, rec, 400)
	})

	t.Run("create malformed body → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleCreateCollectiveInvitation(rec, req(http.MethodPost, q, `{bad`, nil))
		assertCode(t, rec, 400)
	})

	t.Run("create store error → 500", func(t *testing.T) {
		f := happyFakes()
		f.inv.createErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handleCreateCollectiveInvitation(rec, req(http.MethodPost, q, okBody, nil))
		assertCode(t, rec, 500)
	})

	t.Run("list as admin → 200", func(t *testing.T) {
		f := happyFakes()
		f.inv.list = []invitationView{{ID: "inv1", Tier: tierPartner, Status: "pending"}}
		rec := httptest.NewRecorder()
		f.server(true).handleListCollectiveInvitations(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 200)
		if !strings.Contains(rec.Body.String(), `"inv1"`) {
			t.Errorf("expected the invite in the list, got %s", rec.Body.String())
		}
	})

	t.Run("list as non-admin → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(false).handleListCollectiveInvitations(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 403)
	})

	t.Run("pagination: more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		f := happyFakes()
		f.inv.list = []invitationView{
			{ID: "inv1", Tier: tierPartner}, {ID: "inv2", Tier: tierPartner}, {ID: "inv3", Tier: tierPartner},
		}
		rec := httptest.NewRecorder()
		f.server(true).handleListCollectiveInvitations(rec, req(http.MethodGet, q+"&limit=2", "", nil))
		assertCode(t, rec, 200)
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
	})

	t.Run("pagination: last page → no Link header", func(t *testing.T) {
		f := happyFakes()
		f.inv.list = []invitationView{{ID: "inv1", Tier: tierPartner}, {ID: "inv2", Tier: tierPartner}}
		rec := httptest.NewRecorder()
		f.server(true).handleListCollectiveInvitations(rec, req(http.MethodGet, q+"&limit=5", "", nil))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})

	t.Run("revoke as admin → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleRevokeCollectiveInvitation(rec, req(http.MethodPost, q, "", map[string]string{"id": "inv1"}))
		assertCode(t, rec, 200)
	})

	t.Run("revoke as non-admin → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(false).handleRevokeCollectiveInvitation(rec, req(http.MethodPost, q, "", map[string]string{"id": "inv1"}))
		assertCode(t, rec, 403)
	})

	t.Run("revoke nothing pending → 409", func(t *testing.T) {
		f := happyFakes()
		f.inv.revoked = 0
		rec := httptest.NewRecorder()
		f.server(true).handleRevokeCollectiveInvitation(rec, req(http.MethodPost, q, "", map[string]string{"id": "inv1"}))
		assertCode(t, rec, 409)
	})
}

// DescribeInvitation is the anonymous read-only peek the gateway uses (ADR-0120).
func TestHandleDescribeInvitation(t *testing.T) {
	dq := "/v1/invitations/describe?collective_id=c0"
	t.Run("happy → 200 with tier + email + slug", func(t *testing.T) {
		f := happyFakes()
		f.inv.describe = inviteDescriptor{Tier: tierPartner, Email: "x@y.io", CollectiveSlug: "c0"}
		rec := httptest.NewRecorder()
		f.server(true).handleDescribeInvitation(rec, req(http.MethodPost, dq, `{"token":"raw"}`, nil))
		assertCode(t, rec, 200)
		if b := rec.Body.String(); !strings.Contains(b, `"partner"`) || !strings.Contains(b, "x@y.io") || !strings.Contains(b, `"c0"`) {
			t.Errorf("describe body = %s", b)
		}
	})
	t.Run("missing token → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleDescribeInvitation(rec, req(http.MethodPost, dq, `{}`, nil))
		assertCode(t, rec, 400)
	})
	t.Run("not acceptable → 409", func(t *testing.T) {
		f := happyFakes()
		f.inv.describeErr = errInviteNotAcceptable
		rec := httptest.NewRecorder()
		f.server(true).handleDescribeInvitation(rec, req(http.MethodPost, dq, `{"token":"raw"}`, nil))
		assertCode(t, rec, 409)
	})
	t.Run("unknown token → 404", func(t *testing.T) {
		f := happyFakes()
		f.inv.describeErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		f.server(true).handleDescribeInvitation(rec, req(http.MethodPost, dq, `{"token":"raw"}`, nil))
		assertCode(t, rec, 404)
	})
}

// ADR-0120: bringing a card on board requires a contact email on the card (the
// Associate's login is created from it). A card without one is refused.
func TestBringOnBoardRequiresCardEmail(t *testing.T) {
	f := happyFakes()
	f.card.byID.Contact = "" // no contact email
	rec := httptest.NewRecorder()
	f.server(true).handleCreateInvitation(rec, req(http.MethodPost, "/v1/workspaces/sam/invitations?collective_id=c0", `{"card_id":"card1"}`, map[string]string{"slug": "sam"}))
	assertCode(t, rec, 400)
	if !strings.Contains(rec.Body.String(), "contact email") {
		t.Errorf("expected a card-email error, got %s", rec.Body.String())
	}
}
