package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/pending"
)

var errTest = errors.New("boom")

// fakePendingStore is the unit-test double for the FR31 approval gate seam.
type fakePendingStore struct {
	parked  *pending.InteractionInsert
	parkErr error

	rec     pending.Record
	loadErr error

	claimN    int64
	claimErr  error
	recordN   int64
	recordErr error
	lost      []pending.Record
	lostErr   error
	stopN     int64
	stopErr   error

	list    []pending.InteractionView
	listErr error

	// recorded
	approvedPayload []byte
	stoppedPayload  []byte
}

func (f *fakePendingStore) Park(_ context.Context, ins pending.InteractionInsert, _ []byte) error {
	f.parked = &ins
	return f.parkErr
}
func (f *fakePendingStore) LoadForDecision(_ context.Context, _, _ string) (pending.Record, error) {
	return f.rec, f.loadErr
}
func (f *fakePendingStore) Claim(_ context.Context, _, _, _ string) (int64, error) {
	return f.claimN, f.claimErr
}
func (f *fakePendingStore) RecordResult(_ context.Context, _, _, _ string, payload []byte) (int64, error) {
	f.approvedPayload = payload
	return f.recordN, f.recordErr
}
func (f *fakePendingStore) ListUnrecorded(context.Context, time.Duration, int) ([]pending.Record, error) {
	return f.lost, f.lostErr
}
func (f *fakePendingStore) Stop(_ context.Context, _, _, _, _ string, payload []byte) (int64, error) {
	f.stoppedPayload = payload
	return f.stopN, f.stopErr
}
func (f *fakePendingStore) ListPendingForOwner(_ context.Context, _, _ string, limit, offset int) ([]pending.InteractionView, error) {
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

// approvalServer wires the minimum the gate handlers need.
func approvalServer(ps pending.Store) *server {
	return &server{
		logger:      discardLogger(),
		collectives: happyResolver(),
		pending:     ps,
		llm:         nopLLM,
	}
}

// jokeSnapshot is a canned-agent snapshot owned by vCaller, so invokeForApproval
// hits the canned path (nopLLM) and returns "ok".
func jokeSnapshot(t *testing.T) []byte {
	t.Helper()
	b, err := json.Marshal(registryAgent{ID: vUUID, Name: "tell-me-a-joke", ResponseField: "joke", OwnerPartner: vCaller})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParkForApproval_Returns202AndParks(t *testing.T) {
	fp := &fakePendingStore{}
	s := approvalServer(fp)
	rec := httptest.NewRecorder()
	ar := &registryAccessResponse{Agent: registryAgent{ID: vUUID, Name: "tell-me-a-joke", OwnerPartner: vCaller}}
	req := apitypes.InteractRequest{AgentID: vUUID, EngagementLevel: "assistant", Payload: json.RawMessage(`{"message":"hi"}`)}

	s.parkForApproval(context.Background(), rec, "c-uuid", ar, "33333333-3333-3333-3333-333333333333", req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	if fp.parked == nil {
		t.Fatal("expected a parked interaction")
	}
	if fp.parked.OwnerPartner != vCaller || fp.parked.EngagementLevel != "assistant" {
		t.Errorf("parked = %+v", fp.parked)
	}
	var resp apitypes.InteractResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "pending_approval" || resp.InteractionID == "" {
		t.Errorf("resp = %+v", resp)
	}
}

func TestParkForApproval_DeactivatedOwnerIsRefused(t *testing.T) {
	ob := &fakeOutboxStore{}
	s := approvalServer(&fakePendingStore{parkErr: pending.ErrOwnerDeactivated})
	s.outbox = ob
	rec := httptest.NewRecorder()
	ar := &registryAccessResponse{Agent: registryAgent{ID: vUUID, Name: "tell-me-a-joke", OwnerPartner: vCaller}}
	req := apitypes.InteractRequest{AgentID: vUUID, EngagementLevel: "assistant", Payload: json.RawMessage(`{"message":"hi"}`)}

	s.parkForApproval(context.Background(), rec, "c-uuid", ar, "33333333-3333-3333-3333-333333333333", req)

	var resp apitypes.InteractResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || resp.Status != forums.StatusNotTakingRequests || resp.Status == "denied" || resp.Reason != reasonNotTakingRequests || resp.InteractionID != "" {
		t.Errorf("code = %d, resp = %+v", rec.Code, resp)
	}
}

func approveReq(s *server, partnerID, id, verb string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/interactions/"+id+"/"+verb, "", partnerID, vSlug, map[string]string{"id": id})
	if verb == "stop" {
		s.handleStopInteraction(rec, r)
	} else {
		s.handleApproveInteraction(rec, r)
	}
	return rec
}

func TestDecideInteraction_GuardBranches(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"

	t.Run("no caller → 500", func(t *testing.T) {
		rec := approveReq(approvalServer(&fakePendingStore{}), "", id, "approve")
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("invalid id → 400", func(t *testing.T) {
		rec := approveReq(approvalServer(&fakePendingStore{}), vCaller, "not-a-uuid", "approve")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("not owner → 404 silent", func(t *testing.T) {
		fp := &fakePendingStore{rec: pending.Record{ID: id, CollectiveID: "c-uuid", OwnerPartner: "99999999-9999-9999-9999-999999999999", Status: "pending_approval"}}
		rec := approveReq(approvalServer(fp), vCaller, id, "approve")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("wrong status → 409", func(t *testing.T) {
		fp := &fakePendingStore{rec: pending.Record{ID: id, CollectiveID: "c-uuid", OwnerPartner: vCaller, Status: "approved"}}
		rec := approveReq(approvalServer(fp), vCaller, id, "approve")
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
}

func TestApprovePending_HappyPath(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fp := &fakePendingStore{
		rec: pending.Record{
			ID: id, CollectiveID: "c-uuid", AgentID: vUUID, AgentName: "tell-me-a-joke",
			CallerPartner: "33333333-3333-3333-3333-333333333333", OwnerPartner: vCaller,
			EngagementLevel: "assistant", Status: "pending_approval",
			RequestPayload: json.RawMessage(`{"message":"hi"}`), AgentSnapshot: jokeSnapshot(t),
		},
		claimN:  1,
		recordN: 1,
	}
	rec := approveReq(approvalServer(fp), vCaller, id, "approve")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp apitypes.InteractResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "ok" {
		t.Errorf("resp.Status = %q, want ok", resp.Status)
	}
	if resp.Safeguards == nil {
		t.Error("assistant approval should carry safeguards")
	}
	// The emitted event must carry pending_id so the notifier can address the caller.
	if !strings.Contains(string(fp.approvedPayload), id) {
		t.Errorf("approved payload missing pending_id: %s", fp.approvedPayload)
	}
}

func TestApprovePending_LostRaceReturns409(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fp := &fakePendingStore{
		rec: pending.Record{
			ID: id, CollectiveID: "c-uuid", AgentName: "tell-me-a-joke", OwnerPartner: vCaller,
			EngagementLevel: "assistant", Status: "pending_approval",
			RequestPayload: json.RawMessage(`{}`), AgentSnapshot: jokeSnapshot(t),
		},
		claimN:  0, // someone else already decided
		recordN: 1, // so only the lost claim can cause the 409
	}
	rec := approveReq(approvalServer(fp), vCaller, id, "approve")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if fp.approvedPayload != nil {
		t.Errorf("the agent ran without the claim: %s", fp.approvedPayload)
	}
}

// claimingStore keeps the row's status, as the database does, so that requests
// made during a run see what it has claimed.
type claimingStore struct {
	fakePendingStore
	mu       sync.Mutex
	recorded int
}

func (c *claimingStore) LoadForDecision(context.Context, string, string) (pending.Record, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rec, nil
}

func (c *claimingStore) move(to string) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec.Status != "pending_approval" {
		return 0
	}
	c.rec.Status = to
	return 1
}

func (c *claimingStore) Claim(context.Context, string, string, string) (int64, error) {
	return c.move("approved"), nil
}

func (c *claimingStore) Stop(context.Context, string, string, string, string, []byte) (int64, error) {
	return c.move("stopped"), nil
}

func (c *claimingStore) RecordResult(context.Context, string, string, string, []byte) (int64, error) {
	c.recorded++
	return 1, nil
}

func TestApprovePending_DecisionDuringTheRunIsRefused(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	snap, _ := json.Marshal(registryAgent{ID: vUUID, Name: "remote", ResponseField: "answer", OwnerPartner: vCaller, RuntimeURL: "https://runtime.example/x"})
	for _, verb := range []string{"stop", "approve"} {
		t.Run("then "+verb, func(t *testing.T) {
			store := &claimingStore{fakePendingStore: fakePendingStore{rec: pending.Record{
				ID: id, CollectiveID: "c-uuid", AgentName: "remote", OwnerPartner: vCaller,
				CallerPartner: "33333333-3333-3333-3333-333333333333", EngagementLevel: "assistant",
				Status: "pending_approval", RequestPayload: json.RawMessage(`{}`), AgentSnapshot: snap,
			}}}
			s := approvalServer(store)
			rt := &heldRuntime{started: make(chan struct{}), release: make(chan struct{})}
			s.runtime = rt
			ob := &fakeOutboxStore{}
			s.outbox = ob

			first := make(chan *httptest.ResponseRecorder, 1)
			go func() { first <- approveReq(s, vCaller, id, "approve") }()
			<-rt.started
			during := approveReq(s, vCaller, id, verb)
			close(rt.release)
			ran := <-first

			if during.Code != http.StatusConflict || ran.Code != http.StatusOK {
				t.Errorf("%s during the run = %d, approve = %d, want 409 and 200", verb, during.Code, ran.Code)
			}
			if rt.runs.Load() != 1 || store.recorded != 1 || len(ob.events) != 1 {
				t.Errorf("runs = %d, records = %d, usage rows = %d, want one of each", rt.runs.Load(), store.recorded, len(ob.events))
			}
		})
	}
}

// A run whose result cannot be recorded has still been spent.
func TestApprovePending_UnrecordedRunIsStillMetered(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	snap, _ := json.Marshal(registryAgent{ID: vUUID, Name: "remote", ResponseField: "answer", OwnerPartner: vCaller, RuntimeURL: "https://runtime.example/x"})
	for name, tc := range map[string]struct {
		store fakePendingStore
		want  int
	}{
		"store error": {fakePendingStore{claimN: 1, recordErr: errTest}, http.StatusInternalServerError},
		"row closed":  {fakePendingStore{claimN: 1}, http.StatusConflict},
	} {
		t.Run(name, func(t *testing.T) {
			tc.store.rec = pending.Record{
				ID: id, CollectiveID: "c-uuid", AgentName: "remote", OwnerPartner: vCaller,
				EngagementLevel: "assistant", Status: "pending_approval",
				RequestPayload: json.RawMessage(`{}`), AgentSnapshot: snap,
			}
			s := approvalServer(&tc.store)
			s.runtime = &fakeRuntime{status: "ok"}
			ob := &fakeOutboxStore{}
			s.outbox = ob
			if rec := approveReq(s, vCaller, id, "approve"); rec.Code != tc.want {
				t.Errorf("status = %d, want %d", rec.Code, tc.want)
			}
			if len(ob.events) != 1 || ob.events[0].eventType != "llm.usage" {
				t.Errorf("outbox events = %v, want one llm.usage", ob.events)
			}
		})
	}
}

func TestStopPending_HappyPath(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fp := &fakePendingStore{
		rec: pending.Record{
			ID: id, CollectiveID: "c-uuid", AgentName: "tell-me-a-joke",
			CallerPartner: "33333333-3333-3333-3333-333333333333", OwnerPartner: vCaller,
			EngagementLevel: "assistant", Status: "pending_approval", RequestPayload: json.RawMessage(`{}`),
		},
		stopN: 1,
	}
	rec := approveReq(approvalServer(fp), vCaller, id, "stop")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Status != "stopped" {
		t.Errorf("resp.Status = %q, want stopped", resp.Status)
	}
	if !strings.Contains(string(fp.stoppedPayload), id) {
		t.Errorf("stopped payload missing pending_id: %s", fp.stoppedPayload)
	}
}

func TestListPending_OK(t *testing.T) {
	fp := &fakePendingStore{list: []pending.InteractionView{{ID: "x", Status: "pending_approval"}}}
	s := approvalServer(fp)
	rec := httptest.NewRecorder()
	s.handleListPendingInteractions(rec, ctxReq(http.MethodGet, "/v1/interactions?status=pending_approval", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

// GET /v1/interactions (pending queue) gains ADR-0139 pagination (was
// previously capped at LIMIT 200 with no Link header).
func TestListPending_Pagination(t *testing.T) {
	items := func(n int) []pending.InteractionView {
		out := make([]pending.InteractionView, n)
		for i := range out {
			out[i] = pending.InteractionView{ID: fmt.Sprintf("p%d", i), Status: "pending_approval"}
		}
		return out
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		fp := &fakePendingStore{list: items(3)}
		s := approvalServer(fp)
		rec := httptest.NewRecorder()
		s.handleListPendingInteractions(rec, ctxReq(http.MethodGet, "/v1/interactions?status=pending_approval&limit=2", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []pending.InteractionView
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("pending = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		fp := &fakePendingStore{list: items(2)}
		s := approvalServer(fp)
		rec := httptest.NewRecorder()
		s.handleListPendingInteractions(rec, ctxReq(http.MethodGet, "/v1/interactions?status=pending_approval&limit=5", "", vCaller, vSlug, nil))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})
}

func TestListPending_RejectsOtherStatus(t *testing.T) {
	s := approvalServer(&fakePendingStore{})
	rec := httptest.NewRecorder()
	s.handleListPendingInteractions(rec, ctxReq(http.MethodGet, "/v1/interactions?status=approved", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestParkForApproval_StoreErrorReturns500(t *testing.T) {
	fp := &fakePendingStore{parkErr: errTest}
	s := approvalServer(fp)
	rec := httptest.NewRecorder()
	ar := &registryAccessResponse{Agent: registryAgent{ID: vUUID, Name: "x", OwnerPartner: vCaller}}
	s.parkForApproval(context.Background(), rec, "c-uuid", ar, vCaller, apitypes.InteractRequest{EngagementLevel: "assistant"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestDecideInteraction_LoadErrorReturns500(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fp := &fakePendingStore{loadErr: errTest}
	rec := approveReq(approvalServer(fp), vCaller, id, "approve")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestDecideInteraction_NotFoundReturns404(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fp := &fakePendingStore{loadErr: pgx.ErrNoRows}
	rec := approveReq(approvalServer(fp), vCaller, id, "approve")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestApprovePending_StoreErrorReturns500(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fp := &fakePendingStore{
		rec: pending.Record{
			ID: id, CollectiveID: "c-uuid", AgentName: "tell-me-a-joke", OwnerPartner: vCaller,
			EngagementLevel: "assistant", Status: "pending_approval",
			RequestPayload: json.RawMessage(`{}`), AgentSnapshot: jokeSnapshot(t),
		},
		claimErr: errTest,
	}
	rec := approveReq(approvalServer(fp), vCaller, id, "approve")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestApprovePending_CorruptSnapshotReturns500(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fp := &fakePendingStore{
		rec: pending.Record{
			ID: id, CollectiveID: "c-uuid", OwnerPartner: vCaller, EngagementLevel: "assistant",
			Status: "pending_approval", RequestPayload: json.RawMessage(`{}`),
			AgentSnapshot: json.RawMessage(`not json`),
		},
	}
	rec := approveReq(approvalServer(fp), vCaller, id, "approve")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestApprovePending_RuntimeAgent(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	snap, _ := json.Marshal(registryAgent{ID: vUUID, Name: "remote", ResponseField: "answer", OwnerPartner: vCaller, RuntimeURL: "https://runtime.example/x"})
	fp := &fakePendingStore{
		rec: pending.Record{
			ID: id, CollectiveID: "c-uuid", AgentName: "remote",
			CallerPartner: "33333333-3333-3333-3333-333333333333", OwnerPartner: vCaller,
			EngagementLevel: "assistant", Status: "pending_approval",
			RequestPayload: json.RawMessage(`{"message":"hi"}`), AgentSnapshot: snap,
		},
		claimN:  1,
		recordN: 1,
	}
	s := approvalServer(fp)
	s.runtime = &fakeRuntime{resp: invokeResponse{Result: map[string]any{"answer": "remote ok"}}, status: "ok"}
	ob := &fakeOutboxStore{}
	s.outbox = ob
	rec := approveReq(s, vCaller, id, "approve")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Status != "ok" || !strings.Contains(string(resp.Result), "remote ok") {
		t.Errorf("resp = %+v", resp)
	}
	// An approved run is metered like a direct one.
	if len(ob.events) != 1 || ob.events[0].eventType != "llm.usage" {
		t.Errorf("outbox events = %v, want one llm.usage", ob.events)
	}
}

func TestStopPending_StoreErrorReturns500(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fp := &fakePendingStore{
		rec: pending.Record{
			ID: id, CollectiveID: "c-uuid", AgentName: "x", OwnerPartner: vCaller,
			EngagementLevel: "assistant", Status: "pending_approval", RequestPayload: json.RawMessage(`{}`),
		},
		stopErr: errTest,
	}
	rec := approveReq(approvalServer(fp), vCaller, id, "stop")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestListPending_NoCallerReturns500(t *testing.T) {
	s := approvalServer(&fakePendingStore{})
	rec := httptest.NewRecorder()
	s.handleListPendingInteractions(rec, ctxReq(http.MethodGet, "/v1/interactions", "", "", vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestListPending_StoreErrorReturns500(t *testing.T) {
	s := approvalServer(&fakePendingStore{listErr: errTest})
	rec := httptest.NewRecorder()
	s.handleListPendingInteractions(rec, ctxReq(http.MethodGet, "/v1/interactions", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestMergePendingID(t *testing.T) {
	out := mergePendingID(json.RawMessage(`{"joke":"ha"}`), "p-1")
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if m["joke"] != "ha" || m["pending_id"] != "p-1" {
		t.Errorf("merged = %v", m)
	}
	// empty/non-object input still yields a valid object with the marker.
	out = mergePendingID(nil, "p-2")
	m = nil
	_ = json.Unmarshal(out, &m)
	if m["pending_id"] != "p-2" {
		t.Errorf("merged(nil) = %v", m)
	}
}

func TestSweepLostApprovals_RecordsEachAsCancelled(t *testing.T) {
	lost := []pending.Record{{
		ID: "44444444-4444-4444-4444-444444444444", CollectiveID: "c-uuid", AgentID: vUUID,
		CallerPartner: "33333333-3333-3333-3333-333333333333", OwnerPartner: vCaller, EngagementLevel: "assistant",
	}}
	sweep := func(fp *fakePendingStore) error {
		return (&ApprovalSweepWorker{srv: approvalServer(fp)}).Work(context.Background(), nil)
	}

	t.Run("records the run as cancelled for its caller", func(t *testing.T) {
		fp := &fakePendingStore{lost: lost, recordN: 1}
		if err := sweep(fp); err != nil {
			t.Fatal(err)
		}
		var event struct {
			Status          string         `json:"status"`
			CallerPartner   string         `json:"caller_partner"`
			ResponsePayload map[string]any `json:"response_payload"`
		}
		if err := json.Unmarshal(fp.approvedPayload, &event); err != nil {
			t.Fatal(err)
		}
		if event.Status != statusCancelled || event.CallerPartner != lost[0].CallerPartner ||
			event.ResponsePayload["pending_id"] != lost[0].ID {
			t.Errorf("event = %+v", event)
		}
	})
	t.Run("a run recorded meanwhile is not an error", func(t *testing.T) {
		if err := sweep(&fakePendingStore{lost: lost}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("list failure is returned", func(t *testing.T) {
		if err := sweep(&fakePendingStore{lostErr: errTest}); !errors.Is(err, errTest) {
			t.Errorf("err = %v, want %v", err, errTest)
		}
	})
	t.Run("record failure is returned", func(t *testing.T) {
		if err := sweep(&fakePendingStore{lost: lost, recordErr: errTest}); !errors.Is(err, errTest) {
			t.Errorf("err = %v, want %v", err, errTest)
		}
	})
}
