package transitions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Shared test scaffolding, duplicated rather than imported from package
// main's seam_test.go — same pattern as every other domain move in this ADR.

const (
	vSlug     = "c0"
	vUsername = "test-user"
	vUUID     = "11111111-1111-1111-1111-111111111111"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func ctxReq(method, target, body, partnerID, collectiveSlug string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", vUsername)
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}

// fakeResolver is a fake collective.Resolver that always answers "c-uuid" for
// any non-empty slug.
type fakeResolver struct{}

func (fakeResolver) Resolve(_ context.Context, slug string) (string, error) {
	if slug == "" {
		return "", errors.New("missing collective_id")
	}
	return "c-uuid", nil
}

// fakeChecker is a fake partyclient.Checker — party membership per test case,
// independent of which rung kind is being asked about (the transitions
// handler itself doesn't care which domain answers IsParty; that dispatch is
// the registry's concern, ADR-0084).
type fakeChecker struct {
	allow bool
	err   error
}

func (f fakeChecker) IsParty(_ context.Context, _, _, _, partnerID string) (bool, error) {
	if partnerID == "" {
		return false, nil
	}
	return f.allow, f.err
}

// fakeStore fakes Store.
type fakeStore struct {
	inserts   []Insert
	insertErr error

	countN   int
	countErr error

	touching    []TransitionView
	touchingErr error

	outgoing    TransitionView
	outgoingOK  bool
	outgoingErr error
}

func (f *fakeStore) Insert(_ context.Context, t Insert) error {
	f.inserts = append(f.inserts, t)
	return f.insertErr
}
func (f *fakeStore) CountEdge(_ context.Context, _, _, _, _, _, _ string) (int, error) {
	return f.countN, f.countErr
}
func (f *fakeStore) ListTouching(_ context.Context, _, _, _ string) ([]TransitionView, error) {
	return f.touching, f.touchingErr
}
func (f *fakeStore) OutgoingEdge(_ context.Context, _, _, _ string) (TransitionView, bool, error) {
	return f.outgoing, f.outgoingOK, f.outgoingErr
}

// --- GET /v1/collab/{kind}/{id}/transitions (party guard) -------------------

func TestHandleCollabTransitions(t *testing.T) {
	edge := TransitionView{ID: vUUID, FromKind: "ask", FromID: "ask-1", ToKind: "review", ToID: "rev-1",
		Dial: "handler", FromValue: "agent", ToValue: "human", ActorKind: "partner"}

	get := func(d *Deps, kind, id string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		path := map[string]string{"kind": kind, "id": id}
		d.HandleCollabTransitions(rec, ctxReq(http.MethodGet, "/v1/collab/"+kind+"/"+id+"/transitions", "", vUUID, vSlug, path))
		return rec
	}
	decode := func(rec *httptest.ResponseRecorder) []TransitionView {
		var body struct {
			Transitions []TransitionView `json:"transitions"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return body.Transitions
	}

	t.Run("ask party sees the touching edges", func(t *testing.T) {
		ts := &fakeStore{touching: []TransitionView{edge}}
		d := &Deps{Store: ts, Parties: fakeChecker{allow: true}, Collectives: fakeResolver{}, Logger: discardLogger()}
		rec := get(d, "ask", vUUID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := decode(rec); len(got) != 1 || got[0].Dial != "handler" {
			t.Errorf("expected 1 handler edge, got %+v", got)
		}
	})

	t.Run("ask non-party sees an empty list (deny-as-absent, not 403)", func(t *testing.T) {
		ts := &fakeStore{touching: []TransitionView{edge}}
		d := &Deps{Store: ts, Parties: fakeChecker{allow: false}, Collectives: fakeResolver{}, Logger: discardLogger()}
		rec := get(d, "ask", vUUID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := decode(rec); len(got) != 0 {
			t.Errorf("non-party must see no edges, got %+v", got)
		}
	})

	t.Run("review party sees edges", func(t *testing.T) {
		ts := &fakeStore{touching: []TransitionView{edge}}
		d := &Deps{Store: ts, Parties: fakeChecker{allow: true}, Collectives: fakeResolver{}, Logger: discardLogger()}
		rec := get(d, "review", vUUID)
		if got := decode(rec); len(got) != 1 {
			t.Errorf("review party should see the edge, got %+v", got)
		}
	})

	t.Run("consultancy party sees edges", func(t *testing.T) {
		ts := &fakeStore{touching: []TransitionView{edge}}
		d := &Deps{Store: ts, Parties: fakeChecker{allow: true}, Collectives: fakeResolver{}, Logger: discardLogger()}
		rec := get(d, "consultancy", vUUID)
		if got := decode(rec); len(got) != 1 {
			t.Errorf("consultancy party should see the edge, got %+v", got)
		}
	})

	t.Run("unknown rung kind → empty list", func(t *testing.T) {
		ts := &fakeStore{touching: []TransitionView{edge}}
		d := &Deps{Store: ts, Parties: fakeChecker{allow: true}, Collectives: fakeResolver{}, Logger: discardLogger()}
		rec := get(d, "task", vUUID)
		if got := decode(rec); len(got) != 0 {
			t.Errorf("unknown kind must yield no edges, got %+v", got)
		}
	})

	t.Run("party-check store error → 500", func(t *testing.T) {
		ts := &fakeStore{}
		d := &Deps{Store: ts, Parties: fakeChecker{err: errors.New("boom")}, Collectives: fakeResolver{}, Logger: discardLogger()}
		rec := get(d, "ask", vUUID)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("ListTouching store error → 500", func(t *testing.T) {
		ts := &fakeStore{touchingErr: errors.New("boom")}
		d := &Deps{Store: ts, Parties: fakeChecker{allow: true}, Collectives: fakeResolver{}, Logger: discardLogger()}
		rec := get(d, "ask", vUUID)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// --- RungSupersededError (the freeze predicate, ADR-0074) -------------------

func TestRungSupersededError(t *testing.T) {
	tests := []struct {
		name           string
		kind, id       string
		outgoing       TransitionView
		outgoingOK     bool
		outgoingErr    error
		wantSuperseded bool
		wantErr        bool
		// wantNamesKind is the superseding rung word the reason must mention; "" skips.
		wantNamesKind string
	}{
		{
			name: "no outgoing edge → not superseded, no error",
			kind: "review", id: vUUID,
			outgoingOK:     false,
			wantSuperseded: false,
		},
		{
			name: "review graduated to a consultancy → superseded, names the consultancy",
			kind: "review", id: vUUID,
			outgoing:       TransitionView{FromKind: "review", FromID: vUUID, ToKind: "consultancy", ToID: "eng-1", Dial: "depth"},
			outgoingOK:     true,
			wantSuperseded: true,
			wantNamesKind:  "consultancy",
		},
		{
			name: "ask continued as a review → superseded, names the review",
			kind: "ask", id: vUUID,
			outgoing:       TransitionView{FromKind: "ask", FromID: vUUID, ToKind: "review", ToID: "rev-1", Dial: "handler"},
			outgoingOK:     true,
			wantSuperseded: true,
			wantNamesKind:  "review",
		},
		{
			name: "store error → surfaced (caller can 500), not silently superseded",
			kind: "review", id: vUUID,
			outgoingErr:    errors.New("boom"),
			wantSuperseded: false,
			wantErr:        true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := &fakeStore{outgoing: tc.outgoing, outgoingOK: tc.outgoingOK, outgoingErr: tc.outgoingErr}
			d := &Deps{Store: ts, Logger: discardLogger()}
			superseded, reason, err := d.RungSupersededError(context.Background(), "c-uuid", tc.kind, tc.id)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if superseded != tc.wantSuperseded {
				t.Fatalf("superseded = %v, want %v", superseded, tc.wantSuperseded)
			}
			if tc.wantNamesKind != "" && !strings.Contains(reason, tc.wantNamesKind) {
				t.Errorf("reason %q must name the superseding rung %q", reason, tc.wantNamesKind)
			}
			// NFR / "no UUIDs in user-facing messages": the reason must never leak the
			// superseding rung's id.
			if tc.wantSuperseded && strings.Contains(reason, tc.outgoing.ToID) {
				t.Errorf("reason %q must not leak the superseding rung id %q", reason, tc.outgoing.ToID)
			}
		})
	}
}
