package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres tests of a member's claims to external handles: making, listing,
// removing and purging them. Opt-in: needs a migrated database in DEMO_SEED_DSN.

type linkFixture struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	store pgxChannelStore
	// cid is the seeded collective; tag makes this run's handles its own.
	cid, tag string
}

func newLinkFixture(t *testing.T) *linkFixture {
	t.Helper()
	dsn := os.Getenv("DEMO_SEED_DSN")
	if dsn == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	f := &linkFixture{t: t, ctx: ctx, pool: pool, store: pgxChannelStore{pool: pool},
		tag: strings.ReplaceAll(uuid.NewString(), "-", "")[:12]}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM collectives WHERE slug='c0'`).Scan(&f.cid); err != nil {
		t.Fatalf("find collective: %v", err)
	}
	// Proofs a purge keeps name no member, so they are cleared by handle.
	f.cleanup(`DELETE FROM external_identities WHERE address LIKE '%' || $1 || '%'`, f.tag)
	return f
}

func (f *linkFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

// cleanup runs after the test, in reverse order of registration.
func (f *linkFixture) cleanup(q string, args ...any) {
	f.t.Cleanup(func() {
		if _, err := f.pool.Exec(context.Background(), q, args...); err != nil {
			f.t.Errorf("cleanup %s: %v", q, err)
		}
	})
}

func (f *linkFixture) member(name string) string {
	f.t.Helper()
	id := uuid.NewString()
	f.exec(`INSERT INTO partners (id, collective_id, username, display_name) VALUES ($1, $2, $3, $3)`,
		id, f.cid, name+"-"+f.tag)
	f.cleanup(`DELETE FROM partners WHERE id = $1`, id)
	f.cleanup(`DELETE FROM external_identities WHERE partner_id = $1`, id)
	f.cleanup(`DELETE FROM external_identity_challenges WHERE partner_id = $1`, id)
	return id
}

func (f *linkFixture) integration(kind string) string {
	f.t.Helper()
	id := uuid.NewString()
	f.exec(`INSERT INTO integrations (id, collective_id, owner_scope, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv)
		VALUES ($1, $2, 'collective', $3, '{}', $4, '\x00', '\x00')`, id, f.cid, kind, "links-"+id)
	f.cleanup(`DELETE FROM integrations WHERE id = $1`, id)
	return id
}

func (f *linkFixture) link(member, adapter, address, integration string) string {
	f.t.Helper()
	id, err := f.store.CreateIdentity(f.ctx, f.cid, member, adapter, address, integration)
	if err != nil {
		f.t.Fatalf("create %s %s: %v", adapter, address, err)
	}
	return id
}

// prove marks a link proven through the integration.
func (f *linkFixture) prove(id, integration string) {
	f.t.Helper()
	f.exec(`UPDATE external_identities SET proven_at = now(), integration_id = $2 WHERE id = $1`, id, integration)
}

// challenge records a code given out for a link.
func (f *linkFixture) challenge(member, id string, outcome any, attempts, minutesLeft int) {
	f.t.Helper()
	f.exec(`INSERT INTO external_identity_challenges (collective_id, partner_id, identity_id, adapter, address, method, code_hash, outcome, attempts, expires_at)
		SELECT collective_id, $1, id, adapter, address, 'code', 'h', $3, $4, now() + make_interval(mins => $5)
		FROM external_identities WHERE id = $2`, member, id, outcome, attempts, minutesLeft)
}

func (f *linkFixture) list(member string) map[string]IdentityLink {
	f.t.Helper()
	links, err := f.store.ListIdentities(f.ctx, f.cid, member)
	if err != nil {
		f.t.Fatalf("list: %v", err)
	}
	out := map[string]IdentityLink{}
	for _, l := range links {
		out[l.ID] = l
	}
	return out
}

func (f *linkFixture) remove(member, id string) int64 {
	f.t.Helper()
	n, err := f.store.DeleteIdentity(f.ctx, id, f.cid, member)
	if err != nil {
		f.t.Fatalf("delete: %v", err)
	}
	return n
}

// row describes a stored claim: its member, or "none", and how it ended.
func (f *linkFixture) row(id string) string {
	f.t.Helper()
	var got string
	if err := f.pool.QueryRow(f.ctx, `
		SELECT COALESCE((SELECT COALESCE(partner_id::text, 'none') || ' ' || COALESCE(end_reason, 'live')
		                 FROM external_identities WHERE id = $1), 'gone')`, id).Scan(&got); err != nil {
		f.t.Fatalf("row: %v", err)
	}
	return got
}

func TestIdentityLinks_MakeAndList(t *testing.T) {
	f := newLinkFixture(t)
	ann, ben := f.member("ann"), f.member("ben")
	slack := f.integration("slack")
	handle := "U" + f.tag

	mine := f.link(ann, "slack", handle, slack)
	if again := f.link(ann, "slack", strings.ToLower(handle), slack); again != mine {
		t.Errorf("making the same link twice gave %s then %s", mine, again)
	}
	theirs := f.link(ben, "slack", handle, slack)
	if theirs == mine {
		t.Fatal("two members share one row")
	}
	got := f.list(ann)[mine]
	if got.State != identityNotProven || got.ProvenAt != nil || got.IntegrationID != slack || got.IntegrationName != "links-"+slack {
		t.Errorf("new link = %+v, want not proven, on the slack integration", got)
	}

	f.prove(mine, slack)
	if got := f.list(ann)[mine]; got.State != identityProven || got.ProvenAt == nil {
		t.Errorf("proven link = %+v", got)
	}
	if got := f.list(ben)[theirs]; got.State != identityNotProven || got.ProvenAt != nil {
		t.Errorf("the other member's link = %+v, want not proven", got)
	}
	// A second member may still claim a handle that is already proven.
	cat := f.member("cat")
	claim := f.link(cat, "slack", handle, slack)
	if late := f.list(cat)[claim]; late.State != identityNotProven {
		t.Errorf("a claim made after the proof = %+v, want not proven", late)
	}

	for _, c := range []struct {
		outcome        any
		attempts, mins int
		want           string
	}{
		{nil, 0, 15, identityWaiting},
		{nil, identityProofTries, 15, identityNotProven},
		{nil, 0, -1, identityNotProven},
		{"held", 0, -1, identityHeld},
	} {
		f.exec(`DELETE FROM external_identity_challenges WHERE identity_id = $1`, theirs)
		f.challenge(ben, theirs, c.outcome, c.attempts, c.mins)
		if got := f.list(ben)[theirs].State; got != c.want {
			t.Errorf("outcome %v, %d tries, %d minutes left: state %q, want %q", c.outcome, c.attempts, c.mins, got, c.want)
		}
	}
}

func TestIdentityLinks_Email(t *testing.T) {
	f := newLinkFixture(t)
	ann := f.member("ann")
	address := f.tag + "@example.com"

	mine := f.link(ann, "email", address, "")
	// A proof records the sender that carried the code.
	f.prove(mine, f.integration("email"))
	if again := f.link(ann, "email", strings.ToUpper(address), ""); again != mine {
		t.Errorf("linking a proven address again gave %s, want %s", again, mine)
	}
	links := f.list(ann)
	if len(links) != 1 || links[mine].State != identityProven || links[mine].IntegrationID != "" || links[mine].IntegrationName != "" {
		t.Errorf("list = %+v, want one proven link naming no integration", links)
	}
}

func TestIdentityLinks_Remove(t *testing.T) {
	f := newLinkFixture(t)
	ann, ben := f.member("ann"), f.member("ben")
	gh := f.integration("github")
	proven := f.link(ann, "github", "proven-"+f.tag, gh)
	f.prove(proven, gh)
	unproven := f.link(ann, "github", "unproven-"+f.tag, gh)

	for _, id := range []string{proven, unproven} {
		if n := f.remove(ben, id); n != 0 {
			t.Errorf("another member removed %d rows", n)
		}
		if n := f.remove(ann, id); n != 1 {
			t.Errorf("removing my own link affected %d rows, want 1", n)
		}
		if n := f.remove(ann, id); n != 0 {
			t.Errorf("removing it again affected %d rows, want 0", n)
		}
	}
	if got := f.row(unproven); got != "gone" {
		t.Errorf("unproven link = %q, want deleted", got)
	}
	if got := f.row(proven); got != ann+" unlinked" {
		t.Errorf("proven link = %q, want kept and ended", got)
	}
	var endedBy string
	if err := f.pool.QueryRow(f.ctx, `SELECT ended_by::text FROM external_identities WHERE id = $1`, proven).Scan(&endedBy); err != nil || endedBy != ann {
		t.Errorf("ended_by = %q (%v), want the member", endedBy, err)
	}
	if n := len(f.list(ann)); n != 0 {
		t.Errorf("list holds %d links, want none", n)
	}
	// The handle is free: someone else can hold it now.
	f.prove(f.link(ben, "github", "proven-"+f.tag, gh), gh)
}

// claims makes one of each kind of row a member can leave behind.
func (f *linkFixture) claims(member string) (unproven, proven, email, unlinked string) {
	f.t.Helper()
	gh := f.integration("github")
	unproven = f.link(member, "github", "unproven-"+f.tag, gh)
	f.challenge(member, unproven, nil, 0, 15)
	proven = f.link(member, "github", "proven-"+f.tag, gh)
	f.prove(proven, gh)
	email = f.link(member, "email", f.tag+"@example.com", "")
	f.prove(email, f.integration("email"))
	unlinked = f.link(member, "github", "unlinked-"+f.tag, gh)
	f.prove(unlinked, gh)
	f.remove(member, unlinked)
	return unproven, proven, email, unlinked
}

func (f *linkFixture) challenges(member string) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM external_identity_challenges WHERE partner_id = $1`, member).Scan(&n); err != nil {
		f.t.Fatalf("count: %v", err)
	}
	return n
}

func TestPurgeMember_ExternalIdentities(t *testing.T) {
	f := newLinkFixture(t)
	db := pgxPartnerDB{pool: f.pool}
	ann, ben := f.member("ann"), f.member("ben")
	unproven, proven, email, unlinked := f.claims(ann)

	if err := db.PurgeMember(f.ctx, f.cid, ann); err != nil {
		t.Fatalf("purge: %v", err)
	}
	for id, want := range map[string]string{unproven: "gone", email: "gone", proven: "none purged", unlinked: "none unlinked"} {
		if got := f.row(id); got != want {
			t.Errorf("row = %q, want %q", got, want)
		}
	}
	if n := f.challenges(ann); n != 0 {
		t.Errorf("%d codes left", n)
	}
	var ended bool
	if err := f.pool.QueryRow(f.ctx, `SELECT ended_at IS NOT NULL FROM external_identities WHERE id = $1`, proven).Scan(&ended); err != nil || !ended {
		t.Errorf("the purged proof has not ended (%v)", err)
	}
	// The handle is free: someone else can hold it now.
	var gh string
	if err := f.pool.QueryRow(f.ctx, `SELECT integration_id::text FROM external_identities WHERE id = $1`, proven).Scan(&gh); err != nil {
		t.Fatalf("integration: %v", err)
	}
	f.prove(f.link(ben, "github", "proven-"+f.tag, gh), gh)
}

// A purge that is refused at the delete leaves the member's handles as they were.
func TestPurgeMember_RefusedKeepsExternalIdentities(t *testing.T) {
	f := newLinkFixture(t)
	db := pgxPartnerDB{pool: f.pool}
	ann := f.member("ann")
	unproven, proven, email, _ := f.claims(ann)
	// An agent they own is a reference the purge checks only at the delete.
	f.cleanup(`DELETE FROM agents WHERE owner_partner = $1`, ann)
	f.exec(`INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification, system_prompt, response_field)
		SELECT $1, id, $2, $3, 'assistant', 'test', 'text' FROM workspaces WHERE collective_id = $1 LIMIT 1`,
		f.cid, ann, "own-"+f.tag)

	if err := db.PurgeMember(f.ctx, f.cid, ann); !errors.Is(err, errPurgeBlockedHistory) {
		t.Fatalf("purge = %v, want refused", err)
	}
	for _, id := range []string{unproven, proven, email} {
		if got := f.row(id); got != ann+" live" {
			t.Errorf("row = %q, want untouched", got)
		}
	}
	if n := f.challenges(ann); n != 1 {
		t.Errorf("%d codes left, want 1", n)
	}
}
