package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeRegistry is the minimal registry surface invite mode touches: the owner's
// cards and invitations, kept as mutable state so creates are visible to the
// verify-after reads. invStatus lets a test serve the created invitation back
// with a non-pending status to trip the verify.
type fakeRegistry struct {
	srv       *httptest.Server
	cards     []cardSummary
	invs      []invitationSummary
	lastAuth  string // Authorization header of the most recent call
	invStatus string // status served back for created invitations (default pending)
}

func newFakeRegistry(t *testing.T) *fakeRegistry {
	t.Helper()
	f := &fakeRegistry{invStatus: "pending"}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.lastAuth = r.Header.Get("Authorization")
		switch {
		case r.URL.Path == "/v1/workspaces/kai/cards" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"cards": f.cards})
		case r.URL.Path == "/v1/workspaces/kai/cards" && r.Method == http.MethodPost:
			var in struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			c := cardSummary{ID: fmt.Sprintf("card-%d", len(f.cards)+1), Name: in.Name, Status: "active"}
			f.cards = append(f.cards, c)
			_ = json.NewEncoder(w).Encode(map[string]string{"card_id": c.ID})
		case r.URL.Path == "/v1/workspaces/kai/invitations" && r.Method == http.MethodPost:
			var in struct {
				CardID string `json:"card_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			inv := invitationSummary{ID: fmt.Sprintf("inv-%d", len(f.invs)+1), CardID: in.CardID, Status: f.invStatus}
			f.invs = append(f.invs, inv)
			_ = json.NewEncoder(w).Encode(map[string]string{"invitation_id": inv.ID, "token": "raw-tok-1"})
		case r.URL.Path == "/v1/workspaces/kai/invitations" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"invitations": f.invs})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// inviteArgs prepends the flags every runInvite test needs to reach the fake.
func inviteArgs(f *fakeRegistry, extra ...string) []string {
	return append([]string{"-registry-url", f.srv.URL, "-owner-token", "owner-tok", "-owner", "kai"}, extra...)
}

func TestRunInvite_CreatesCardAndStrikesInvitation(t *testing.T) {
	f := newFakeRegistry(t)
	err := runInvite(context.Background(), inviteArgs(f, "-card-name", "Dev the Florist", "-card-contact", "dev@example.com"))
	if err != nil {
		t.Fatalf("runInvite: %v", err)
	}
	if len(f.cards) != 1 || f.cards[0].Name != "Dev the Florist" {
		t.Fatalf("cards = %+v, want the created card", f.cards)
	}
	if len(f.invs) != 1 || f.invs[0].CardID != f.cards[0].ID {
		t.Fatalf("invs = %+v, want one invitation struck from the card", f.invs)
	}
	if f.lastAuth != "Bearer owner-tok" {
		t.Fatalf("auth = %q, want the owner token forwarded", f.lastAuth)
	}
}

func TestRunInvite_ReusesActiveCardByName(t *testing.T) {
	f := newFakeRegistry(t)
	// Same name, different case — the idempotency match is case-insensitive.
	f.cards = []cardSummary{{ID: "card-9", Name: "dev the florist", Status: "active"}}
	if err := runInvite(context.Background(), inviteArgs(f, "-card-name", "Dev The Florist")); err != nil {
		t.Fatalf("runInvite: %v", err)
	}
	if len(f.cards) != 1 {
		t.Fatalf("a duplicate card was created: %+v", f.cards)
	}
	if len(f.invs) != 1 || f.invs[0].CardID != "card-9" {
		t.Fatalf("invs = %+v, want the invite struck from the existing card", f.invs)
	}
}

func TestRunInvite_ExistingCardByID(t *testing.T) {
	f := newFakeRegistry(t)
	if err := runInvite(context.Background(), inviteArgs(f, "-card-id", "card-5")); err != nil {
		t.Fatalf("runInvite: %v", err)
	}
	if len(f.cards) != 0 {
		t.Fatalf("no card should be created on the --card-id path: %+v", f.cards)
	}
	if len(f.invs) != 1 || f.invs[0].CardID != "card-5" {
		t.Fatalf("invs = %+v, want the invite struck from card-5", f.invs)
	}
}

func TestRunInvite_VerifyAfterFailsOnNonPending(t *testing.T) {
	f := newFakeRegistry(t)
	f.invStatus = "expired"
	err := runInvite(context.Background(), inviteArgs(f, "-card-id", "card-5"))
	if err == nil || !strings.Contains(err.Error(), "verify-after") {
		t.Fatalf("expected verify-after failure, got %v", err)
	}
}

func TestRunInvite_MintsOwnerTokenViaDirectGrant(t *testing.T) {
	f := newFakeRegistry(t)
	kcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/realms/c0/protocol/openid-connect/token" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "minted-tok"})
	}))
	t.Cleanup(kcSrv.Close)

	// No --owner: the slug must default to --owner-user (workspace slug =
	// username, ADR-0017) — "kai" is what the fake registry serves.
	err := runInvite(context.Background(), []string{
		"-registry-url", f.srv.URL, "-keycloak-base", kcSrv.URL,
		"-owner-user", "kai", "-owner-pass", "pw", "-card-id", "card-5"})
	if err != nil {
		t.Fatalf("runInvite: %v", err)
	}
	if f.lastAuth != "Bearer minted-tok" {
		t.Fatalf("auth = %q, want the freshly-minted token forwarded", f.lastAuth)
	}
}

func TestRunInvite_ArgumentErrors(t *testing.T) {
	f := newFakeRegistry(t)
	cases := []struct {
		name    string
		args    []string
		wantSub string
	}{
		{"no token and no creds", []string{"-registry-url", f.srv.URL, "-card-id", "c"},
			"supply either --owner-token"},
		{"token without owner slug", []string{"-registry-url", f.srv.URL, "-owner-token", "t", "-card-id", "c"},
			"--owner is required"},
		{"neither card flag", inviteArgs(f), "supply --card-id"},
		{"both card flags", inviteArgs(f, "-card-id", "c", "-card-name", "n"), "only one of"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := runInvite(context.Background(), c.args)
			if err == nil || !strings.Contains(err.Error(), c.wantSub) {
				t.Fatalf("expected error containing %q, got %v", c.wantSub, err)
			}
		})
	}
}

func TestFindActiveCardByName(t *testing.T) {
	f := newFakeRegistry(t)
	f.cards = []cardSummary{
		{ID: "card-1", Name: "Dev the Florist", Status: "retired"},
		{ID: "card-2", Name: "Dev the Florist", Status: "active"},
	}
	pc := newPlatformClient(f.srv.URL, "owner-tok")

	// Only ACTIVE cards count — a retired card with the same name is skipped.
	id, err := findActiveCardByName(context.Background(), pc, "kai", " dev the florist ")
	if err != nil || id != "card-2" {
		t.Fatalf("findActiveCardByName = (%q, %v), want (card-2, nil)", id, err)
	}
	id, err = findActiveCardByName(context.Background(), pc, "kai", "nobody")
	if err != nil || id != "" {
		t.Fatalf("findActiveCardByName = (%q, %v), want no match", id, err)
	}
}

func TestVerifyInvitation(t *testing.T) {
	f := newFakeRegistry(t)
	f.invs = []invitationSummary{{ID: "inv-1", Status: "pending"}, {ID: "inv-2", Status: "expired"}}
	pc := newPlatformClient(f.srv.URL, "owner-tok")

	if err := verifyInvitation(context.Background(), pc, "kai", "inv-1"); err != nil {
		t.Fatalf("pending invitation should verify: %v", err)
	}
	if err := verifyInvitation(context.Background(), pc, "kai", "inv-2"); err == nil ||
		!strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected non-pending status surfaced, got %v", err)
	}
	if err := verifyInvitation(context.Background(), pc, "kai", "inv-9"); err == nil ||
		!strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected missing invitation surfaced, got %v", err)
	}
}
