package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eyelock/collective/libs/auth"
)

// fakeOffboardDB is a minimal partnerDB fake that covers only the three
// offboard methods. All other interface methods return zero values.
type fakeOffboardDB struct {
	deactivateErr error
	reactivateErr error
	purgeErr      error
	writes        int
}

func (f *fakeOffboardDB) DeactivateMember(_ context.Context, _, _, _ string) error {
	f.writes++
	return f.deactivateErr
}
func (f *fakeOffboardDB) ReactivateMember(_ context.Context, _, _ string) error {
	f.writes++
	return f.reactivateErr
}
func (f *fakeOffboardDB) PurgeMember(_ context.Context, _, _ string) error {
	f.writes++
	return f.purgeErr
}
func (f *fakeOffboardDB) ListMembersFiltered(_ context.Context, _, _ string, _ bool, _, _ string, _, _ int) ([]partnerMemberRow, error) {
	return nil, nil
}
func (f *fakeOffboardDB) CountMembersFiltered(_ context.Context, _, _ string, _ bool, _, _ string) (int, error) {
	return 0, nil
}
func (f *fakeOffboardDB) CountMembersByTier(_ context.Context, _, _ string, _ bool) (int, int, error) {
	return 0, 0, nil
}
func (f *fakeOffboardDB) PartnerByUsername(_ context.Context, _, _ string) (string, string, string, error) {
	return "", "", "", nil
}
func (f *fakeOffboardDB) PatchPartner(_ context.Context, _, _, _, _ string) error { return nil }
func (f *fakeOffboardDB) CollectiveMeta(_ context.Context, _ string) (string, string, error) {
	return "", "", nil
}
func (f *fakeOffboardDB) ListPublicAgents(_ context.Context, _ string) ([]publicAgentRow, error) {
	return nil, nil
}
func (f *fakeOffboardDB) SetPublicProfile(_ context.Context, _ string, _ bool, _ string) error {
	return nil
}
func (f *fakeOffboardDB) GetLivePollSeconds(_ context.Context, _ string) (int, error) {
	return 5, nil
}
func (f *fakeOffboardDB) SetLivePollSeconds(_ context.Context, _ string, _ int) error { return nil }
func (f *fakeOffboardDB) GetPartnerInviteTTLHours(_ context.Context, _ string) (int, error) {
	return 168, nil
}
func (f *fakeOffboardDB) SetPartnerInviteTTLHours(_ context.Context, _ string, _ int) error {
	return nil
}

// offboardTokens is a call-token verifier that accepts, for one collective.
func offboardTokens(collective string) *fakeCallTokens {
	return &fakeCallTokens{ok: true, collective: collective, caller: "p1"}
}

// noTx is a txBegin stub that always fails. emitMemberStatusChange is
// non-fatal, so the handler still returns 200 when the DB mutation succeeds.
func noTx(_ context.Context) (pgx.Tx, error) { return nil, errors.New("no-db") }

// validOffboardBody builds a JSON request body with all required fields.
const validDeactivateBody = `{"collective_id":"c1","actor_partner_id":"actor1","reason_category":"misconduct"}`
const validReactivateBody = `{"collective_id":"c1","actor_partner_id":"actor1"}`
const validPurgeBody = `{"collective_id":"c1","actor_partner_id":"actor1"}`

func TestHandleInternalDeactivateMember(t *testing.T) {
	t.Run("bad body → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodPost, "/v1/internal/members/p1/deactivate", "", map[string]string{"partner_id": "p1"})
		s.handleInternalDeactivateMember(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("want 400, got %d", rec.Code)
		}
	})

	t.Run("missing reason_category → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodPost, "/v1/internal/members/p1/deactivate",
			`{"collective_id":"c1","actor_partner_id":"actor1"}`,
			map[string]string{"partner_id": "p1"})
		s.handleInternalDeactivateMember(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("want 400, got %d", rec.Code)
		}
	})

	t.Run("already deactivated → 409", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{deactivateErr: errAlreadyDeactivated}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodPost, "/v1/internal/members/p1/deactivate", validDeactivateBody, map[string]string{"partner_id": "p1"})
		s.handleInternalDeactivateMember(rec, r)
		if rec.Code != http.StatusConflict {
			t.Fatalf("want 409, got %d", rec.Code)
		}
	})

	t.Run("other DB error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{deactivateErr: errors.New("boom")}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodPost, "/v1/internal/members/p1/deactivate", validDeactivateBody, map[string]string{"partner_id": "p1"})
		s.handleInternalDeactivateMember(rec, r)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("want 500, got %d", rec.Code)
		}
	})

	t.Run("happy path → 200", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodPost, "/v1/internal/members/p1/deactivate", validDeactivateBody, map[string]string{"partner_id": "p1"})
		s.handleInternalDeactivateMember(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rec.Code)
		}
	})
}

func TestHandleInternalDeactivateMember_UnknownReasonChangesNothing(t *testing.T) {
	db := &fakeOffboardDB{}
	txCalls := 0
	s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: db,
		txBegin: func(ctx context.Context) (pgx.Tx, error) { txCalls++; return noTx(ctx) }}
	rec := httptest.NewRecorder()
	r := req(http.MethodPost, "/v1/internal/members/p1/deactivate",
		`{"collective_id":"c1","actor_partner_id":"actor1","reason_category":"holiday"}`,
		map[string]string{"partner_id": "p1"})
	s.handleInternalDeactivateMember(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	for _, want := range []string{`"reason":"unknown_reason_category"`, "voluntary_departure, misconduct, inactivity, gdpr_request, other"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body %s lacks %q", rec.Body.String(), want)
		}
	}
	if db.writes != 0 || txCalls != 0 {
		t.Errorf("member writes %d, transactions %d; want none", db.writes, txCalls)
	}
}

func TestHandleInternalReactivateMember(t *testing.T) {
	t.Run("bad body → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodPost, "/v1/internal/members/p1/reactivate", "", map[string]string{"partner_id": "p1"})
		s.handleInternalReactivateMember(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("want 400, got %d", rec.Code)
		}
	})

	t.Run("not deactivated → 409", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{reactivateErr: errNotDeactivated}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodPost, "/v1/internal/members/p1/reactivate", validReactivateBody, map[string]string{"partner_id": "p1"})
		s.handleInternalReactivateMember(rec, r)
		if rec.Code != http.StatusConflict {
			t.Fatalf("want 409, got %d", rec.Code)
		}
	})

	t.Run("other DB error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{reactivateErr: errors.New("boom")}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodPost, "/v1/internal/members/p1/reactivate", validReactivateBody, map[string]string{"partner_id": "p1"})
		s.handleInternalReactivateMember(rec, r)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("want 500, got %d", rec.Code)
		}
	})

	t.Run("happy path → 200", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodPost, "/v1/internal/members/p1/reactivate", validReactivateBody, map[string]string{"partner_id": "p1"})
		s.handleInternalReactivateMember(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rec.Code)
		}
	})
}

func TestHandleInternalPurgeMember(t *testing.T) {
	t.Run("bad body → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodDelete, "/v1/internal/members/p1", "", map[string]string{"partner_id": "p1"})
		s.handleInternalPurgeMember(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("want 400, got %d", rec.Code)
		}
	})

	t.Run("purge blocked by history → 409", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{purgeErr: errPurgeBlockedHistory}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodDelete, "/v1/internal/members/p1", validPurgeBody, map[string]string{"partner_id": "p1"})
		s.handleInternalPurgeMember(rec, r)
		if rec.Code != http.StatusConflict {
			t.Fatalf("want 409, got %d", rec.Code)
		}
	})

	t.Run("other DB error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{purgeErr: errors.New("boom")}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodDelete, "/v1/internal/members/p1", validPurgeBody, map[string]string{"partner_id": "p1"})
		s.handleInternalPurgeMember(rec, r)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("want 500, got %d", rec.Code)
		}
	})

	t.Run("happy path → 200", func(t *testing.T) {
		s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: &fakeOffboardDB{}, txBegin: noTx}
		rec := httptest.NewRecorder()
		r := req(http.MethodDelete, "/v1/internal/members/p1", validPurgeBody, map[string]string{"partner_id": "p1"})
		s.handleInternalPurgeMember(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rec.Code)
		}
	})
}

// recordingTx captures the statements a transaction runs. Only the methods
// emitMemberStatusChange uses are implemented; anything else panics via the
// nil embedded interface, which would flag an unexpected call.
type recordingTx struct {
	pgx.Tx
	sqls      []string
	committed bool
}

func (r *recordingTx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	r.sqls = append(r.sqls, sql)
	return pgconn.CommandTag{}, nil
}
func (r *recordingTx) Commit(context.Context) error   { r.committed = true; return nil }
func (r *recordingTx) Rollback(context.Context) error { return nil }

func TestEmitMemberStatusChange_WritesOutboxAndAudit(t *testing.T) {
	tx := &recordingTx{}
	s := &server{logger: discardLogger(), txBegin: func(context.Context) (pgx.Tx, error) { return tx, nil }}

	if err := s.emitMemberStatusChange(context.Background(), "c1", "00000000-0000-0000-0000-000000000003", "00000000-0000-0000-0000-000000000001", "deactivated", "misconduct", ""); err != nil {
		t.Fatalf("emitMemberStatusChange: %v", err)
	}
	if len(tx.sqls) != 2 || !tx.committed {
		t.Fatalf("got %d statements, committed=%v; want the outbox event + the audit row, committed", len(tx.sqls), tx.committed)
	}
	audit := tx.sqls[1]
	if !strings.Contains(audit, "INSERT INTO member_status_changes") {
		t.Fatalf("second statement is not the audit insert: %s", audit)
	}
	// $1 is a collective id OR slug. Casting it to uuid in the first use types
	// the parameter as uuid, so slug=$1 fails with "text = uuid" on every call.
	if strings.Contains(audit, "$1::uuid") || !strings.Contains(audit, "id::text=$1 OR slug=$1") {
		t.Errorf("collective lookup must compare id::text=$1, got: %s", audit)
	}
}

// The three offboard writes behind the real middleware and the real call-token
// verifier: the middleware lets /v1/internal/ through, so the handler is the gate.
func TestMemberOffboardRoutes_CallTokenAuth(t *testing.T) {
	a, signer := callTokenFixture(t)
	mint := func(collective, member, audience string) string {
		tok, err := signer.Mint(auth.CallTokenClaims{RequestID: "r1", CollectiveID: collective, CallerPartnerID: member}, audience, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + tok
	}

	// Literal audiences: they are the wire contract with the gateway.
	const prefix = "collective:internal/offboard"
	routes := []struct{ name, method, path, body string }{
		{"deactivate", http.MethodPost, "/v1/internal/members/p1/deactivate", validDeactivateBody},
		{"reactivate", http.MethodPost, "/v1/internal/members/p1/reactivate", validReactivateBody},
		{"purge", http.MethodDelete, "/v1/internal/members/p1", validPurgeBody},
	}
	for _, route := range routes {
		audience := prefix + "/" + route.name
		valid := mint("c1", "p1", audience)
		type tokenCase struct {
			name, header string
			noVerifier   bool
			want         int
		}
		cases := []tokenCase{
			{"missing header", "", false, http.StatusUnauthorized},
			{"not a token", "x", false, http.StatusUnauthorized},
			{"junk bearer", "Bearer junk", false, http.StatusUnauthorized},
			{"wrong audience", mint("c1", "p1", internalVisibilityAudience), false, http.StatusUnauthorized},
			{"no action in audience", mint("c1", "p1", prefix), false, http.StatusUnauthorized},
			{"another collective", mint("c2", "p1", audience), false, http.StatusForbidden},
			{"another member", mint("c1", "p2", audience), false, http.StatusForbidden},
			{"no member", mint("c1", "", audience), false, http.StatusForbidden},
			{"no verifier", valid, true, http.StatusUnauthorized},
			{"gateway token", valid, false, http.StatusOK},
		}
		for _, other := range routes {
			if other.name != route.name {
				cases = append(cases, tokenCase{"token for " + other.name, mint("c1", "p1", prefix+"/"+other.name), false, http.StatusUnauthorized})
			}
		}
		for _, tc := range cases {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				db := &fakeOffboardDB{}
				s := &server{logger: discardLogger(), partnerDB: db, txBegin: noTx, callTokens: a}
				if tc.noVerifier {
					s.callTokens = nil
				}
				mux := http.NewServeMux()
				mux.HandleFunc("POST /v1/internal/members/{partner_id}/deactivate", s.handleInternalDeactivateMember)
				mux.HandleFunc("POST /v1/internal/members/{partner_id}/reactivate", s.handleInternalReactivateMember)
				mux.HandleFunc("DELETE /v1/internal/members/{partner_id}", s.handleInternalPurgeMember)

				r := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
				if tc.header != "" {
					r.Header.Set("Authorization", tc.header)
				}
				rec := httptest.NewRecorder()
				a.Middleware(mux).ServeHTTP(rec, r)

				if rec.Code != tc.want {
					t.Fatalf("want %d, got %d: %s", tc.want, rec.Code, rec.Body)
				}
				wantWrites := 0
				if tc.want == http.StatusOK {
					wantWrites = 1
				}
				if db.writes != wantWrites {
					t.Fatalf("want %d writes, got %d", wantWrites, db.writes)
				}
			})
		}
	}
}

func TestOffboard_LastPlatformAdminIs422(t *testing.T) {
	db := &fakeOffboardDB{deactivateErr: errLastPlatformAdmin}
	s := &server{logger: discardLogger(), callTokens: offboardTokens("c1"), partnerDB: db, txBegin: noTx}
	w := httptest.NewRecorder()
	r := req(http.MethodPost, "/v1/internal/members/p1/deactivate", validDeactivateBody, map[string]string{"partner_id": "p1"})
	r.Header.Set("Authorization", "Bearer t")
	s.handleInternalDeactivateMember(w, r)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422, body=%s", w.Code, w.Body.String())
	}
}
