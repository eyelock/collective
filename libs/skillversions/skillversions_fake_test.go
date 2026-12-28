package skillversions_test

// The branches of Freeze, MakeLive and SnapshotLive against a scripted
// transaction, so CI runs them without a database. The SQL itself is checked by
// TestVersionsIntegration.

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/libs/skillversions"
)

var errBoom = errors.New("boom")

// step is one expected statement: sql must appear in it, row is what a QueryRow
// scans, err is what it fails with.
type step struct {
	sql string
	row []any
	err error
}

type scriptTx struct {
	pgx.Tx
	t     *testing.T
	steps []step
	args  [][]any
}

func (s *scriptTx) next(sql string, args []any) step {
	s.t.Helper()
	if len(s.steps) == 0 {
		s.t.Fatalf("unexpected statement: %s", sql)
	}
	st := s.steps[0]
	s.steps = s.steps[1:]
	if !strings.Contains(sql, st.sql) {
		s.t.Fatalf("statement %q does not contain %q", sql, st.sql)
	}
	s.args = append(s.args, args)
	return st
}

func (s *scriptTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, s.next(sql, args).err
}

func (s *scriptTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	return scriptRow(s.next(sql, args))
}

func (s *scriptTx) done() {
	s.t.Helper()
	if len(s.steps) != 0 {
		s.t.Errorf("%d expected statements never ran, next %q", len(s.steps), s.steps[0].sql)
	}
}

type scriptRow step

func (r scriptRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i, v := range r.row {
		if v != nil {
			reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(v))
		}
	}
	return nil
}

// txKeys records the transaction Freeze bound it to.
type txKeys struct {
	fixedKey
	bound *pgx.Tx
}

func (k txKeys) OnTx(tx pgx.Tx) skills.KeyStore {
	*k.bound = tx
	return k.fixedKey
}

type brokenKeys struct{}

func (brokenKeys) GetOrCreateWorkspaceKey(context.Context, uuid.UUID) ([]byte, error) {
	return nil, errBoom
}

const wsID = "00000000-0000-0000-0000-0000000000aa"

var testKey = fixedKey(make([]byte, 32))

type working struct {
	ws, fm     string
	draft      *string
	liveExists bool
	liveHash   string
	liveName   string
}

// workingCopy is the row Freeze reads for a skill named "n" with body "body".
func workingCopy(t *testing.T, w working) []any {
	t.Helper()
	ct, iv, err := skills.Encrypt(context.Background(), uuid.MustParse(wsID), []byte("body"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	if w.ws == "" {
		w.ws = wsID
	}
	if w.fm == "" {
		w.fm = "{}"
	}
	return []any{w.ws, "cid", "n", []byte(w.fm), ct, iv, []byte(nil), "live-1", w.draft, w.liveExists, w.liveHash, w.liveName}
}

func TestFreeze(t *testing.T) {
	hash, err := skills.ContentHash([]byte("body"), []byte("{}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	draft := "draft-1"
	read := "FOR UPDATE OF s"
	find := "content_hash = $2 AND name = $3"
	setDraft := "SET draft_version_id = $2"
	changed := working{liveExists: true, liveHash: "other", liveName: "n"}
	changedWithDraft := working{liveExists: true, liveHash: "other", liveName: "n", draft: &draft}

	for name, tc := range map[string]struct {
		copy    working
		keys    skills.KeyStore
		readErr error
		actor   string
		then    []step
		want    string
		wantErr error
		failMsg string
	}{
		"no such skill":       {readErr: pgx.ErrNoRows, wantErr: skillversions.ErrSkillNotFound},
		"read fails":          {readErr: errBoom, wantErr: errBoom},
		"bad workspace id":    {copy: working{ws: "nope"}, failMsg: "workspace id"},
		"no key":              {keys: brokenKeys{}, wantErr: errBoom},
		"bad frontmatter":     {copy: working{fm: "{"}, failMsg: "frontmatter"},
		"first version":       {then: []step{{sql: "VALUES ($1, $2, $3, 1,"}}, want: "live-1"},
		"first version fails": {actor: "p", then: []step{{sql: "VALUES ($1, $2, $3, 1,", err: errBoom}}, wantErr: errBoom},
		"same as live":        {copy: working{liveExists: true, liveHash: hash, liveName: "n"}, want: "live-1"},
		"same as live drops the draft": {
			copy: working{liveExists: true, liveHash: hash, liveName: "n", draft: &draft},
			then: []step{{sql: setDraft}}, want: "live-1",
		},
		"dropping the draft fails": {
			copy:    working{liveExists: true, liveHash: hash, liveName: "n", draft: &draft},
			then:    []step{{sql: setDraft, err: errBoom}},
			wantErr: errBoom,
		},
		"draft already holds it": {copy: changedWithDraft, then: []step{{sql: find, row: []any{"draft-1"}}}, want: "draft-1"},
		"earlier version becomes the draft": {
			copy: changed, then: []step{{sql: find, row: []any{"v-old"}}, {sql: setDraft}}, want: "v-old",
		},
		"adopting it fails": {
			copy: changed, then: []step{{sql: find, row: []any{"v-old"}}, {sql: setDraft, err: errBoom}}, wantErr: errBoom,
		},
		"search fails": {copy: changed, then: []step{{sql: find, err: errBoom}}, wantErr: errBoom},
		"appends a version": {
			copy:  changedWithDraft,
			actor: "p",
			then: []step{
				{sql: find, err: pgx.ErrNoRows},
				{sql: "COALESCE(MAX(seq), 0) + 1", row: []any{"v-new"}},
				{sql: setDraft},
			},
			want: "v-new",
		},
		"append fails": {
			copy: changed, then: []step{{sql: find, err: pgx.ErrNoRows}, {sql: "COALESCE(MAX(seq), 0) + 1", err: errBoom}}, wantErr: errBoom,
		},
		"naming the new draft fails": {
			copy: changed,
			then: []step{
				{sql: find, err: pgx.ErrNoRows},
				{sql: "COALESCE(MAX(seq), 0) + 1", row: []any{"v-new"}},
				{sql: setDraft, err: errBoom},
			},
			wantErr: errBoom,
		},
	} {
		t.Run(name, func(t *testing.T) {
			first := step{sql: read, err: tc.readErr}
			if tc.readErr == nil {
				first.row = workingCopy(t, tc.copy)
			}
			tx := &scriptTx{t: t, steps: append([]step{first}, tc.then...)}
			var keys skills.KeyStore = testKey
			if tc.keys != nil {
				keys = tc.keys
			}
			got, err := skillversions.Freeze(context.Background(), tx, keys, "sk", tc.actor)
			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			case tc.failMsg != "":
				if err == nil || !strings.Contains(err.Error(), tc.failMsg) {
					t.Fatalf("err = %v, want one about %q", err, tc.failMsg)
				}
			default:
				if err != nil || got != tc.want {
					t.Fatalf("Freeze = %q, %v; want %q", got, err, tc.want)
				}
			}
			tx.done()
		})
	}
}

// A pool-backed store must read the key on the caller's transaction: a second
// pooled connection deadlocks under load.
func TestFreezeReadsTheKeyOnItsTransaction(t *testing.T) {
	tx := &scriptTx{t: t, steps: []step{
		{sql: "FOR UPDATE OF s", row: workingCopy(t, working{})},
		{sql: "INSERT INTO skill_versions"},
	}}
	var bound pgx.Tx
	if _, err := skillversions.Freeze(context.Background(), tx, txKeys{testKey, &bound}, "sk", ""); err != nil {
		t.Fatal(err)
	}
	if bound != pgx.Tx(tx) {
		t.Error("the key store was not bound to Freeze's transaction")
	}
}

func TestMakeLive(t *testing.T) {
	read := step{sql: "SELECT live_version_id::text", row: []any{"v1", "cid"}}
	exists := step{sql: "SELECT EXISTS", row: []any{true}}
	move := step{sql: "SET live_version_id = $2"}
	record := step{sql: "INSERT INTO skill_version_transitions"}

	for name, tc := range map[string]struct {
		to, actor string
		steps     []step
		changed   bool
		wantErr   error
	}{
		"no such skill":      {to: "v2", steps: []step{{sql: read.sql, err: pgx.ErrNoRows}}, wantErr: skillversions.ErrSkillNotFound},
		"read fails":         {to: "v2", steps: []step{{sql: read.sql, err: errBoom}}, wantErr: errBoom},
		"already live":       {to: "v1", steps: []step{read}},
		"check fails":        {to: "v2", steps: []step{read, {sql: exists.sql, err: errBoom}}, wantErr: errBoom},
		"another's version":  {to: "v2", steps: []step{read, {sql: exists.sql, row: []any{false}}}, wantErr: skillversions.ErrVersionNotFound},
		"move fails":         {to: "v2", steps: []step{read, exists, {sql: move.sql, err: errBoom}}, wantErr: errBoom},
		"log fails":          {to: "v2", steps: []step{read, exists, move, {sql: record.sql, err: errBoom}}, wantErr: errBoom},
		"a partner switches": {to: "v2", actor: "p", steps: []step{read, exists, move, record}, changed: true},
		"the system does":    {to: "v2", steps: []step{read, exists, move, record}, changed: true},
	} {
		t.Run(name, func(t *testing.T) {
			tx := &scriptTx{t: t, steps: tc.steps}
			from, changed, err := skillversions.MakeLive(context.Background(), tx, "sk", tc.to, tc.actor, "why")
			if !errors.Is(err, tc.wantErr) || changed != tc.changed {
				t.Fatalf("MakeLive = %q, %v, %v; want changed %v, err %v", from, changed, err, tc.changed, tc.wantErr)
			}
			if tc.wantErr == nil && from != "v1" {
				t.Errorf("previous = %q, want v1", from)
			}
			if tc.changed {
				want := "system"
				if tc.actor != "" {
					want = "partner"
				}
				if got := tx.args[len(tx.args)-1][4]; got != want {
					t.Errorf("actor kind = %v, want %s", got, want)
				}
			}
			tx.done()
		})
	}
}

func TestSnapshotLive(t *testing.T) {
	first := []step{
		{sql: "FOR UPDATE OF s", row: workingCopy(t, working{})},
		{sql: "INSERT INTO skill_versions"},
	}
	for name, tc := range map[string]struct {
		steps []step
		want  error
	}{
		"freeze then make live": {steps: append(first[:2:2], step{sql: "SELECT live_version_id::text", row: []any{"live-1", "cid"}})},
		"freeze fails":          {steps: []step{{sql: "FOR UPDATE OF s", err: errBoom}}, want: errBoom},
		"make live fails":       {steps: append(first[:2:2], step{sql: "SELECT live_version_id::text", err: errBoom}), want: errBoom},
	} {
		t.Run(name, func(t *testing.T) {
			tx := &scriptTx{t: t, steps: tc.steps}
			id, err := skillversions.SnapshotLive(context.Background(), tx, testKey, "sk", "", "created")
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want == nil && id != "live-1" {
				t.Errorf("id = %q, want live-1", id)
			}
			tx.done()
		})
	}
	if _, err := uuid.Parse(skillversions.NewID()); err != nil {
		t.Errorf("NewID: %v", err)
	}
}
