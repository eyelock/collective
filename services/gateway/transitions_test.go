package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/interactions"
)

// AssistantInteractionView aliases interactions.AssistantInteractionView so
// this file's many literal usages didn't need touching when the interactions
// domain moved to its own package (ADR-0176) — this is its sole remaining
// package-main consumer, since review/consultancy haven't moved.
type AssistantInteractionView = interactions.AssistantInteractionView

// otherParty is a shared test fixture ID for "someone other than vCaller",
// used across the review/consultancy tests below.
const otherParty = "99999999-9999-9999-9999-999999999999"

// fakeInteractionsStore satisfies interactions.Store for the review-open
// (ask-source) tests, which need a party guard on the ask being continued.
type fakeInteractionsStore struct {
	get    []AssistantInteractionView
	getErr error
}

func (f *fakeInteractionsStore) ListAssistantForPartner(_ context.Context, _, _ string, _ int) ([]AssistantInteractionView, error) {
	return nil, nil
}
func (f *fakeInteractionsStore) GetAssistantInteraction(_ context.Context, _, _ string) ([]AssistantInteractionView, error) {
	return f.get, f.getErr
}
func (f *fakeInteractionsStore) ListAssistantForConversation(_ context.Context, _, _ string) ([]AssistantInteractionView, error) {
	return nil, nil
}

// --- fake transitionsStore --------------------------------------------------
//
// fakeTransitionsStore is package main's only fake for the transitions.Store
// seam (transitionsStore alias, transitions_wrapper.go) — still needed here
// because the review-open (ask-source) and consultancy accept/propose
// handlers below (reviews.go, handlers_consultancy_mgmt.go — neither domain
// moved yet) take a transitions store directly on *server and record/read
// depth transitions as part of their own logic. The transitions handler's own
// tests (HandleCollabTransitions, RungSupersededError) moved to
// internal/transitions/transitions_test.go with their own fake.

type fakeTransitionsStore struct {
	inserts   []transitionInsert
	insertErr error

	countN   int
	countErr error

	touching    []TransitionView
	touchingErr error

	outgoing    TransitionView
	outgoingOK  bool
	outgoingErr error
}

func (f *fakeTransitionsStore) Insert(_ context.Context, t transitionInsert) error {
	f.inserts = append(f.inserts, t)
	return f.insertErr
}
func (f *fakeTransitionsStore) CountEdge(_ context.Context, _, _, _, _, _, _ string) (int, error) {
	return f.countN, f.countErr
}
func (f *fakeTransitionsStore) ListTouching(_ context.Context, _, _, _ string) ([]TransitionView, error) {
	return f.touching, f.touchingErr
}
func (f *fakeTransitionsStore) OutgoingEdge(_ context.Context, _, _, _ string) (TransitionView, bool, error) {
	return f.outgoing, f.outgoingOK, f.outgoingErr
}

// --- review-open with an ask source (slice 2 handoff authz) -----------------

func TestReviewInteraction_AskSource(t *testing.T) {
	ar := allowedAccess("tell-me-a-joke") // owner = "00000000-0000-0000-0000-000000000009"
	owner := ar.Agent.OwnerPartner
	asker := vCaller

	do := func(is interactions.Store, rs *fakeReviewStore, ts *fakeTransitionsStore, callerID, payload string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", callerID, vSlug, nil)
		req := apitypes.InteractRequest{AgentID: ar.Agent.ID, EngagementLevel: "review", Payload: json.RawMessage(payload)}
		srv := &server{logger: discardLogger(), collectives: happyResolver(), reviews: rs, interactions: is, transitions: ts, parties: reviewStoreParties{rs: rs}, visibility: &fakeVisibility{}}
		srv.handleReviewInteraction(r.Context(), rec, "c-uuid", ar, callerID, req)
		return rec
	}

	t.Run("source_kind without source_id → 400", func(t *testing.T) {
		rec := do(&fakeInteractionsStore{}, &fakeReviewStore{}, &fakeTransitionsStore{}, asker,
			`{"topic":"t","text":"x","source_kind":"ask"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("unsupported source_kind → 400", func(t *testing.T) {
		rec := do(&fakeInteractionsStore{}, &fakeReviewStore{}, &fakeTransitionsStore{}, asker,
			`{"topic":"t","text":"x","source_kind":"review","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("source_id not a UUID → 400", func(t *testing.T) {
		rec := do(&fakeInteractionsStore{}, &fakeReviewStore{}, &fakeTransitionsStore{}, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"nope"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("source ask missing → 404 (deny-as-absent)", func(t *testing.T) {
		is := &fakeInteractionsStore{get: []AssistantInteractionView{}}
		rec := do(is, &fakeReviewStore{}, &fakeTransitionsStore{}, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("caller is neither asker nor owner → 404 (only a party can continue)", func(t *testing.T) {
		// The ask exists between two other parties; this caller may not deepen it.
		is := &fakeInteractionsStore{get: []AssistantInteractionView{{ID: vUUID, AskerPartner: otherParty, OwnerPartner: owner}}}
		rec := do(is, &fakeReviewStore{}, &fakeTransitionsStore{}, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("the ask's OWNER steps in → 200; target is the asker (ADR-0074 owner step-in)", func(t *testing.T) {
		is := &fakeInteractionsStore{get: []AssistantInteractionView{{ID: vUUID, AskerPartner: otherParty, OwnerPartner: owner}}}
		rs := &fakeReviewStore{}
		rec := do(is, rs, &fakeTransitionsStore{}, owner,
			`{"topic":"following up","text":"saw my agent's answer — checking in","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rs.opened == nil {
			t.Fatal("OpenThread not called")
		}
		if rs.opened.TargetPartner != otherParty {
			t.Errorf("review target = %q, want the ask's asker %q", rs.opened.TargetPartner, otherParty)
		}
		tr := rs.opened.Transition
		if tr == nil {
			t.Fatal("step-in transition not built")
		}
		if tr.Dial != "handler" || tr.FromValue != "agent" || tr.ToValue != "human" {
			t.Errorf("transition dial/values wrong: %+v", tr)
		}
		if tr.ActorKind != "partner" || tr.ActorID != owner {
			t.Errorf("transition actor must be the owner: %+v", tr)
		}
	})

	t.Run("the ask's asker continues → 200; target resolved from ask; handoff transition built", func(t *testing.T) {
		is := &fakeInteractionsStore{get: []AssistantInteractionView{{ID: vUUID, AskerPartner: asker, OwnerPartner: owner}}}
		rs := &fakeReviewStore{}
		rec := do(is, rs, &fakeTransitionsStore{}, asker,
			`{"topic":"more on this","text":"I'm not sure","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rs.opened == nil {
			t.Fatal("OpenThread not called")
		}
		if rs.opened.TargetPartner != owner {
			t.Errorf("review target = %q, want the ask's owner %q", rs.opened.TargetPartner, owner)
		}
		if rs.opened.SourceKind != "ask" || rs.opened.SourceID != vUUID {
			t.Errorf("source pair not carried: kind=%q id=%q", rs.opened.SourceKind, rs.opened.SourceID)
		}
		tr := rs.opened.Transition
		if tr == nil {
			t.Fatal("handoff transition not built")
		}
		if tr.FromKind != "ask" || tr.FromID != vUUID || tr.ToKind != "review" || tr.ToID != rs.opened.ThreadID {
			t.Errorf("transition edge wrong: %+v", tr)
		}
		if tr.Dial != "handler" || tr.FromValue != "agent" || tr.ToValue != "human" {
			t.Errorf("transition dial/values wrong: %+v", tr)
		}
		if tr.ActorKind != "partner" || tr.ActorID != asker {
			t.Errorf("transition actor wrong: %+v", tr)
		}
	})

	t.Run("source ask already superseded → 409 (freeze gate, ADR-0074 C4)", func(t *testing.T) {
		is := &fakeInteractionsStore{get: []AssistantInteractionView{{ID: vUUID, AskerPartner: asker, OwnerPartner: owner}}}
		ts := &fakeTransitionsStore{
			outgoing:   TransitionView{FromKind: "ask", FromID: vUUID, ToKind: "review", ToID: "rev-old"},
			outgoingOK: true,
		}
		rec := do(is, &fakeReviewStore{}, ts, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("no source → standalone review, no transition (slice-1 behaviour preserved)", func(t *testing.T) {
		rs := &fakeReviewStore{}
		rec := do(&fakeInteractionsStore{}, rs, &fakeTransitionsStore{}, asker, `{"topic":"t","text":"x"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if rs.opened == nil || rs.opened.Transition != nil || rs.opened.SourceKind != "" {
			t.Errorf("standalone review must carry no source/transition: %+v", rs.opened)
		}
		if rs.opened.TargetPartner != owner {
			t.Errorf("standalone review target = %q, want agent owner %q", rs.opened.TargetPartner, owner)
		}
	})
}

// --- consultancy accept graduation idempotency (slice 3) --------------------

func TestAcceptConsultancy_Graduation(t *testing.T) {
	// The accepter is the client; the engagement is proposed and graduated from a
	// review. allowedAccess's owner is the provider; the client is a third party.
	client := vCaller
	provider := "00000000-0000-0000-0000-000000000009"
	reviewID := "33333333-3333-3333-3333-333333333333"

	accept := func(cs *fakeConsultancyStore, ts *fakeTransitionsStore) *httptest.ResponseRecorder {
		srv := &server{logger: discardLogger(), collectives: happyResolver(), consultancy: cs, transitions: ts, parties: consultancyStoreParties{cs: cs}, visibility: &fakeVisibility{}}
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/consultancies/"+vUUID+"/accept", "", client, vSlug, map[string]string{"id": vUUID})
		srv.handleAcceptConsultancy(rec, r)
		return rec
	}

	baseStore := func() *fakeConsultancyStore {
		return &fakeConsultancyStore{
			loadActProvider: provider, loadActClient: client, loadActAgent: vUUID,
			loadActName: "tell-me-a-joke", loadActStatus: "proposed",
			setAffected: 1,
			loadSrcKind: "review", loadSrcID: reviewID,
		}
	}

	t.Run("accepting a review-sourced consultancy writes the free→paid depth transition once", func(t *testing.T) {
		ts := &fakeTransitionsStore{countN: 0} // not yet logged
		rec := accept(baseStore(), ts)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(ts.inserts) != 1 {
			t.Fatalf("expected exactly 1 transition insert, got %d", len(ts.inserts))
		}
		tr := ts.inserts[0]
		if tr.FromKind != "review" || tr.FromID != reviewID || tr.ToKind != "consultancy" || tr.ToID != vUUID {
			t.Errorf("transition edge wrong: %+v", tr)
		}
		if tr.Dial != "depth" || tr.FromValue != "free" || tr.ToValue != "paid" {
			t.Errorf("transition dial/values wrong: %+v", tr)
		}
		if tr.ActorKind != "partner" || tr.ActorID != client {
			t.Errorf("transition actor (the accepter) wrong: %+v", tr)
		}
	})

	t.Run("re-accept does not double-write (idempotent on the already-logged edge)", func(t *testing.T) {
		ts := &fakeTransitionsStore{countN: 1} // already logged
		_ = accept(baseStore(), ts)
		if len(ts.inserts) != 0 {
			t.Errorf("re-accept must not write a second transition, got %d", len(ts.inserts))
		}
	})

	t.Run("standalone consultancy (no source) records no transition", func(t *testing.T) {
		cs := baseStore()
		cs.loadSrcKind, cs.loadSrcID = "", ""
		ts := &fakeTransitionsStore{}
		_ = accept(cs, ts)
		if len(ts.inserts) != 0 {
			t.Errorf("standalone accept must record nothing, got %d", len(ts.inserts))
		}
	})

	t.Run("lost the accept race (affected=0) → no transition", func(t *testing.T) {
		cs := baseStore()
		cs.setAffected = 0
		ts := &fakeTransitionsStore{}
		rec := accept(cs, ts)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
		if len(ts.inserts) != 0 {
			t.Errorf("a lost race must record nothing, got %d", len(ts.inserts))
		}
	})

	t.Run("decline is not a graduation (no transition)", func(t *testing.T) {
		cs := baseStore()
		ts := &fakeTransitionsStore{}
		srv := &server{logger: discardLogger(), collectives: happyResolver(), consultancy: cs, transitions: ts, parties: consultancyStoreParties{cs: cs}, visibility: &fakeVisibility{}}
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/consultancies/"+vUUID+"/decline", "", client, vSlug, map[string]string{"id": vUUID})
		srv.handleDeclineConsultancy(rec, r)
		if len(ts.inserts) != 0 {
			t.Errorf("decline must record no transition, got %d", len(ts.inserts))
		}
	})
}

// --- consultancy-propose with a superseded source review (ADR-0074 C4) ------

func TestConsultancyPropose_SourceFreezeGate(t *testing.T) {
	ar := allowedAccess("tax-advisor")

	propose := func(cs *fakeConsultancyStore, ts *fakeTransitionsStore, payload string) *httptest.ResponseRecorder {
		srv := &server{
			logger:      discardLogger(),
			collectives: happyResolver(),
			consultancy: cs,
			transitions: ts,
			parties:     consultancyStoreParties{cs: cs},
			visibility:  &fakeVisibility{},
		}
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", provCaller, vSlug, nil)
		req := apitypes.InteractRequest{AgentID: ar.Agent.ID, EngagementLevel: "consultancy", Payload: json.RawMessage(payload)}
		srv.handleConsultancyInteraction(r.Context(), rec, "c-uuid", ar, provCaller, req)
		return rec
	}

	t.Run("source review already graduated → 409 (freeze gate, ADR-0074 C4)", func(t *testing.T) {
		ts := &fakeTransitionsStore{
			outgoing:   TransitionView{FromKind: "review", FromID: vUUID, ToKind: "consultancy", ToID: "eng-old", Dial: "depth"},
			outgoingOK: true,
		}
		payload := `{"client_partner":"` + clientCaller + `","topic":"t","scope":"s","source_kind":"review","source_id":"` + vUUID + `"}`
		rec := propose(&fakeConsultancyStore{}, ts, payload)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("source review NOT superseded → propose proceeds normally", func(t *testing.T) {
		ts := &fakeTransitionsStore{outgoingOK: false}
		payload := `{"client_partner":"` + clientCaller + `","topic":"t","scope":"s","source_kind":"review","source_id":"` + vUUID + `"}`
		rec := propose(&fakeConsultancyStore{}, ts, payload)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("no source → freeze gate skipped entirely", func(t *testing.T) {
		ts := &fakeTransitionsStore{}
		payload := `{"client_partner":"` + clientCaller + `","topic":"t","scope":"s"}`
		rec := propose(&fakeConsultancyStore{}, ts, payload)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(ts.inserts) != 0 {
			t.Errorf("no source must skip freeze check and write no transition, got %d inserts", len(ts.inserts))
		}
	})
}
