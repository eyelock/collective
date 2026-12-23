package consultancy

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
)

// Shared test scaffolding, duplicated rather than imported from package
// main's seam_test.go (this package can't import package main) — same
// pattern as every other domain move in this ADR.

const (
	vSlug        = "c0"
	vUUID        = "22222222-2222-2222-2222-222222222222"
	vUsername    = "test-user"
	provCaller   = "00000000-0000-0000-0000-000000000009"
	clientCaller = "22222222-2222-2222-2222-222222222222"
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

// fakeParties answers the resolver seam (ADR-0089) from whatever pairs the
// fake store was configured with.
type fakeParties struct{ cs *fakeStore }

func (p fakeParties) IsParty(_ context.Context, _, kind, _, partnerID string) (bool, error) {
	if kind != "consultancy" || partnerID == "" {
		return false, nil
	}
	for _, member := range []string{
		p.cs.loadTurnProvider, p.cs.loadTurnClient,
		p.cs.loadActProvider, p.cs.loadActClient,
		p.cs.get.ProviderPartner, p.cs.get.ClientPartner,
	} {
		if member != "" && member == partnerID {
			return true, nil
		}
	}
	return false, nil
}

// fakeSupersession fakes SupersessionChecker.
type fakeSupersession struct {
	supersededOK     bool
	supersededReason string
	supersededErr    error

	countN   int
	countErr error

	insertErr error
	inserts   []GraduationEdge
}

func (f *fakeSupersession) RungSupersededError(_ context.Context, _, _, _ string) (bool, string, error) {
	return f.supersededOK, f.supersededReason, f.supersededErr
}
func (f *fakeSupersession) CountEdge(_ context.Context, _, _, _, _, _, _ string) (int, error) {
	return f.countN, f.countErr
}
func (f *fakeSupersession) InsertTransition(_ context.Context, t GraduationEdge) error {
	f.inserts = append(f.inserts, t)
	return f.insertErr
}

// --- fake Store --------------------------------------------------------------

type fakeStore struct {
	proposeErr error
	proposed   *EngagementInsert

	loadTurnProvider, loadTurnClient, loadTurnAgent, loadTurnStatus string
	loadTurnErr                                                     error
	postErr                                                         error

	loadActProvider, loadActClient, loadActAgent, loadActName, loadActStatus string
	loadActErr                                                               error
	loadSrcKind, loadSrcID                                                   string
	loadSrcErr                                                               error
	setAffected                                                              int64
	setErr                                                                   error
	setFrom, setTo, setResolvedBy                                            string // capture last SetStatus args

	list        []ConsultancySummary
	listErr     error
	get         ConsultancySummary
	getErr      error
	turns       []TurnView
	turnsErr    error
	inbox       []ConsultancySummary
	inboxErr    error
	breaches    []SLABreach
	breachesErr error
}

func (f *fakeStore) ProposeEngagement(_ context.Context, e EngagementInsert, _ []byte) error {
	f.proposed = &e
	return f.proposeErr
}
func (f *fakeStore) LoadEngagementForTurn(_ context.Context, _, _ string) (provider, client, agentID, status string, err error) {
	return f.loadTurnProvider, f.loadTurnClient, f.loadTurnAgent, f.loadTurnStatus, f.loadTurnErr
}
func (f *fakeStore) PostTurn(_ context.Context, _, _, _, _, _, _ string, _ []byte) error {
	return f.postErr
}
func (f *fakeStore) LoadEngagementForAction(_ context.Context, _, _ string) (provider, client, agentID, agentName, status string, err error) {
	return f.loadActProvider, f.loadActClient, f.loadActAgent, f.loadActName, f.loadActStatus, f.loadActErr
}
func (f *fakeStore) LoadEngagementSource(_ context.Context, _, _ string) (sourceKind, sourceID string, err error) {
	return f.loadSrcKind, f.loadSrcID, f.loadSrcErr
}
func (f *fakeStore) SetStatus(_ context.Context, _, _, fromStatus, toStatus, resolvedBy, _ string, _ []byte) (int64, error) {
	f.setFrom, f.setTo, f.setResolvedBy = fromStatus, toStatus, resolvedBy
	return f.setAffected, f.setErr
}
func (f *fakeStore) ListEngagements(_ context.Context, _, _, _ string, limit, offset int) ([]ConsultancySummary, error) {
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
func (f *fakeStore) GetEngagement(_ context.Context, _, _ string) (ConsultancySummary, error) {
	return f.get, f.getErr
}
func (f *fakeStore) ListTurns(_ context.Context, _ string) ([]TurnView, error) {
	return f.turns, f.turnsErr
}
func (f *fakeStore) ListInboxConsultancy(_ context.Context, _, _ string, _ bool) ([]ConsultancySummary, error) {
	return f.inbox, f.inboxErr
}
func (f *fakeStore) ListBreaches(_ context.Context, _ string) ([]SLABreach, error) {
	return f.breaches, f.breachesErr
}

func depsFor(store *fakeStore, res fakeResolver) *Deps {
	return &Deps{
		Store:        store,
		Parties:      fakeParties{cs: store},
		Visibility:   &fakeVisibility{},
		Collectives:  res,
		Supersession: &fakeSupersession{},
		Logger:       discardLogger(),
	}
}

const testAgentID = "agent-1"

func testAgent() Agent { return Agent{ID: testAgentID, Name: "tax-advisor", OwnerPartner: provCaller} }

// --- pure helpers (no DB, no HTTP) ------------------------------------------

func TestVerbFor(t *testing.T) {
	if got := verbFor("declined"); got != "decline" {
		t.Errorf("verbFor(declined) = %q, want decline", got)
	}
	if got := verbFor("accepted"); got != "accept" {
		t.Errorf("verbFor(accepted) = %q, want accept", got)
	}
	// Any other status falls back to "accept".
	if got := verbFor("resolved"); got != "accept" {
		t.Errorf("verbFor(resolved) = %q, want accept", got)
	}
}

// TestNullIfEmpty covers store.go's "" → SQL NULL mapping for the optional
// source_kind/source_id columns — pure, no Postgres required.
func TestNullIfEmpty(t *testing.T) {
	if got := nullIfEmpty(""); got != nil {
		t.Errorf("nullIfEmpty(\"\") = %v, want nil", got)
	}
	if got := nullIfEmpty("review"); got != "review" {
		t.Errorf("nullIfEmpty(review) = %v, want review", got)
	}
}

func TestNormalizeAmount(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"", "0", true},
		{"  ", "0", true},
		{"100", "100", true},
		{"99.99", "99.99", true},
		{"0", "0", true},
		{"-1", "", false},
		{"not-a-number", "", false},
	}
	for _, c := range cases {
		got, ok := normalizeAmount(c.in)
		if ok != c.wantOK || (ok && got != c.want) {
			t.Errorf("normalizeAmount(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.wantOK)
		}
	}
}

func TestNormalizeSLAWindow(t *testing.T) {
	cases := []struct {
		in      string
		wantOK  bool
		wantNil bool
	}{
		{"", true, true},
		{"  ", true, true},
		{"48h", true, false},
		{"2s", true, false},
		{"not-a-duration", false, true},
		{"-1h", false, true},
	}
	for _, c := range cases {
		got, ok := normalizeSLAWindow(c.in)
		if ok != c.wantOK {
			t.Errorf("normalizeSLAWindow(%q) ok=%v, want %v", c.in, ok, c.wantOK)
		}
		if (got == nil) != c.wantNil {
			t.Errorf("normalizeSLAWindow(%q) nilness=%v, want %v", c.in, got == nil, c.wantNil)
		}
	}
	// Verify the seconds format for a known duration.
	got, ok := normalizeSLAWindow("48h")
	if !ok || got == nil {
		t.Fatalf("normalizeSLAWindow(48h) = (%v,%v)", got, ok)
	}
	if *got != "172800 seconds" {
		t.Errorf("normalizeSLAWindow(48h) = %q, want 172800 seconds", *got)
	}
}

func TestOptionalString(t *testing.T) {
	if got := optionalString(""); got != nil {
		t.Error("optionalString('') should be nil")
	}
	if got := optionalString("  "); got != nil {
		t.Error("optionalString('  ') should be nil (whitespace only)")
	}
	got := optionalString("hello")
	if got == nil || *got != "hello" {
		t.Errorf("optionalString('hello') = %v", got)
	}
}

func TestOptionalUUID(t *testing.T) {
	if got := optionalUUID(""); got != nil {
		t.Error("optionalUUID('') should be nil")
	}
	if got := optionalUUID("not-a-uuid"); got != nil {
		t.Error("optionalUUID(invalid) should be nil")
	}
	valid := "00000000-0000-0000-0000-000000000001"
	got := optionalUUID(valid)
	if got == nil || *got != valid {
		t.Errorf("optionalUUID(valid) = %v", got)
	}
}

// --- proposeConsultancy -----------------------------------------------------

func TestConsultancy_Propose(t *testing.T) {
	agent := testAgent()
	do := func(cs *fakeStore, callerID, payload string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", callerID, vSlug, nil)
		req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "consultancy", Payload: json.RawMessage(payload)}
		depsFor(cs, happyResolver()).HandleConsultancyInteraction(r.Context(), rec, "c-uuid", agent, callerID, req)
		return rec
	}
	full := `{"client_partner":"` + clientCaller + `","topic":"Q3 tax planning","scope":"two sessions","compensation_amount":"500.00"}`

	t.Run("non-owner caller → 403", func(t *testing.T) {
		if rec := do(&fakeStore{}, clientCaller, full); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("client_partner not a UUID → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, provCaller, `{"client_partner":"nope","topic":"t","scope":"s"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("client == provider → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, provCaller, `{"client_partner":"`+provCaller+`","topic":"t","scope":"s"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing topic → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, provCaller, `{"client_partner":"`+clientCaller+`","scope":"s"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing scope → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, provCaller, `{"client_partner":"`+clientCaller+`","topic":"t"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("negative amount → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, provCaller, `{"client_partner":"`+clientCaller+`","topic":"t","scope":"s","compensation_amount":"-5"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("invalid sla_response_window → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, provCaller, `{"client_partner":"`+clientCaller+`","topic":"t","scope":"s","sla_response_window":"banana"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("valid sla_response_window → normalized to seconds in insert", func(t *testing.T) {
		cs := &fakeStore{}
		rec := do(cs, provCaller, `{"client_partner":"`+clientCaller+`","topic":"t","scope":"s","sla_response_window":"48h"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if cs.proposed == nil || cs.proposed.SLAResponseWindow == nil || *cs.proposed.SLAResponseWindow != "172800 seconds" {
			t.Errorf("SLAResponseWindow = %v, want 172800 seconds", cs.proposed.SLAResponseWindow)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		if rec := do(&fakeStore{proposeErr: errors.New("boom")}, provCaller, full); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 with engagement_id + default currency", func(t *testing.T) {
		cs := &fakeStore{}
		rec := do(cs, provCaller, full)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var resp apitypes.InteractResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.EngagementID == "" {
			t.Errorf("expected engagement_id, got %s", rec.Body.String())
		}
		if cs.proposed == nil || cs.proposed.ProviderPartner != provCaller || cs.proposed.ClientPartner != clientCaller {
			t.Errorf("ProposeEngagement args wrong: %+v", cs.proposed)
		}
		if cs.proposed.CompensationCurrency != "USD" {
			t.Errorf("currency = %q, want defaulted USD", cs.proposed.CompensationCurrency)
		}
	})

	t.Run("visibility guard", func(t *testing.T) {
		vdo := func(vis *fakeVisibility) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			r := ctxReq(http.MethodPost, "/v1/interactions", "", provCaller, vSlug, nil)
			req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "consultancy", Payload: json.RawMessage(full)}
			d := depsFor(&fakeStore{}, happyResolver())
			d.Visibility = vis
			d.HandleConsultancyInteraction(r.Context(), rec, "c-uuid", agent, provCaller, req)
			return rec
		}
		t.Run("client outside visibility set → 403", func(t *testing.T) {
			if rec := vdo(&fakeVisibility{hidden: map[string]bool{provCaller + "|" + clientCaller: true}}); rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rec.Code)
			}
		})
		t.Run("visibility resolver error → 500 (fail-closed)", func(t *testing.T) {
			if rec := vdo(&fakeVisibility{err: errors.New("boom")}); rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500", rec.Code)
			}
		})
		t.Run("visible client → 200", func(t *testing.T) {
			if rec := vdo(&fakeVisibility{}); rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
		})
	})

	t.Run("source freeze gate (ADR-0074 C4)", func(t *testing.T) {
		payload := `{"client_partner":"` + clientCaller + `","topic":"t","scope":"s","source_kind":"review","source_id":"` + vUUID + `"}`
		t.Run("source review already graduated → 409", func(t *testing.T) {
			d := depsFor(&fakeStore{}, happyResolver())
			d.Supersession = &fakeSupersession{supersededOK: true, supersededReason: "already graduated"}
			rec := httptest.NewRecorder()
			r := ctxReq(http.MethodPost, "/v1/interactions", "", provCaller, vSlug, nil)
			req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "consultancy", Payload: json.RawMessage(payload)}
			d.HandleConsultancyInteraction(r.Context(), rec, "c-uuid", agent, provCaller, req)
			if rec.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
			}
		})
		t.Run("supersession check error → 500", func(t *testing.T) {
			d := depsFor(&fakeStore{}, happyResolver())
			d.Supersession = &fakeSupersession{supersededErr: errors.New("boom")}
			rec := httptest.NewRecorder()
			r := ctxReq(http.MethodPost, "/v1/interactions", "", provCaller, vSlug, nil)
			req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "consultancy", Payload: json.RawMessage(payload)}
			d.HandleConsultancyInteraction(r.Context(), rec, "c-uuid", agent, provCaller, req)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500", rec.Code)
			}
		})
	})
}

// --- postConsultancyTurn ----------------------------------------------------

func TestConsultancy_PostTurn(t *testing.T) {
	agent := testAgent()
	do := func(cs *fakeStore, callerID, payload string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", callerID, vSlug, nil)
		req := apitypes.InteractRequest{AgentID: agent.ID, EngagementLevel: "consultancy", Payload: json.RawMessage(payload)}
		depsFor(cs, happyResolver()).HandleConsultancyInteraction(r.Context(), rec, "c-uuid", agent, callerID, req)
		return rec
	}
	turn := `{"engagement_id":"` + vUUID + `","text":"here is my advice"}`
	accepted := func() *fakeStore {
		return &fakeStore{loadTurnProvider: provCaller, loadTurnClient: clientCaller, loadTurnAgent: agent.ID, loadTurnStatus: "accepted"}
	}

	t.Run("engagement_id not a UUID → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, provCaller, `{"engagement_id":"nope","text":"x"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing text → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, provCaller, `{"engagement_id":"`+vUUID+`"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("not found → 404 (silent)", func(t *testing.T) {
		if rec := do(&fakeStore{loadTurnErr: pgx.ErrNoRows}, provCaller, turn); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("lookup error → 500", func(t *testing.T) {
		if rec := do(&fakeStore{loadTurnErr: errors.New("boom")}, provCaller, turn); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("non-participant → 403", func(t *testing.T) {
		cs := accepted()
		if rec := do(cs, otherPartner, turn); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("not accepted (still proposed) → 409", func(t *testing.T) {
		cs := accepted()
		cs.loadTurnStatus = "proposed"
		if rec := do(cs, provCaller, turn); rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("agent mismatch → 400 (confused deputy)", func(t *testing.T) {
		cs := accepted()
		cs.loadTurnAgent = otherPartner
		if rec := do(cs, provCaller, turn); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("post error → 500", func(t *testing.T) {
		cs := accepted()
		cs.postErr = errors.New("boom")
		if rec := do(cs, provCaller, turn); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success (client posts) → 200", func(t *testing.T) {
		if rec := do(accepted(), clientCaller, turn); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
	})
}

// --- transitionConsultancy (accept / decline / resolve) ---------------------

func TestConsultancy_Transitions(t *testing.T) {
	path := map[string]string{"id": vUUID}
	call := func(h func(*Deps, http.ResponseWriter, *http.Request), cs *fakeStore, res fakeResolver, callerID string, p map[string]string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		d := depsFor(cs, res)
		h(d, rec, ctxReq(http.MethodPost, "/v1/consultancies/x/act", "", callerID, vSlug, p))
		return rec
	}
	accept := func(d *Deps, w http.ResponseWriter, r *http.Request) { d.HandleAcceptConsultancy(w, r) }
	decline := func(d *Deps, w http.ResponseWriter, r *http.Request) { d.HandleDeclineConsultancy(w, r) }
	resolve := func(d *Deps, w http.ResponseWriter, r *http.Request) { d.HandleResolveConsultancy(w, r) }

	proposed := func() *fakeStore {
		return &fakeStore{loadActProvider: provCaller, loadActClient: clientCaller, loadActAgent: "a", loadActName: "tax-advisor", loadActStatus: "proposed", setAffected: 1}
	}
	acceptedEng := func() *fakeStore {
		return &fakeStore{loadActProvider: provCaller, loadActClient: clientCaller, loadActAgent: "a", loadActName: "tax-advisor", loadActStatus: "accepted", setAffected: 1}
	}

	t.Run("no caller identity → 500", func(t *testing.T) {
		if rec := call(accept, proposed(), happyResolver(), "", path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		if rec := call(accept, proposed(), fakeResolver{err: errors.New("x")}, clientCaller, path); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid id → 400", func(t *testing.T) {
		if rec := call(accept, proposed(), happyResolver(), clientCaller, map[string]string{"id": "nope"}); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("not found → 404", func(t *testing.T) {
		if rec := call(accept, &fakeStore{loadActErr: pgx.ErrNoRows}, happyResolver(), clientCaller, path); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("lookup error → 500", func(t *testing.T) {
		if rec := call(accept, &fakeStore{loadActErr: errors.New("boom")}, happyResolver(), clientCaller, path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("non-participant → 404 (silent)", func(t *testing.T) {
		if rec := call(accept, proposed(), happyResolver(), otherPartner, path); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("provider tries to accept → 403 (client-only)", func(t *testing.T) {
		if rec := call(accept, proposed(), happyResolver(), provCaller, path); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("accept when already accepted → 409", func(t *testing.T) {
		if rec := call(accept, acceptedEng(), happyResolver(), clientCaller, path); rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("lost the race (affected=0) → 409", func(t *testing.T) {
		cs := proposed()
		cs.setAffected = 0
		if rec := call(accept, cs, happyResolver(), clientCaller, path); rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		cs := proposed()
		cs.setErr = errors.New("boom")
		if rec := call(accept, cs, happyResolver(), clientCaller, path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("client accepts → 200, transitions proposed→accepted", func(t *testing.T) {
		cs := proposed()
		rec := call(accept, cs, happyResolver(), clientCaller, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if cs.setFrom != "proposed" || cs.setTo != "accepted" {
			t.Errorf("transition = %s→%s, want proposed→accepted", cs.setFrom, cs.setTo)
		}
	})
	t.Run("client declines → 200, transitions proposed→declined", func(t *testing.T) {
		cs := proposed()
		rec := call(decline, cs, happyResolver(), clientCaller, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if cs.setTo != "declined" {
			t.Errorf("transition to %s, want declined", cs.setTo)
		}
	})
	t.Run("either party resolves → 200, records resolved_by", func(t *testing.T) {
		cs := acceptedEng()
		rec := call(resolve, cs, happyResolver(), provCaller, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if cs.setFrom != "accepted" || cs.setTo != "resolved" || cs.setResolvedBy != provCaller {
			t.Errorf("resolve args = from %s to %s by %s", cs.setFrom, cs.setTo, cs.setResolvedBy)
		}
	})
}

// --- accept graduation (ADR-0074 slice 3) -----------------------------------

func TestAcceptConsultancy_Graduation(t *testing.T) {
	client := clientCaller
	provider := provCaller
	reviewID := "33333333-3333-3333-3333-333333333333"

	accept := func(cs *fakeStore, sup *fakeSupersession) *httptest.ResponseRecorder {
		d := depsFor(cs, happyResolver())
		d.Supersession = sup
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/consultancies/"+vUUID+"/accept", "", client, vSlug, map[string]string{"id": vUUID})
		d.HandleAcceptConsultancy(rec, r)
		return rec
	}

	baseStore := func() *fakeStore {
		return &fakeStore{
			loadActProvider: provider, loadActClient: client, loadActAgent: vUUID,
			loadActName: "tax-advisor", loadActStatus: "proposed",
			setAffected: 1,
			loadSrcKind: "review", loadSrcID: reviewID,
		}
	}

	t.Run("accepting a review-sourced consultancy writes the free→paid depth transition once", func(t *testing.T) {
		sup := &fakeSupersession{countN: 0}
		rec := accept(baseStore(), sup)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(sup.inserts) != 1 {
			t.Fatalf("expected exactly 1 transition insert, got %d", len(sup.inserts))
		}
		tr := sup.inserts[0]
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
		sup := &fakeSupersession{countN: 1}
		_ = accept(baseStore(), sup)
		if len(sup.inserts) != 0 {
			t.Errorf("re-accept must not write a second transition, got %d", len(sup.inserts))
		}
	})

	t.Run("standalone consultancy (no source) records no transition", func(t *testing.T) {
		cs := baseStore()
		cs.loadSrcKind, cs.loadSrcID = "", ""
		sup := &fakeSupersession{}
		_ = accept(cs, sup)
		if len(sup.inserts) != 0 {
			t.Errorf("standalone accept must record nothing, got %d", len(sup.inserts))
		}
	})

	t.Run("lost the accept race (affected=0) → no transition", func(t *testing.T) {
		cs := baseStore()
		cs.setAffected = 0
		sup := &fakeSupersession{}
		rec := accept(cs, sup)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
		if len(sup.inserts) != 0 {
			t.Errorf("a lost race must record nothing, got %d", len(sup.inserts))
		}
	})

	t.Run("decline is not a graduation (no transition)", func(t *testing.T) {
		cs := baseStore()
		sup := &fakeSupersession{}
		d := depsFor(cs, happyResolver())
		d.Supersession = sup
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/consultancies/"+vUUID+"/decline", "", client, vSlug, map[string]string{"id": vUUID})
		d.HandleDeclineConsultancy(rec, r)
		if len(sup.inserts) != 0 {
			t.Errorf("decline must record no transition, got %d", len(sup.inserts))
		}
	})

	// recordGraduation is best-effort relative to the accept that already
	// committed (see its doc comment): a failure in any of its three lookup/
	// write steps must be logged, not surfaced, so the accept itself still
	// returns 200.
	t.Run("source lookup fails → accept still 200, logged, no transition", func(t *testing.T) {
		cs := baseStore()
		cs.loadSrcErr = errors.New("boom")
		sup := &fakeSupersession{}
		rec := accept(cs, sup)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(sup.inserts) != 0 {
			t.Errorf("a failed source lookup must record nothing, got %d", len(sup.inserts))
		}
	})

	t.Run("idempotency count check fails → accept still 200, logged, no transition", func(t *testing.T) {
		cs := baseStore()
		sup := &fakeSupersession{countErr: errors.New("boom")}
		rec := accept(cs, sup)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(sup.inserts) != 0 {
			t.Errorf("a failed idempotency check must record nothing, got %d", len(sup.inserts))
		}
	})

	t.Run("transition write fails → accept still 200, logged", func(t *testing.T) {
		cs := baseStore()
		sup := &fakeSupersession{insertErr: errors.New("boom")}
		rec := accept(cs, sup)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})
}

// --- handleListConsultancy / handleGetConsultancy ---------------------------

func TestConsultancy_ListAndGet(t *testing.T) {
	listDo := func(cs *fakeStore, callerID string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		depsFor(cs, happyResolver()).HandleListConsultancy(rec, ctxReq(http.MethodGet, "/v1/consultancies", "", callerID, vSlug, nil))
		return rec
	}
	t.Run("list no caller → 500", func(t *testing.T) {
		if rec := listDo(&fakeStore{}, ""); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("list store error → 500", func(t *testing.T) {
		if rec := listDo(&fakeStore{listErr: errors.New("boom")}, provCaller); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("list success → 200", func(t *testing.T) {
		if rec := listDo(&fakeStore{list: []ConsultancySummary{{ID: "e1"}}}, provCaller); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("list pagination: more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		cs := &fakeStore{list: []ConsultancySummary{{ID: "e1"}, {ID: "e2"}, {ID: "e3"}}}
		rec := httptest.NewRecorder()
		depsFor(cs, happyResolver()).HandleListConsultancy(rec, ctxReq(http.MethodGet, "/v1/consultancies?limit=2", "", provCaller, vSlug, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
	})
	t.Run("list pagination: last page → no Link header", func(t *testing.T) {
		cs := &fakeStore{list: []ConsultancySummary{{ID: "e1"}, {ID: "e2"}}}
		rec := httptest.NewRecorder()
		depsFor(cs, happyResolver()).HandleListConsultancy(rec, ctxReq(http.MethodGet, "/v1/consultancies?limit=5", "", provCaller, vSlug, nil))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})

	getDo := func(cs *fakeStore, callerID string, p map[string]string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		depsFor(cs, happyResolver()).HandleGetConsultancy(rec, ctxReq(http.MethodGet, "/v1/consultancies/x", "", callerID, vSlug, p))
		return rec
	}
	path := map[string]string{"id": vUUID}
	t.Run("get invalid id → 400", func(t *testing.T) {
		if rec := getDo(&fakeStore{}, provCaller, map[string]string{"id": "nope"}); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("get not found → 404", func(t *testing.T) {
		if rec := getDo(&fakeStore{getErr: pgx.ErrNoRows}, provCaller, path); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("get non-participant → 404 (silent)", func(t *testing.T) {
		cs := &fakeStore{get: ConsultancySummary{ID: vUUID, ProviderPartner: provCaller, ClientPartner: clientCaller}}
		if rec := getDo(cs, otherPartner, path); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("get turns error → 500", func(t *testing.T) {
		cs := &fakeStore{get: ConsultancySummary{ID: vUUID, ProviderPartner: provCaller, ClientPartner: clientCaller}, turnsErr: errors.New("boom")}
		if rec := getDo(cs, provCaller, path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("get breaches error → 500", func(t *testing.T) {
		cs := &fakeStore{get: ConsultancySummary{ID: vUUID, ProviderPartner: provCaller, ClientPartner: clientCaller}, breachesErr: errors.New("boom")}
		if rec := getDo(cs, provCaller, path); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("get success → 200 with turns + breaches", func(t *testing.T) {
		cs := &fakeStore{
			get:      ConsultancySummary{ID: vUUID, ProviderPartner: provCaller, ClientPartner: clientCaller},
			turns:    []TurnView{{ID: "t1"}},
			breaches: []SLABreach{{OwingPartner: provCaller, WaitingPartner: clientCaller}},
		}
		if rec := getDo(cs, clientCaller, path); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}
