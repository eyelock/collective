package main

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Live-Postgres tests of releasing the handles deactivated members hold. Opt-in:
// needs a migrated database in DEMO_SEED_DSN.

func (f *linkFixture) deactivate(member string) {
	f.t.Helper()
	f.exec(`UPDATE partners SET deactivated_at = now() WHERE id = $1`, member)
}

// held is the listed held handles of this run, by claim id.
func (f *linkFixture) held() map[string]HeldHandle {
	f.t.Helper()
	all, err := f.store.ListHeldHandles(f.ctx, f.cid)
	if err != nil {
		f.t.Fatalf("list held: %v", err)
	}
	out := map[string]HeldHandle{}
	for _, h := range all {
		out[h.ID] = h
	}
	return out
}

func (f *linkFixture) released(id string) (ReleasedHandle, bool) {
	f.t.Helper()
	all, err := f.store.ListReleasedHandles(f.ctx, f.cid)
	if err != nil {
		f.t.Fatalf("list released: %v", err)
	}
	for _, h := range all {
		if h.ID == id {
			return h, true
		}
	}
	return ReleasedHandle{}, false
}

func TestReleaseHandle(t *testing.T) {
	f := newLinkFixture(t)
	ann, ben, ada, eve := f.member("ann"), f.member("ben"), f.member("ada"), f.member("eve")
	slack := f.integration("slack")
	handle := "U" + f.tag
	mine := f.link(ann, "slack", handle, slack)
	f.prove(mine, slack)

	if _, ok := f.held()[mine]; ok {
		t.Error("an active member's handle is listed as held")
	}
	if err := f.store.ReleaseHandle(f.ctx, mine, f.cid, ada); !errors.Is(err, errHandleHolderActive) {
		t.Fatalf("releasing an active member's handle = %v", err)
	}

	f.deactivate(ann)
	if got := f.held()[mine]; got.Username != "ann-"+f.tag || got.Address != handle || got.IntegrationName != "links-"+slack || got.DeactivatedAt.IsZero() {
		t.Errorf("held = %+v", got)
	}
	if err := f.store.ReleaseHandle(f.ctx, mine, uuid.NewString(), ada); !errors.Is(err, errHandleNotFound) {
		t.Errorf("another collective = %v, want not found", err)
	}
	if got := f.row(mine); got != ann+" live" {
		t.Fatalf("row = %q before the release", got)
	}

	start := time.Now().Add(-time.Minute)
	if err := f.store.ReleaseHandle(f.ctx, mine, f.cid, ada); err != nil {
		t.Fatalf("release: %v", err)
	}
	got, ok := f.released(mine)
	if !ok || got.Username != "ann-"+f.tag || got.ReleasedBy != "ada-"+f.tag || got.Reason != "released" || got.ReleasedAt.Before(start) {
		t.Errorf("release record = %+v (listed %v)", got, ok)
	}
	if _, ok := f.held()[mine]; ok {
		t.Error("a released handle is still listed as held")
	}

	// Releasing again, even by another admin, changes nothing.
	if err := f.store.ReleaseHandle(f.ctx, mine, f.cid, eve); err != nil {
		t.Errorf("releasing again = %v", err)
	}
	if again, _ := f.released(mine); again != got {
		t.Errorf("the record changed: %+v, was %+v", again, got)
	}

	// The handle is free: a colleague proves it.
	f.prove(f.link(ben, "slack", handle, slack), slack)

	// Should the member come back, the link is theirs still, and not proven.
	f.exec(`UPDATE partners SET deactivated_at = NULL WHERE id = $1`, ann)
	links := f.list(ann)
	if len(links) != 1 {
		t.Fatalf("links = %+v, want one", links)
	}
	for id, l := range links {
		if id == mine || l.State != identityNotProven || l.Address != handle || l.IntegrationID != slack {
			t.Errorf("link = %+v, want the same handle, not proven", l)
		}
	}
}

// An email proof is within reach whatever sender carried its code; a proof on a
// member's own integration is not.
func TestReleaseHandle_Reach(t *testing.T) {
	f := newLinkFixture(t)
	ann, ada := f.member("ann"), f.member("ada")
	email := f.link(ann, "email", f.tag+"@example.com", "")
	sender := f.integration("email")
	f.prove(email, sender)
	gh := f.integration("github")
	personal := f.link(ann, "github", "own-"+f.tag, gh)
	f.prove(personal, gh)
	f.exec(`UPDATE integrations SET owner_scope = 'partner', partner_id = $2,
		workspace_id = (SELECT id FROM workspaces WHERE collective_id = $3 LIMIT 1) WHERE id = $1`, gh, ann, f.cid)
	unproven := f.link(ann, "slack", "U"+f.tag, f.integration("slack"))
	f.deactivate(ann)

	held := f.held()
	if h, ok := held[email]; !ok || h.IntegrationName != "" {
		t.Errorf("email proof = %+v (listed %v), want listed, naming no integration", h, ok)
	}
	for _, id := range []string{personal, unproven} {
		if _, ok := held[id]; ok {
			t.Errorf("%s is listed as held", id)
		}
		if err := f.store.ReleaseHandle(f.ctx, id, f.cid, ada); !errors.Is(err, errHandleNotFound) {
			t.Errorf("release = %v, want not found", err)
		}
		if got := f.row(id); got != ann+" live" {
			t.Errorf("row = %q, want untouched", got)
		}
	}

	if err := f.store.ReleaseHandle(f.ctx, email, f.cid, ada); err != nil {
		t.Fatalf("release email: %v", err)
	}
	var again int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM external_identities
		WHERE partner_id = $1 AND adapter = 'email' AND proven_at IS NULL AND integration_id IS NULL`, ann).Scan(&again); err != nil || again != 1 {
		t.Errorf("%d email links left unproven with no integration (%v), want 1", again, err)
	}
}

// A release stays on record after the member is removed, naming nobody.
func TestReleaseHandle_ThenPurge(t *testing.T) {
	f := newLinkFixture(t)
	ann, ada := f.member("ann"), f.member("ada")
	gh := f.integration("github")
	mine := f.link(ann, "github", "gone-"+f.tag, gh)
	f.prove(mine, gh)
	f.deactivate(ann)
	if err := f.store.ReleaseHandle(f.ctx, mine, f.cid, ada); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := (pgxPartnerDB{pool: f.pool}).PurgeMember(f.ctx, f.cid, ann); err != nil {
		t.Fatalf("purge: %v", err)
	}
	got, ok := f.released(mine)
	if !ok || got.Username != "" || got.ReleasedBy != "ada-"+f.tag {
		t.Errorf("release record = %+v (listed %v), want no member named", got, ok)
	}
	if err := f.store.ReleaseHandle(f.ctx, mine, f.cid, ada); err != nil {
		t.Errorf("releasing again after the purge = %v", err)
	}
}
