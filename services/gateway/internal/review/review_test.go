package review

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

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/interactions"
)

// Shared test scaffolding, duplicated rather than imported from package
// main's seam_test.go (this package can't import package main) — same
// pattern as every other domain move in this ADR.

const (
	vSlug        = "c0"
	vUUID        = "22222222-2222-2222-2222-222222222222"
	vUsername    = "test-user"
	vCaller      = "11111111-1111-1111-1111-111111111111"
	otherPartner = "99999999-9999-9999-9999-999999999999"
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

// fakeResolver stands in for *collective.Cache.
type fakeResolver struct {
	id  string
	err error
}

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return f.id, f.err }

func happyResolver() fakeResolver { return fakeResolver{id: "c-uuid"} }

// fakeVisibility fakes visibility.Checker. Default: everyone is visible.
type fakeVisibility struct {
	hidden map[string]bool
	err    error
}

func (f *fakeVisibility) VisibleTo(_ context.Context, _, viewerID, targetID string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if viewerID == targetID {
		return true, nil
	}
	return !f.hidden[viewerID+"|"+targetID], nil
}

func (f *fakeVisibility) Standing(_ context.Context, _, _ string) (string, error) {
	return "partner", nil
}

// fakeInteractions fakes interactions.Store — just enough for the review-open
// (ask-source) tests, which need a party guard on the ask being continued.
type fakeInteractions struct {
	get    []interactions.AssistantInteractionView
	getErr error
}

func (f *fakeInteractions) ListAssistantForPartner(_ context.Context, _, _ string, _ int) ([]interactions.AssistantInteractionView, error) {
	return nil, nil
}
func (f *fakeInteractions) GetAssistantInteraction(_ context.Context, _, _ string) ([]interactions.AssistantInteractionView, error) {
	return f.get, f.getErr
}
func (f *fakeInteractions) ListAssistantForConversation(_ context.Context, _, _ string) ([]interactions.AssistantInteractionView, error) {
	return nil, nil
}

// fakeSupersession fakes SupersessionChecker.
type fakeSupersession struct {
	supersededOK     bool
	supersededReason string
	supersededErr    error
}

func (f *fakeSupersession) RungSupersededError(_ context.Context, _, _, _ string) (bool, string, error) {
	return f.supersededOK, f.supersededReason, f.supersededErr
}

// --- fake Store --------------------------------------------------------------

type fakeStore struct {
	openErr error
	opened  *ThreadInsert

	loadTurnAsker, loadTurnTarget, loadTurnAgent, loadTurnStatus string
	loadTurnErr                                                  error
	postErr                                                      error
	postCalled                                                   bool

	loadResAsker, loadResTarget, loadResAgent, loadResName, loadResStatus string
	loadResErr                                                            error
	resolveAffected                                                       int64
	resolveErr                                                            error

	list     []ReviewThreadSummary
	listErr  error
	get      ReviewThreadSummary
	getErr   error
	turns    []TurnView
	turnsErr error
	inbox    []ReviewThreadSummary
	inboxErr error

	intentID  string
	intentErr error
}

func (f *fakeStore) OpenThread(_ context.Context, t ThreadInsert, _ []byte) error {
	f.opened = &t
	return f.openErr
}
func (f *fakeStore) LoadThreadForTurn(_ context.Context, _, _ string) (asker, target, agentID, status string, err error) {
	return f.loadTurnAsker, f.loadTurnTarget, f.loadTurnAgent, f.loadTurnStatus, f.loadTurnErr
}
func (f *fakeStore) PostTurn(_ context.Context, _, _, _, _, _, _ string, _ []byte) error {
	f.postCalled = true
	return f.postErr
}
func (f *fakeStore) LoadThreadForResolve(_ context.Context, _, _ string) (asker, target, agentID, agentName, status string, err error) {
	return f.loadResAsker, f.loadResTarget, f.loadResAgent, f.loadResName, f.loadResStatus, f.loadResErr
}
func (f *fakeStore) ResolveThread(_ context.Context, _, _, _, _ string, _ []byte) (int64, error) {
	return f.resolveAffected, f.resolveErr
}
func (f *fakeStore) ListReviews(_ context.Context, _, _, _ string, limit, offset int) ([]ReviewThreadSummary, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if offset >= len(f.list) {
		return nil, nil
	}
	end := offset + limit
	if end > len(f.list) || limit <= 0 {
		end = len(f.list)
	}
	return f.list[offset:end], nil
}
func (f *fakeStore) GetReview(_ context.Context, _, _ string) (ReviewThreadSummary, error) {
	return f.get, f.getErr
}
func (f *fakeStore) ListTurns(_ context.Context, _ string) ([]TurnView, error) {
	return f.turns, f.turnsErr
}
func (f *fakeStore) ListInboxReviews(_ context.Context, _, _ string, _ bool) ([]ReviewThreadSummary, error) {
	return f.inbox, f.inboxErr
}
func (f *fakeStore) InsertConsultancyIntent(_ context.Context, _, _ string, _, _ *string, _ string) (string, error) {
	return f.intentID, f.intentErr
}

// fakeParties answers the resolver seam (ADR-0089) from whatever pairs the
// fake store was configured with.
type fakeParties struct {
	rs  *fakeStore
	err error
}

func (p fakeParties) IsParty(_ context.Context, _, kind, _, partnerID string) (bool, error) {
	if p.err != nil {
		return false, p.err
	}
	if kind != "review" || partnerID == "" {
		return false, nil
	}
	for _, member := range []string{
		p.rs.loadTurnAsker, p.rs.loadTurnTarget,
		p.rs.loadResAsker, p.rs.loadResTarget,
		p.rs.get.AskerPartner, p.rs.get.TargetPartner,
	} {
		if member != "" && member == partnerID {
			return true, nil
		}
	}
	return false, nil
}

func depsFor(store *fakeStore, res fakeResolver) *Deps {
	return &Deps{
		Store:        store,
		Interactions: &fakeInteractions{},
		Parties:      fakeParties{rs: store},
		Visibility:   &fakeVisibility{},
		Collectives:  res,
		Supersession: &fakeSupersession{},
		Logger:       discardLogger(),
	}
}

func depsWithInteractions(store *fakeStore, res fakeResolver, is *fakeInteractions) *Deps {
	d := depsFor(store, res)
	d.Interactions = is
	return d
}

func depsWithSupersession(store *fakeStore, res fakeResolver, sc *fakeSupersession) *Deps {
	d := depsFor(store, res)
	d.Supersession = sc
	return d
}

const testAgentID = "agent-1"

func testAgent() Agent {
	return Agent{ID: testAgentID, Name: "tell-me-a-joke", OwnerPartner: "00000000-0000-0000-0000-000000000009"}
}

// --- HandleReviewInteraction: open a thread ---------------------------------

func TestReviewInteraction_OpenThread(t *testing.T) {
	agent := testAgent()
	do := func(rs *fakeStore, payload string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", vCaller, vSlug, nil)
		req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "review", Payload: json.RawMessage(payload)}
		depsFor(rs, happyResolver()).HandleReviewInteraction(r.Context(), rec, "c-uuid", agent, vCaller, req)
		return rec
	}

	t.Run("missing text → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, `{"topic":"CSS review"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing topic → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, `{"text":"please review"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("topic too long → 400", func(t *testing.T) {
		topic := make([]byte, reviewTopicMaxLen+1)
		for i := range topic {
			topic[i] = 'x'
		}
		if rec := do(&fakeStore{}, `{"topic":"`+string(topic)+`","text":"hi"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		if rec := do(&fakeStore{openErr: errors.New("boom")}, `{"topic":"CSS","text":"hi"}`); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 with thread + turn ids", func(t *testing.T) {
		rs := &fakeStore{}
		rec := do(rs, `{"topic":"CSS review","text":"take a look"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var resp apitypes.InteractResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.ThreadID == "" || resp.TurnID == "" {
			t.Errorf("expected thread+turn ids, got %s", rec.Body.String())
		}
		if rs.opened == nil || rs.opened.AskerPartner != vCaller || rs.opened.TargetPartner != agent.OwnerPartner {
			t.Errorf("OpenThread args wrong: %+v", rs.opened)
		}
	})
}

// --- HandleReviewInteraction: post a turn -----------------------------------

func TestReviewInteraction_PostTurn(t *testing.T) {
	agent := testAgent()
	do := func(rs *fakeStore, callerID, payload string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", callerID, vSlug, nil)
		req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "review", Payload: json.RawMessage(payload)}
		depsFor(rs, happyResolver()).HandleReviewInteraction(r.Context(), rec, "c-uuid", agent, callerID, req)
		return rec
	}
	turn := `{"thread_id":"` + vUUID + `","text":"a reply"}`

	t.Run("thread_id not a UUID → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, vCaller, `{"thread_id":"nope","text":"x"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("thread not found → 404 (silent)", func(t *testing.T) {
		if rec := do(&fakeStore{loadTurnErr: pgx.ErrNoRows}, vCaller, turn); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("lookup error → 500", func(t *testing.T) {
		if rec := do(&fakeStore{loadTurnErr: errors.New("boom")}, vCaller, turn); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("caller not a participant → 403", func(t *testing.T) {
		rs := &fakeStore{loadTurnAsker: otherPartner, loadTurnTarget: otherPartner, loadTurnAgent: agent.ID, loadTurnStatus: "open"}
		if rec := do(rs, vCaller, turn); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("thread not open → 409", func(t *testing.T) {
		rs := &fakeStore{loadTurnAsker: vCaller, loadTurnTarget: otherPartner, loadTurnAgent: agent.ID, loadTurnStatus: "resolved"}
		if rec := do(rs, vCaller, turn); rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("agent_id mismatch → 400 (confused deputy guard)", func(t *testing.T) {
		rs := &fakeStore{loadTurnAsker: vCaller, loadTurnTarget: otherPartner, loadTurnAgent: otherPartner, loadTurnStatus: "open"}
		if rec := do(rs, vCaller, turn); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("post error → 500", func(t *testing.T) {
		rs := &fakeStore{loadTurnAsker: vCaller, loadTurnTarget: otherPartner, loadTurnAgent: agent.ID, loadTurnStatus: "open", postErr: errors.New("boom")}
		if rec := do(rs, vCaller, turn); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rs := &fakeStore{loadTurnAsker: vCaller, loadTurnTarget: otherPartner, loadTurnAgent: agent.ID, loadTurnStatus: "open"}
		if rec := do(rs, vCaller, turn); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	// Freeze gate (ADR-0074): a review the dial turned out of (graduated to a
	// consultancy) is read-only at the API tier, mirroring the web freeze (#130).
	t.Run("superseded review → 409 before the participant/status checks", func(t *testing.T) {
		// A participant on an OPEN thread — the turn would otherwise succeed. The
		// only thing that rejects it is the supersession edge.
		rs := &fakeStore{loadTurnAsker: vCaller, loadTurnTarget: otherPartner, loadTurnAgent: agent.ID, loadTurnStatus: "open"}
		sc := &fakeSupersession{supersededOK: true, supersededReason: "superseded by consultancy eng-1"}
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", vCaller, vSlug, nil)
		req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "review", Payload: json.RawMessage(turn)}
		depsWithSupersession(rs, happyResolver(), sc).HandleReviewInteraction(r.Context(), rec, "c-uuid", agent, vCaller, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409 (frozen rung); body=%s", rec.Code, rec.Body.String())
		}
		var resp apitypes.InteractResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if !strings.Contains(resp.Reason, "consultancy") {
			t.Errorf("reason %q must name the superseding consultancy", resp.Reason)
		}
		// The gate runs BEFORE the turn write — the store must not have been touched.
		if rs.postCalled {
			t.Error("PostTurn must not run on a superseded rung")
		}
	})

	t.Run("supersession lookup error → 500", func(t *testing.T) {
		rs := &fakeStore{loadTurnAsker: vCaller, loadTurnTarget: otherPartner, loadTurnAgent: agent.ID, loadTurnStatus: "open"}
		sc := &fakeSupersession{supersededErr: errors.New("boom")}
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", vCaller, vSlug, nil)
		req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "review", Payload: json.RawMessage(turn)}
		depsWithSupersession(rs, happyResolver(), sc).HandleReviewInteraction(r.Context(), rec, "c-uuid", agent, vCaller, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// --- review-open with an ask source (slice 2 handoff authz) -----------------

func TestReviewInteraction_AskSource(t *testing.T) {
	agent := testAgent()
	owner := agent.OwnerPartner
	asker := vCaller

	do := func(is *fakeInteractions, rs *fakeStore, sc *fakeSupersession, callerID, payload string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", callerID, vSlug, nil)
		req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "review", Payload: json.RawMessage(payload)}
		d := depsWithInteractions(rs, happyResolver(), is)
		d.Supersession = sc
		d.HandleReviewInteraction(r.Context(), rec, "c-uuid", agent, callerID, req)
		return rec
	}

	t.Run("source_kind without source_id → 400", func(t *testing.T) {
		rec := do(&fakeInteractions{}, &fakeStore{}, &fakeSupersession{}, asker,
			`{"topic":"t","text":"x","source_kind":"ask"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("unsupported source_kind → 400", func(t *testing.T) {
		rec := do(&fakeInteractions{}, &fakeStore{}, &fakeSupersession{}, asker,
			`{"topic":"t","text":"x","source_kind":"review","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("source_id not a UUID → 400", func(t *testing.T) {
		rec := do(&fakeInteractions{}, &fakeStore{}, &fakeSupersession{}, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"nope"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("source lookup error → 500", func(t *testing.T) {
		is := &fakeInteractions{getErr: errors.New("boom")}
		rec := do(is, &fakeStore{}, &fakeSupersession{}, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("source ask missing → 404 (deny-as-absent)", func(t *testing.T) {
		is := &fakeInteractions{get: []interactions.AssistantInteractionView{}}
		rec := do(is, &fakeStore{}, &fakeSupersession{}, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("caller is neither asker nor owner → 404 (only a party can continue)", func(t *testing.T) {
		// The ask exists between two other parties; this caller may not deepen it.
		is := &fakeInteractions{get: []interactions.AssistantInteractionView{{ID: vUUID, AskerPartner: otherPartner, OwnerPartner: owner}}}
		rec := do(is, &fakeStore{}, &fakeSupersession{}, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("the ask's OWNER steps in → 200; target is the asker (ADR-0074 owner step-in)", func(t *testing.T) {
		is := &fakeInteractions{get: []interactions.AssistantInteractionView{{ID: vUUID, AskerPartner: otherPartner, OwnerPartner: owner}}}
		rs := &fakeStore{}
		rec := do(is, rs, &fakeSupersession{}, owner,
			`{"topic":"following up","text":"saw my agent's answer — checking in","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rs.opened == nil {
			t.Fatal("OpenThread not called")
		}
		if rs.opened.TargetPartner != otherPartner {
			t.Errorf("review target = %q, want the ask's asker %q", rs.opened.TargetPartner, otherPartner)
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
		is := &fakeInteractions{get: []interactions.AssistantInteractionView{{ID: vUUID, AskerPartner: asker, OwnerPartner: owner}}}
		rs := &fakeStore{}
		rec := do(is, rs, &fakeSupersession{}, asker,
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
		is := &fakeInteractions{get: []interactions.AssistantInteractionView{{ID: vUUID, AskerPartner: asker, OwnerPartner: owner}}}
		sc := &fakeSupersession{supersededOK: true, supersededReason: "already superseded"}
		rec := do(is, &fakeStore{}, sc, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("source ask supersession lookup error → 500", func(t *testing.T) {
		is := &fakeInteractions{get: []interactions.AssistantInteractionView{{ID: vUUID, AskerPartner: asker, OwnerPartner: owner}}}
		sc := &fakeSupersession{supersededErr: errors.New("boom")}
		rec := do(is, &fakeStore{}, sc, asker,
			`{"topic":"t","text":"x","source_kind":"ask","source_id":"`+vUUID+`"}`)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("no source → standalone review, no transition (slice-1 behaviour preserved)", func(t *testing.T) {
		rs := &fakeStore{}
		rec := do(&fakeInteractions{}, rs, &fakeSupersession{}, asker, `{"topic":"t","text":"x"}`)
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

// --- visibility guard (ADR-0099 §4) ------------------------------------------

func TestReviewOpen_VisibilityGuard(t *testing.T) {
	agent := testAgent()
	owner := agent.OwnerPartner
	do := func(vis *fakeVisibility) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", vCaller, vSlug, nil)
		d := depsFor(&fakeStore{}, happyResolver())
		d.Visibility = vis
		req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "review", Payload: json.RawMessage(`{"topic":"CSS review","text":"take a look"}`)}
		d.HandleReviewInteraction(r.Context(), rec, "c-uuid", agent, vCaller, req)
		return rec
	}

	t.Run("target outside visibility set → 403", func(t *testing.T) {
		if rec := do(&fakeVisibility{hidden: map[string]bool{vCaller + "|" + owner: true}}); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("visibility resolver error → 500 (fail-closed)", func(t *testing.T) {
		if rec := do(&fakeVisibility{err: errors.New("boom")}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("visible target → 200", func(t *testing.T) {
		if rec := do(&fakeVisibility{}); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- HandleResolveReview -----------------------------------------------------

func TestHandleResolveReview(t *testing.T) {
	path := map[string]string{"id": vUUID}
	do := func(rs *fakeStore, res fakeResolver, callerID string, p map[string]string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		depsFor(rs, res).HandleResolveReview(rec, ctxReq(http.MethodPost, "/v1/reviews/x/resolve", "", callerID, vSlug, p))
		return rec
	}

	t.Run("no caller identity → 500", func(t *testing.T) {
		if rec := do(&fakeStore{}, happyResolver(), "", path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		if rec := do(&fakeStore{}, fakeResolver{err: errors.New("x")}, vCaller, path); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid thread id → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, happyResolver(), vCaller, map[string]string{"id": "nope"}); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("thread not found → 404", func(t *testing.T) {
		if rec := do(&fakeStore{loadResErr: pgx.ErrNoRows}, happyResolver(), vCaller, path); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("lookup error (non-ErrNoRows) → 500", func(t *testing.T) {
		if rec := do(&fakeStore{loadResErr: errors.New("boom")}, happyResolver(), vCaller, path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("permission check error → 500", func(t *testing.T) {
		rs := &fakeStore{loadResAsker: vCaller, loadResTarget: otherPartner, loadResName: "joke", loadResStatus: "open"}
		rec := httptest.NewRecorder()
		d := depsFor(rs, happyResolver())
		d.Parties = fakeParties{rs: rs, err: errors.New("boom")}
		d.HandleResolveReview(rec, ctxReq(http.MethodPost, "/v1/reviews/x/resolve", "", vCaller, vSlug, path))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("caller not a participant → 404 (silent)", func(t *testing.T) {
		rs := &fakeStore{loadResAsker: otherPartner, loadResTarget: otherPartner, loadResName: "joke", loadResStatus: "open"}
		if rec := do(rs, happyResolver(), vCaller, path); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("thread not open → 409", func(t *testing.T) {
		rs := &fakeStore{loadResAsker: vCaller, loadResTarget: otherPartner, loadResName: "joke", loadResStatus: "resolved"}
		if rec := do(rs, happyResolver(), vCaller, path); rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("resolve store error → 500", func(t *testing.T) {
		rs := &fakeStore{loadResAsker: vCaller, loadResTarget: otherPartner, loadResName: "joke", loadResStatus: "open", resolveErr: errors.New("boom")}
		if rec := do(rs, happyResolver(), vCaller, path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("lost the race (0 rows) → 409", func(t *testing.T) {
		rs := &fakeStore{loadResAsker: vCaller, loadResTarget: otherPartner, loadResName: "joke", loadResStatus: "open", resolveAffected: 0}
		if rec := do(rs, happyResolver(), vCaller, path); rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rs := &fakeStore{loadResAsker: vCaller, loadResTarget: otherPartner, loadResName: "joke", loadResStatus: "open", resolveAffected: 1}
		if rec := do(rs, happyResolver(), vCaller, path); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("success, caller is the target → 200 (otherParty resolves to the asker)", func(t *testing.T) {
		// loadRes* swapped: the asker calling resolve is otherPartner, the caller
		// (vCaller) is the target — exercises the `callerID == target` branch.
		rs := &fakeStore{loadResAsker: otherPartner, loadResTarget: vCaller, loadResName: "joke", loadResStatus: "open", resolveAffected: 1}
		if rec := do(rs, happyResolver(), vCaller, path); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- HandleListReviews --------------------------------------------------------

func TestHandleListReviews(t *testing.T) {
	do := func(rs *fakeStore, res fakeResolver, callerID string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		depsFor(rs, res).HandleListReviews(rec, ctxReq(http.MethodGet, "/v1/reviews", "", callerID, vSlug, nil))
		return rec
	}
	t.Run("no caller identity → 500", func(t *testing.T) {
		if rec := do(&fakeStore{}, happyResolver(), ""); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		if rec := do(&fakeStore{}, fakeResolver{err: errors.New("x")}, vCaller); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		if rec := do(&fakeStore{listErr: errors.New("boom")}, happyResolver(), vCaller); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 with a bare-array body (ADR-0139)", func(t *testing.T) {
		rs := &fakeStore{list: []ReviewThreadSummary{{ID: "t1"}}}
		rec := do(rs, happyResolver(), vCaller)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var threads []ReviewThreadSummary
		_ = json.Unmarshal(rec.Body.Bytes(), &threads)
		if len(threads) != 1 || threads[0].ID != "t1" {
			t.Errorf("unexpected body: %s", rec.Body.String())
		}
	})
	t.Run("pagination: more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		rs := &fakeStore{list: []ReviewThreadSummary{{ID: "t1"}, {ID: "t2"}, {ID: "t3"}}}
		rec := httptest.NewRecorder()
		depsFor(rs, happyResolver()).HandleListReviews(rec, ctxReq(http.MethodGet, "/v1/reviews?limit=2", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
	})
	t.Run("pagination: last page → no Link header", func(t *testing.T) {
		rs := &fakeStore{list: []ReviewThreadSummary{{ID: "t1"}, {ID: "t2"}}}
		rec := httptest.NewRecorder()
		depsFor(rs, happyResolver()).HandleListReviews(rec, ctxReq(http.MethodGet, "/v1/reviews?limit=5", "", vCaller, vSlug, nil))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})
}

// --- HandleGetReview ----------------------------------------------------------

func TestHandleGetReview(t *testing.T) {
	path := map[string]string{"id": vUUID}
	do := func(rs *fakeStore, res fakeResolver, callerID string, p map[string]string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		depsFor(rs, res).HandleGetReview(rec, ctxReq(http.MethodGet, "/v1/reviews/x", "", callerID, vSlug, p))
		return rec
	}

	t.Run("collective resolve fails → 401", func(t *testing.T) {
		if rec := do(&fakeStore{}, fakeResolver{err: errors.New("x")}, vCaller, path); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid thread id → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, happyResolver(), vCaller, map[string]string{"id": "nope"}); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("thread not found → 404", func(t *testing.T) {
		if rec := do(&fakeStore{getErr: pgx.ErrNoRows}, happyResolver(), vCaller, path); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("lookup error (non-ErrNoRows) → 500", func(t *testing.T) {
		if rec := do(&fakeStore{getErr: errors.New("boom")}, happyResolver(), vCaller, path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("caller not a participant → 404 (silent)", func(t *testing.T) {
		rs := &fakeStore{get: ReviewThreadSummary{ID: vUUID, AskerPartner: otherPartner, TargetPartner: otherPartner}}
		if rec := do(rs, happyResolver(), vCaller, path); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("turns query error → 500", func(t *testing.T) {
		rs := &fakeStore{get: ReviewThreadSummary{ID: vUUID, AskerPartner: vCaller, TargetPartner: otherPartner}, turnsErr: errors.New("boom")}
		if rec := do(rs, happyResolver(), vCaller, path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 with summary + turns", func(t *testing.T) {
		rs := &fakeStore{
			get:   ReviewThreadSummary{ID: vUUID, AskerPartner: vCaller, TargetPartner: otherPartner},
			turns: []TurnView{{ID: "turn1", Body: "hi"}},
		}
		rec := do(rs, happyResolver(), vCaller, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var detail reviewDetail
		_ = json.Unmarshal(rec.Body.Bytes(), &detail)
		if detail.ID != vUUID || len(detail.Turns) != 1 {
			t.Errorf("unexpected detail: %s", rec.Body.String())
		}
	})
}

// --- HandleConsultancyIntent --------------------------------------------------

func TestHandleConsultancyIntent(t *testing.T) {
	do := func(rs *fakeStore, res fakeResolver, callerID, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		depsFor(rs, res).HandleConsultancyIntent(rec, ctxReq(http.MethodPost, "/v1/consultancies", body, callerID, vSlug, nil))
		return rec
	}
	good := `{"use_case":"I need a deep CSS audit","agent_id":"` + vUUID + `"}`

	t.Run("no caller identity → 500", func(t *testing.T) {
		if rec := do(&fakeStore{}, happyResolver(), "", good); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		if rec := do(&fakeStore{}, fakeResolver{err: errors.New("x")}, vCaller, good); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, happyResolver(), vCaller, "{bad"); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing use_case → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, happyResolver(), vCaller, `{"agent_id":"`+vUUID+`"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("bad agent_id → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, happyResolver(), vCaller, `{"use_case":"x","agent_id":"nope"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		if rec := do(&fakeStore{intentErr: errors.New("boom")}, happyResolver(), vCaller, good); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success without agent_id → 200", func(t *testing.T) {
		rec := do(&fakeStore{intentID: "intent1"}, happyResolver(), vCaller, `{"use_case":"general guidance"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body struct {
			IntentID string `json:"intent_id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body.IntentID != "intent1" {
			t.Errorf("intent_id = %q, want intent1", body.IntentID)
		}
	})
	t.Run("success with expected_value → 200", func(t *testing.T) {
		rec := do(&fakeStore{intentID: "intent2"}, happyResolver(), vCaller,
			`{"use_case":"deep audit","expected_value":"faster turnaround on CSS reviews"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})
}

// --- TestNullIfEmpty (store.go's "" → SQL NULL mapping) ----------------------

func TestNullIfEmpty(t *testing.T) {
	if got := nullIfEmpty(""); got != nil {
		t.Errorf("nullIfEmpty(\"\") = %v, want nil", got)
	}
	if got := nullIfEmpty("ask"); got != "ask" {
		t.Errorf("nullIfEmpty(ask) = %v, want ask", got)
	}
}
