package main

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Live-Postgres tests of which proofs count once an integration has been pointed
// at another system. Opt-in: needs a migrated database in DEMO_SEED_DSN.

// movedThread is one integration with a ticket and a discussion bound to it, and
// one external login writing on both.
type movedThread struct {
	f                                *proofFixture
	kind, integration, login, ticket string
	// wrote are the discussions made, by the body of their one message.
	wrote map[string]string
}

func (f *proofFixture) thread(kind string, creds map[string]string) *movedThread {
	f.t.Helper()
	m := &movedThread{f: f, kind: kind, integration: f.integration(kind, creds),
		login: "mover-" + uuid.NewString(), wrote: map[string]string{}}
	m.ticket, _ = f.bindTask(m.integration)
	return m
}

// now is the database's clock, which stamps the moves.
func (m *movedThread) now() (at time.Time) {
	m.f.t.Helper()
	if err := m.f.pool.QueryRow(m.f.ctx, `SELECT clock_timestamp()`).Scan(&at); err != nil {
		m.f.t.Fatalf("clock: %v", err)
	}
	return at
}

// write stores, from the login, a ticket comment, and a discussion it starts
// with one message.
func (m *movedThread) write(body string) {
	f := m.f
	f.t.Helper()
	at, id := m.now(), uuid.NewString()
	f.comment(m.ticket, m.integration, m.login, body, at)
	f.exec(`INSERT INTO discussions (id, collective_id, forum_id, topic, started_by_external, started_by_external_adapter, inbound_integration_id, opened_at)
		VALUES ($1, $2, $3, 'moves', $4, $5, $6, $7)`, id, f.cid, f.forum, m.login, m.kind, m.integration, at)
	f.exec(`INSERT INTO discussion_messages (id, collective_id, discussion_id, author_external, author_status, body, outbox_id, inbound_integration_id, posted_at)
		VALUES (gen_random_uuid(), $1, $2, $3, 'unmapped', $4, gen_random_uuid(), $5, $6)`,
		f.cid, id, m.login, body, m.integration, at)
	f.cleanup(`DELETE FROM discussions WHERE id = $1`, id)
	f.cleanup(`DELETE FROM discussion_messages WHERE discussion_id = $1`, id)
	m.wrote[body] = id
}

// prove proves the member's link to the login: the one a move left them, or a
// new one.
func (m *movedThread) prove(who member) {
	f := m.f
	f.t.Helper()
	var id string
	err := f.pool.QueryRow(f.ctx, `SELECT id::text FROM external_identities
		WHERE partner_id = $1 AND integration_id = $2 AND address = $3 AND ended_at IS NULL AND proven_at IS NULL`,
		who.id, m.integration, m.login).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		id = f.claim(who, m.kind, m.login, m.integration)
	} else if err != nil {
		f.t.Fatalf("link: %v", err)
	}
	f.exec(`UPDATE external_identities SET proven_at = clock_timestamp() WHERE id = $1`, id)
}

func (m *movedThread) update(name string, creds map[string]string) {
	m.f.t.Helper()
	if err := m.f.store.UpdateIntegration(m.f.ctx, m.f.cid, m.integration, name, creds, nil, nil); err != nil {
		m.f.t.Fatalf("update: %v", err)
	}
}

// move points the GitHub integration at a server of the given name.
func (m *movedThread) move(server string) {
	m.f.t.Helper()
	m.update("", map[string]string{"api_base": "https://" + server + ".example.invalid/api/v3"})
}

// want checks who each body is shown as written by ("" for the external login),
// on the ticket, on the discussion message and as the discussion's starter.
func (m *movedThread) want(want map[string]string) {
	f := m.f
	f.t.Helper()
	f.wantAuthors(m.ticket, want)
	for body, username := range want {
		var out struct {
			StartedBy string `json:"started_by_username"`
			Messages  []struct {
				Username string `json:"author_username"`
			} `json:"messages"`
		}
		f.get(f.srv.forumsDeps.HandleGetDiscussion, m.wrote[body], &out)
		if len(out.Messages) != 1 {
			f.t.Fatalf("discussion %q: %d messages", body, len(out.Messages))
		}
		if got := out.Messages[0].Username; got != username {
			f.t.Errorf("message %q: author = %q, want %q", body, got, username)
		}
		if out.StartedBy != username {
			f.t.Errorf("discussion %q: starter = %q, want %q", body, out.StartedBy, username)
		}
	}
}

func TestExternalHandles_ProofAfterAMove(t *testing.T) {
	f := newProofFixture(t)
	ann := f.member("m" + uuid.NewString()[:8])
	m := f.thread("github", map[string]string{"token": "a"})

	// No proof on the integration when it moves.
	m.write("before the move")
	m.move("two")
	m.write("after the move")
	m.prove(ann)

	m.want(map[string]string{"before the move": "", "after the move": ann.username})
}

func TestExternalHandles_ProofBeforeAMove(t *testing.T) {
	f := newProofFixture(t)
	ann, ben := f.member("m"+uuid.NewString()[:8]), f.member("n"+uuid.NewString()[:8])
	m := f.thread("github", map[string]string{"token": "a"})

	m.prove(ann)
	m.write("while ann held it")
	m.move("two")
	m.prove(ben)
	m.write("after ben's proof")
	m.want(map[string]string{"while ann held it": ann.username, "after ben's proof": ben.username})

	// Proving again takes nothing more from before the move.
	m.move("three")
	m.prove(ann)
	m.write("after ann's second proof")
	m.want(map[string]string{
		"while ann held it":        ann.username,
		"after ben's proof":        ben.username,
		"after ann's second proof": ann.username,
	})
}

func TestExternalHandles_ProofBetweenMoves(t *testing.T) {
	f := newProofFixture(t)
	ann := f.member("m" + uuid.NewString()[:8])
	m := f.thread("github", map[string]string{"token": "a"})

	m.write("before the first move")
	m.move("two")
	m.write("between")
	m.prove(ann)
	// The second move is back to where it started.
	m.update("", map[string]string{"token": "a"})

	m.want(map[string]string{"before the first move": "", "between": ann.username})
}

func TestExternalHandles_EditThatIsNotAMove(t *testing.T) {
	f := newProofFixture(t)
	for _, tc := range []struct {
		name, kind   string
		before, edit map[string]string
		rename       string
	}{
		{name: "a rename", kind: "github", before: map[string]string{"token": "a"},
			edit: map[string]string{"token": "a"}, rename: "renamed-" + uuid.NewString()},
		{name: "the same address again", kind: "github", before: map[string]string{"token": "a"},
			edit: map[string]string{"token": "b", "api_base": "https://api.github.com/"}},
		{name: "a new Slack token for the same team", kind: "slack", before: map[string]string{"bot_token": "a", "team_id": "T1"},
			edit: map[string]string{"bot_token": "b", "team_id": "T1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ann := f.member("m" + uuid.NewString()[:8])
			m := f.thread(tc.kind, tc.before)
			m.write("before the edit")
			m.update(tc.rename, tc.edit)
			m.prove(ann)
			m.want(map[string]string{"before the edit": ann.username})
		})
	}
}

func TestExternalHandles_MoveOfAnotherIntegration(t *testing.T) {
	f := newProofFixture(t)
	ann := f.member("m" + uuid.NewString()[:8])
	moving := f.thread("github", map[string]string{"token": "a"})
	staying := f.thread("github", map[string]string{"token": "a"})

	staying.write("before the other moved")
	moving.move("two")
	staying.prove(ann)

	staying.want(map[string]string{"before the other moved": ann.username})
}
