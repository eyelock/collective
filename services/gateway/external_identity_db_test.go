package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/bindings"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/spinewriters"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

// Live-Postgres tests of who an external handle belongs to, on arrival, on read
// and on the way out. Opt-in: needs a migrated database in DEMO_SEED_DSN.

type onlyCollective string

func (c onlyCollective) Resolve(context.Context, string) (string, error) { return string(c), nil }

type handleFixture struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	srv  *server
	// cid and forum are the seeded collective and one of its forums.
	cid, forum string
	// ann and ben are two members made for the test.
	ann, ben member
	// tag makes every handle and reference of this run its own.
	tag string
}

type member struct{ id, username string }

func newHandleFixture(t *testing.T) *handleFixture {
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
	f := &handleFixture{t: t, ctx: ctx, pool: pool, tag: strings.ReplaceAll(uuid.NewString(), "-", "")[:12]}
	if err := pool.QueryRow(ctx, `
		SELECT c.id::text, f.id::text FROM collectives c JOIN forums f ON f.collective_id = c.id
		WHERE c.slug = 'c0' AND f.archived_at IS NULL LIMIT 1`).Scan(&f.cid, &f.forum); err != nil {
		t.Fatalf("find collective: %v", err)
	}
	f.ann, f.ben = f.newMember("ann"), f.newMember("ben")

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	f.srv = &server{
		logger:          log,
		collectives:     onlyCollective(f.cid),
		forums:          forums.PgxStore{Pool: pool},
		tickets:         tickets.PgxStore{Pool: pool},
		bindings:        bindings.PgxStore{Pool: pool},
		inboundResolver: inbound.PgxResolver{Pool: pool},
	}
	f.srv.forumsDeps = &forums.Deps{
		Collectives:     f.srv.collectives,
		Store:           f.srv.forums,
		ExternalAuthors: forumsExternalAuthorsAdapter{srv: f.srv},
		Bindings:        forumsBindingsAdapter{srv: f.srv},
		Logger:          log,
		DB:              pool,
	}
	return f
}

func (f *handleFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

// cleanup runs after the test, in reverse order of registration.
func (f *handleFixture) cleanup(q string, args ...any) {
	f.t.Cleanup(func() {
		if _, err := f.pool.Exec(context.Background(), q, args...); err != nil {
			f.t.Errorf("cleanup %s: %v", q, err)
		}
	})
}

func (f *handleFixture) newMember(name string) member {
	f.t.Helper()
	m := member{id: uuid.NewString(), username: name + "-" + f.tag}
	f.exec(`INSERT INTO partners (id, collective_id, username, display_name) VALUES ($1, $2, $3, $3)`,
		m.id, f.cid, m.username)
	f.cleanup(`DELETE FROM partners WHERE id = $1`, m.id)
	f.cleanup(`DELETE FROM identity_links WHERE recipient_id = $1`, m.id)
	f.cleanup(`DELETE FROM external_identities WHERE partner_id = $1`, m.id)
	return m
}

func (f *handleFixture) newIntegration(kind string) string {
	f.t.Helper()
	id := uuid.NewString()
	f.exec(`INSERT INTO integrations (id, collective_id, owner_scope, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv)
		VALUES ($1, $2, 'collective', $3, '{}', $4, '\x00', '\x00')`, id, f.cid, kind, "handles-"+f.tag+"-"+id)
	f.cleanup(`DELETE FROM integrations WHERE id = $1`, id)
	return id
}

// link is what a member's own linking leaves behind: nothing proven yet. An
// empty integration names none.
func (f *handleFixture) link(m member, adapter, address, integration string) {
	f.t.Helper()
	f.exec(`INSERT INTO identity_links (collective_id, recipient_id, adapter, address, integration_id)
		VALUES ($1, $2, $3, $4, NULLIF($5, '')::uuid)`, f.cid, m.id, adapter, address, integration)
	f.exec(`INSERT INTO external_identities (collective_id, partner_id, adapter, address, integration_id)
		VALUES ($1, $2, $3, $4, NULLIF($5, '')::uuid)`, f.cid, m.id, adapter, address, integration)
}

// prove links the handle and proves it, at proven.
func (f *handleFixture) prove(m member, adapter, address, integration string, proven time.Time) {
	f.t.Helper()
	f.link(m, adapter, address, integration)
	f.exec(`UPDATE external_identities SET proven_at = $1 WHERE partner_id = $2 AND address = $3 AND integration_id = $4`,
		proven, m.id, address, integration)
}

// unlink ends a proven link, as of ended: the link goes, the proof is kept.
func (f *handleFixture) unlink(m member, address string, ended time.Time) {
	f.t.Helper()
	f.exec(`DELETE FROM identity_links WHERE recipient_id = $1 AND address = $2`, m.id, address)
	f.exec(`UPDATE external_identities SET ended_at = $1, end_reason = 'unlinked' WHERE partner_id = $2 AND address = $3`,
		ended, m.id, address)
}

// bindTask makes a ticket, written by ann, bound to the integration.
func (f *handleFixture) bindTask(integration string) (ticket, ref string) {
	f.t.Helper()
	ticket, ref = uuid.NewString(), "handles/"+uuid.NewString()+"/1"
	f.exec(`INSERT INTO tickets (id, collective_id, title, body, created_by, outbox_id)
		VALUES ($1, $2, 't', 'b', $3, gen_random_uuid())`, ticket, f.cid, f.ann.id)
	f.exec(`INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id)
		VALUES ($1, $2, 'github-issues', $3, $4)`, f.cid, ticket, ref, integration)
	f.cleanup(`DELETE FROM tickets WHERE id = $1`, ticket)
	f.cleanup(`DELETE FROM ticket_comments WHERE ticket_id = $1`, ticket)
	f.cleanup(`DELETE FROM task_bindings WHERE ticket_id = $1`, ticket)
	return ticket, ref
}

// comment stores an external author's comment as it arrived, at the given time.
// An empty integration records none.
func (f *handleFixture) comment(ticket, integration, login, body string, at time.Time) {
	f.t.Helper()
	f.exec(`INSERT INTO ticket_comments (id, ticket_id, collective_id, author_external, author_status, body, outbox_id, inbound_integration_id, created_at)
		VALUES (gen_random_uuid(), $1, $2, $3, 'unmapped', $4, gen_random_uuid(), NULLIF($5, '')::uuid, $6)`,
		ticket, f.cid, login, body, integration, at)
}

func (f *handleFixture) get(handler http.HandlerFunc, id string, into any) {
	f.t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r = r.WithContext(authctx.WithIdentity(r.Context(), f.ann.id, "c0", "", f.ann.username))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	handler(w, r)
	if w.Code != http.StatusOK {
		f.t.Fatalf("GET %s = %d: %s", id, w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
		f.t.Fatalf("decode: %v", err)
	}
}

// commentAuthors reads the ticket and returns, per comment body, the member the
// read names ("" when the author stays external).
func (f *handleFixture) commentAuthors(ticket string) map[string]string {
	f.t.Helper()
	var out struct {
		Comments []struct {
			Body     string `json:"body"`
			Username string `json:"author_username"`
		} `json:"comments"`
	}
	f.get(f.srv.handleGetTicket, ticket, &out)
	authors := map[string]string{}
	for _, c := range out.Comments {
		authors[c.Body] = c.Username
	}
	return authors
}

func (f *handleFixture) wantAuthors(ticket string, want map[string]string) {
	f.t.Helper()
	got := f.commentAuthors(ticket)
	for body, username := range want {
		if actual, ok := got[body]; !ok || actual != username {
			f.t.Errorf("comment %q: author = %q (present %v), want %q", body, actual, ok, username)
		}
	}
}

// deliver runs one inbound comment through the task writer and returns the
// member it was stored against ("" for none).
func (f *handleFixture) deliver(integration, ref, login string) string {
	f.t.Helper()
	w := &spinewriters.TaskWriter{
		Deps:         f.srv.spineWritersDeps(),
		CollectiveID: f.cid,
		Adapter:      "github-issues",
		Via:          inbound.Via{IntegrationID: integration, CollectiveOwned: true},
	}
	body := "delivered " + uuid.NewString()
	err := w.AppendTaskStub(f.ctx, task.TaskStub{
		ExternalRef:    contract.ExternalRef{Adapter: "github-issues", ThreadRef: ref, MessageRef: "comment:" + uuid.NewString()},
		AuthorExternal: login,
		Body:           body,
	})
	if err != nil {
		f.t.Fatalf("deliver: %v", err)
	}
	var partner string
	if err := f.pool.QueryRow(f.ctx, `SELECT COALESCE(author_partner::text, '') FROM ticket_comments WHERE body = $1`, body).Scan(&partner); err != nil {
		f.t.Fatalf("delivered comment: %v", err)
	}
	return partner
}

func TestExternalHandles_OnArrival(t *testing.T) {
	f := newHandleFixture(t)
	gh, other := f.newIntegration("github"), f.newIntegration("github")
	_, ref := f.bindTask(gh)
	_, otherRef := f.bindTask(other)
	now := time.Now()

	unproven := "unproven-" + f.tag
	f.link(f.ben, "github", unproven, gh)
	if got := f.deliver(gh, ref, unproven); got != "" {
		t.Errorf("an unproven link: stored against %q, want nobody", got)
	}

	held := "Held-" + f.tag
	f.prove(f.ben, "github", held, gh, now.Add(-time.Hour))
	if got := f.deliver(gh, ref, strings.ToUpper(held)); got != f.ben.id {
		t.Errorf("a proven handle in another letter case: stored against %q, want ben", got)
	}
	if got := f.deliver(other, otherRef, held); got != "" {
		t.Errorf("a proof on one integration, delivered through another: stored against %q, want nobody", got)
	}

	f.unlink(f.ben, held, now.Add(-time.Minute))
	if got := f.deliver(gh, ref, held); got != "" {
		t.Errorf("a proof that has ended: stored against %q, want nobody", got)
	}
}

func TestExternalHandles_OnRead(t *testing.T) {
	f := newHandleFixture(t)
	gh, other := f.newIntegration("github"), f.newIntegration("github")
	ticket, _ := f.bindTask(gh)
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }

	unproven, held := "unproven-"+f.tag, "Held-"+f.tag
	f.link(f.ben, "github", unproven, gh)
	f.comment(ticket, gh, unproven, "unproven", ago(time.Minute))

	// Written before the proof, in another letter case.
	f.comment(ticket, gh, strings.ToLower(held), "before the proof", ago(5*time.Hour))
	f.comment(ticket, other, held, "another integration", ago(5*time.Hour))
	f.comment(ticket, "", held, "no integration", ago(5*time.Hour))
	f.prove(f.ben, "github", held, gh, ago(time.Hour))

	f.wantAuthors(ticket, map[string]string{
		"unproven":            "",
		"before the proof":    f.ben.username,
		"another integration": "",
		"no integration":      "",
	})

	// The thread is bound to another integration, then to none: each row keeps
	// the answer of the integration it arrived through.
	for _, integration := range []any{other, nil} {
		f.exec(`UPDATE task_bindings SET partner_integration_id = $1 WHERE ticket_id = $2`, integration, ticket)
		f.wantAuthors(ticket, map[string]string{"before the proof": f.ben.username, "another integration": ""})
	}
}

func TestExternalHandles_LaterHolderKeepsOffEarlierRows(t *testing.T) {
	f := newHandleFixture(t)
	gh := f.newIntegration("github")
	ticket, _ := f.bindTask(gh)
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }

	login := "handed-on-" + f.tag
	f.comment(ticket, gh, login, "while ann held it", ago(3*time.Hour))
	f.prove(f.ann, "github", login, gh, ago(4*time.Hour))
	f.unlink(f.ann, login, ago(2*time.Hour))
	f.prove(f.ben, "github", login, gh, ago(time.Hour))
	f.comment(ticket, gh, login, "after ann let go", ago(time.Minute))

	f.wantAuthors(ticket, map[string]string{
		"while ann held it": f.ann.username,
		"after ann let go":  f.ben.username,
	})

	// The same rule for who started a discussion and who wrote in it.
	opened := func(at time.Time) string {
		id := uuid.NewString()
		f.exec(`INSERT INTO discussions (id, collective_id, forum_id, topic, started_by_external, started_by_external_adapter, inbound_integration_id, opened_at)
			VALUES ($1, $2, $3, 'handles', $4, 'github', $5, $6)`, id, f.cid, f.forum, login, gh, at)
		f.cleanup(`DELETE FROM discussions WHERE id = $1`, id)
		f.cleanup(`DELETE FROM discussion_messages WHERE discussion_id = $1`, id)
		return id
	}
	posted := func(discussion, body string, at time.Time) {
		f.exec(`INSERT INTO discussion_messages (id, collective_id, discussion_id, author_external, author_status, body, outbox_id, inbound_integration_id, posted_at)
			VALUES (gen_random_uuid(), $1, $2, $3, 'unmapped', $4, gen_random_uuid(), $5, $6)`,
			f.cid, discussion, login, body, gh, at)
	}
	early, late := opened(ago(3*time.Hour)), opened(ago(time.Minute))
	posted(early, "while ann held it", ago(3*time.Hour))
	posted(early, "after ann let go", ago(time.Minute))

	type discussion struct {
		StartedBy string `json:"started_by_username"`
		Messages  []struct {
			Body     string `json:"body"`
			Username string `json:"author_username"`
		} `json:"messages"`
	}
	read := func(id string) (out discussion) {
		f.get(f.srv.forumsDeps.HandleGetDiscussion, id, &out)
		return out
	}
	first := read(early)
	if first.StartedBy != f.ann.username {
		t.Errorf("opened while ann held it: starter = %q, want %q", first.StartedBy, f.ann.username)
	}
	if got := read(late).StartedBy; got != f.ben.username {
		t.Errorf("opened after ann let go: starter = %q, want %q", got, f.ben.username)
	}
	authors := map[string]string{}
	for _, m := range first.Messages {
		authors[m.Body] = m.Username
	}
	for body, want := range map[string]string{"while ann held it": f.ann.username, "after ann let go": f.ben.username} {
		if got, ok := authors[body]; !ok || got != want {
			t.Errorf("message %q: author = %q (present %v), want %q", body, got, ok, want)
		}
	}
}

// A purged member's proof is kept with no member: their messages read as
// nobody's, and a later holder of the handle is not credited with them.
func TestExternalHandles_PurgedHolderCreditsNobody(t *testing.T) {
	f := newHandleFixture(t)
	gh := f.newIntegration("github")
	ticket, _ := f.bindTask(gh)
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }

	login := "left-behind-" + f.tag
	f.comment(ticket, gh, login, "from the purged member", ago(3*time.Hour))
	f.prove(f.ann, "github", login, gh, ago(4*time.Hour))
	f.cleanup(`DELETE FROM external_identities WHERE address = $1 AND partner_id IS NULL`, login)
	f.exec(`UPDATE external_identities SET partner_id = NULL, ended_at = $1, end_reason = 'purged' WHERE address = $2`,
		ago(2*time.Hour), login)
	f.exec(`DELETE FROM identity_links WHERE address = $1`, login)
	f.wantAuthors(ticket, map[string]string{"from the purged member": ""})

	f.prove(f.ben, "github", login, gh, ago(time.Hour))
	f.comment(ticket, gh, login, "after the purge", ago(time.Minute))
	f.wantAuthors(ticket, map[string]string{
		"from the purged member": "",
		"after the purge":        f.ben.username,
	})
}

func TestExternalHandles_OnDiscussionRead(t *testing.T) {
	f := newHandleFixture(t)
	slack, other := f.newIntegration("slack"), f.newIntegration("slack")
	proven, unproven := "U-PROVEN-"+f.tag, "U-UNPROVEN-"+f.tag
	f.link(f.ben, "slack", unproven, slack)
	f.prove(f.ben, "slack", proven, slack, time.Now())

	// thread stores a discussion an external author opened and wrote in.
	thread := func(integration, address string) string {
		id := uuid.NewString()
		f.exec(`INSERT INTO discussions (id, collective_id, forum_id, topic, started_by_external, started_by_external_adapter, inbound_integration_id)
			VALUES ($1, $2, $3, 'handles', $4, 'slack', NULLIF($5, '')::uuid)`, id, f.cid, f.forum, address, integration)
		f.exec(`INSERT INTO discussion_messages (id, collective_id, discussion_id, author_external, author_status, body, outbox_id, inbound_integration_id)
			VALUES (gen_random_uuid(), $1, $2, $3, 'unmapped', 'm', gen_random_uuid(), NULLIF($4, '')::uuid)`, f.cid, id, address, integration)
		f.cleanup(`DELETE FROM discussions WHERE id = $1`, id)
		f.cleanup(`DELETE FROM discussion_messages WHERE discussion_id = $1`, id)
		return id
	}
	for _, tc := range []struct{ name, integration, address, want string }{
		{"proven, other letter case", slack, strings.ToLower(proven), f.ben.username},
		{"unproven", slack, unproven, ""},
		{"another integration", other, proven, ""},
		{"no integration", "", proven, ""},
	} {
		var out struct {
			StartedBy string `json:"started_by_username"`
			Source    string `json:"started_by_source"`
			Messages  []struct {
				Username string `json:"author_username"`
			} `json:"messages"`
		}
		f.get(f.srv.forumsDeps.HandleGetDiscussion, thread(tc.integration, tc.address), &out)
		if out.StartedBy != tc.want || len(out.Messages) != 1 || out.Messages[0].Username != tc.want {
			t.Errorf("%s: starter %q, messages %+v, want %q", tc.name, out.StartedBy, out.Messages, tc.want)
		}
		if tc.want == "" && out.Source != "Slack" {
			t.Errorf("%s: source badge = %q, want Slack", tc.name, out.Source)
		}
	}
}

// A Slack message on arrival goes through the same rule as a task comment.
func TestExternalHandles_OnDiscussionArrival(t *testing.T) {
	f := newHandleFixture(t)
	slack := f.newIntegration("slack")
	proven, unproven := "U-PROVEN-"+f.tag, "U-UNPROVEN-"+f.tag
	f.link(f.ben, "slack", unproven, slack)
	f.prove(f.ben, "slack", proven, slack, time.Now())

	id, channel := uuid.NewString(), "C-"+f.tag
	f.exec(`INSERT INTO discussions (id, collective_id, forum_id, topic, started_by) VALUES ($1, $2, $3, 'handles', $4)`,
		id, f.cid, f.forum, f.ann.id)
	f.exec(`INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref, partner_integration_id)
		VALUES ($1, 'discussion', $2, 'slack', $3, $4)`, f.cid, id, channel, slack)
	f.cleanup(`DELETE FROM discussions WHERE id = $1`, id)
	f.cleanup(`DELETE FROM discussion_messages WHERE discussion_id = $1`, id)
	f.cleanup(`DELETE FROM discussion_bindings WHERE scope_id = $1`, id)

	for address, want := range map[string]string{proven: f.ben.id, unproven: ""} {
		w := &spinewriters.DiscussionWriter{
			Deps:         f.srv.spineWritersDeps(),
			CollectiveID: f.cid,
			ChannelType:  "slack",
			Via:          inbound.Via{IntegrationID: slack, CollectiveOwned: true},
		}
		body := "arrived " + address
		if err := w.AppendStub(f.ctx, disc.SpineStub{
			ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: channel},
			AuthorExternal: address,
			Body:           body,
		}); err != nil {
			t.Fatalf("append: %v", err)
		}
		var partner string
		if err := f.pool.QueryRow(f.ctx, `SELECT COALESCE(author_partner::text, '') FROM discussion_messages WHERE discussion_id = $1 AND body = $2`, id, body).Scan(&partner); err != nil {
			t.Fatalf("stored message: %v", err)
		}
		if partner != want {
			t.Errorf("%s: stored against %q, want %q", address, partner, want)
		}
	}
}

func TestExternalHandles_MemberSlackHandle(t *testing.T) {
	f := newHandleFixture(t)
	slack, other := f.newIntegration("slack"), f.newIntegration("slack")
	handle := func(m member, integration string) string {
		return f.srv.forumsDeps.MemberSlackHandle(f.ctx, f.cid, m.id, integration)
	}

	f.link(f.ann, "slack", "U-ANN-"+f.tag, slack)
	f.link(f.ann, "slack", "U-ANN-NONE-"+f.tag, "")
	if got := handle(f.ann, slack); got != "" {
		t.Errorf("unproven, and a link with no integration: %q, want none", got)
	}

	f.prove(f.ben, "slack", "U-BEN-"+f.tag, slack, time.Now())
	if got := handle(f.ben, slack); got != "U-BEN-"+f.tag {
		t.Errorf("proven on the integration posted to: %q", got)
	}
	if got := handle(f.ben, other); got != "" {
		t.Errorf("another integration's proof: %q, want none", got)
	}
	if got := handle(f.ben, ""); got != "" {
		t.Errorf("posting through no integration: %q, want none", got)
	}
	f.unlink(f.ben, "U-BEN-"+f.tag, time.Now())
	if got := handle(f.ben, slack); got != "" {
		t.Errorf("a proof that has ended: %q, want none", got)
	}
}
