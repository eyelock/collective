package demand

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
	"time"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// ---- fakes ------------------------------------------------------------------

type capturedOutbox struct{ id, collectiveID, eventType string }

type fakeOutbox struct {
	err    error
	events []capturedOutbox
}

func (f *fakeOutbox) InsertOutbox(_ context.Context, id, collectiveID, eventType string, _ []byte) error {
	if f.err != nil {
		return f.err
	}
	f.events = append(f.events, capturedOutbox{id, collectiveID, eventType})
	return nil
}

type fakeStore struct {
	gaps     []Gap
	err      error
	gotSince time.Time
	gotLimit int

	// suggestions path
	suggestions []Gap
	suggestErr  error
	gotMinOcc   int
	gotPartner  string

	// agent-match path (FR25 recommend-existing)
	matches          map[string][]AgentMatch
	matchErr         error
	gotMatchPatterns []string
}

func (f *fakeStore) ReportGaps(_ context.Context, _ string, since time.Time, limit int) ([]Gap, error) {
	f.gotSince = since
	f.gotLimit = limit
	return f.gaps, f.err
}

func (f *fakeStore) SuggestionsFor(_ context.Context, _, partnerID string, minOccurrences, limit int) ([]Gap, error) {
	f.gotPartner = partnerID
	f.gotMinOcc = minOccurrences
	f.gotLimit = limit
	return f.suggestions, f.suggestErr
}

func (f *fakeStore) MatchingUnusedAgents(_ context.Context, _, _, pattern string, _ int) ([]AgentMatch, error) {
	f.gotMatchPatterns = append(f.gotMatchPatterns, pattern)
	return f.matches[pattern], f.matchErr
}

type happyResolver struct{}

func (happyResolver) Resolve(_ context.Context, _ string) (string, error) { return "c-uuid", nil }

type fakeResolver struct{ err error }

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return "", f.err }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

const vCaller = "11111111-1111-1111-1111-111111111111"
const vSlug = "c0"

func testDeps(store Store, ob outboxWriter) *Deps {
	return &Deps{Logger: discardLogger(), Collectives: happyResolver{}, Store: store, Outbox: ob}
}

// outboxWriter mirrors outbox.Store's one method — kept local so this test
// file doesn't need to import internal/outbox just for the fake.
type outboxWriter interface {
	InsertOutbox(ctx context.Context, id, collectiveID, eventType string, payloadJSON []byte) error
}

func ctxReq(method, target, body, partnerID, collectiveSlug string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	return r.WithContext(authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", ""))
}

// ---- HandleDemandSignal -------------------------------------------------------

func demandSignal(d *Deps, partnerID, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	d.HandleDemandSignal(rec, ctxReq(http.MethodPost, "/v1/demand/signals", body, partnerID, vSlug))
	return rec
}

func TestHandleDemandSignal_GuardBranches(t *testing.T) {
	valid := `{"query_text":"legal advice on tax","signal_type":"probe-all-declined","candidate_count":2}`

	t.Run("no caller identity → 500", func(t *testing.T) {
		rec := demandSignal(testDeps(&fakeStore{}, &fakeOutbox{}), "", valid)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("caller id not a UUID → 400", func(t *testing.T) {
		rec := demandSignal(testDeps(&fakeStore{}, &fakeOutbox{}), "not-a-uuid", valid)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		d := testDeps(&fakeStore{}, &fakeOutbox{})
		d.Collectives = fakeResolver{err: errors.New("x")}
		rec := demandSignal(d, vCaller, valid)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid JSON body → 400", func(t *testing.T) {
		rec := demandSignal(testDeps(&fakeStore{}, &fakeOutbox{}), vCaller, "{bad")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("empty query_text → 400", func(t *testing.T) {
		rec := demandSignal(testDeps(&fakeStore{}, &fakeOutbox{}), vCaller, `{"query_text":"  ","signal_type":"discover-empty"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("unknown signal_type → 400", func(t *testing.T) {
		rec := demandSignal(testDeps(&fakeStore{}, &fakeOutbox{}), vCaller, `{"query_text":"x","signal_type":"made-up"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("outbox failure → 500", func(t *testing.T) {
		rec := demandSignal(testDeps(&fakeStore{}, &fakeOutbox{err: errors.New("db down")}), vCaller, valid)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

func TestHandleDemandSignal_EmitsDemandUnmatched(t *testing.T) {
	ob := &fakeOutbox{}
	rec := demandSignal(testDeps(&fakeStore{}, ob), vCaller, `{"query_text":"legal advice","signal_type":"discover-empty","candidate_count":0}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(ob.events) != 1 {
		t.Fatalf("expected exactly 1 outbox event, got %d", len(ob.events))
	}
	if got := ob.events[0].eventType; got != "demand.unmatched" {
		t.Errorf("event type = %q, want demand.unmatched", got)
	}
	// The collective comes from the resolver (verified context), not the body.
	if ob.events[0].collectiveID != "c-uuid" {
		t.Errorf("collectiveID = %q, want c-uuid", ob.events[0].collectiveID)
	}
}

// ---- HandleDemandReport -------------------------------------------------------

func demandReport(d *Deps, partnerID, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	d.HandleDemandReport(rec, ctxReq(http.MethodGet, target, "", partnerID, vSlug))
	return rec
}

func TestHandleDemandReport_HappyPath(t *testing.T) {
	ds := &fakeStore{gaps: []Gap{
		{Query: "legal advice", SampleQuery: "Legal advice please", Total: 3, ProbeAllDeclined: 2, DiscoverEmpty: 1, Score: 5},
	}}
	rec := demandReport(testDeps(ds, &fakeOutbox{}), vCaller, "/v1/demand/report")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp ReportResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.CollectiveScope {
		t.Error("expected collective_scope=true")
	}
	if resp.DistinctGaps != 1 || len(resp.Gaps) != 1 {
		t.Fatalf("distinct_gaps=%d gaps=%d", resp.DistinctGaps, len(resp.Gaps))
	}
	if resp.Gaps[0].Score != 5 {
		t.Errorf("score = %d, want 5", resp.Gaps[0].Score)
	}
	// Default limit is 20 when unspecified.
	if ds.gotLimit != 20 {
		t.Errorf("limit = %d, want default 20", ds.gotLimit)
	}
}

func TestHandleDemandReport_QueryParams(t *testing.T) {
	t.Run("since + limit are parsed and passed to the store", func(t *testing.T) {
		ds := &fakeStore{}
		rec := demandReport(testDeps(ds, &fakeOutbox{}), vCaller, "/v1/demand/report?since=2026-05-01&limit=5")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		want, _ := time.Parse("2006-01-02", "2026-05-01")
		if !ds.gotSince.Equal(want) {
			t.Errorf("since = %v, want %v", ds.gotSince, want)
		}
		if ds.gotLimit != 5 {
			t.Errorf("limit = %d, want 5", ds.gotLimit)
		}
	})
	t.Run("bad since → 400", func(t *testing.T) {
		rec := demandReport(testDeps(&fakeStore{}, &fakeOutbox{}), vCaller, "/v1/demand/report?since=not-a-date")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("out-of-range limit falls back to default 20", func(t *testing.T) {
		ds := &fakeStore{}
		demandReport(testDeps(ds, &fakeOutbox{}), vCaller, "/v1/demand/report?limit=99999")
		if ds.gotLimit != 20 {
			t.Errorf("limit = %d, want clamped to default 20", ds.gotLimit)
		}
	})
}

func TestHandleDemandReport_Errors(t *testing.T) {
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		d := testDeps(&fakeStore{}, &fakeOutbox{})
		d.Collectives = fakeResolver{err: errors.New("x")}
		if rec := demandReport(d, vCaller, "/v1/demand/report"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		ds := &fakeStore{err: errors.New("db down")}
		if rec := demandReport(testDeps(ds, &fakeOutbox{}), vCaller, "/v1/demand/report"); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// ---- HandleSuggestions --------------------------------------------------------

func suggestions(d *Deps, partnerID, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	d.HandleSuggestions(rec, ctxReq(http.MethodGet, target, "", partnerID, vSlug))
	return rec
}

func TestHandleSuggestions_HappyPath(t *testing.T) {
	ds := &fakeStore{suggestions: []Gap{
		{Query: "tax filing help", SampleQuery: "Tax filing help", Total: 4, ProbeAllDeclined: 3, DiscoverEmpty: 1, Score: 7, LastSeen: "2026-05-24T10:00:00Z"},
		{Query: "weather forecast", SampleQuery: "weather forecast", Total: 2, ProbeAllDeclined: 0, DiscoverEmpty: 2, Score: 2},
	}}
	rec := suggestions(testDeps(ds, &fakeOutbox{}), vCaller, "/v1/suggestions")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp SuggestionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Caller != vCaller {
		t.Errorf("caller = %q, want %q", resp.Caller, vCaller)
	}
	// Scoped to the caller; default recurrence floor is 2.
	if ds.gotPartner != vCaller || ds.gotMinOcc != 2 || ds.gotLimit != 10 {
		t.Errorf("store args: partner=%q min=%d limit=%d", ds.gotPartner, ds.gotMinOcc, ds.gotLimit)
	}
	if len(resp.Suggestions) != 2 {
		t.Fatalf("suggestions = %d, want 2", len(resp.Suggestions))
	}
	// Strong signal (probe-all-declined) gets the firmer "no agent could handle it" wording.
	if !strings.Contains(resp.Suggestions[0].Prompt, "no agent could handle it") {
		t.Errorf("strong prompt = %q", resp.Suggestions[0].Prompt)
	}
	// Weak-only signal gets the softer "no match" wording.
	if !strings.Contains(resp.Suggestions[1].Prompt, "no match") {
		t.Errorf("weak prompt = %q", resp.Suggestions[1].Prompt)
	}
	if resp.Suggestions[0].Action != "build_or_request" {
		t.Errorf("action = %q", resp.Suggestions[0].Action)
	}
}

func TestHandleSuggestions_RecommendsExistingAgents(t *testing.T) {
	ds := &fakeStore{
		suggestions: []Gap{
			{Query: "programming joke", SampleQuery: "programming joke", Total: 3, ProbeAllDeclined: 3, Score: 6},
		},
		matches: map[string][]AgentMatch{
			"programming joke": {{AgentID: "a1", Name: "tell-me-a-joke", Description: "Returns a programming joke."}},
		},
	}
	rec := suggestions(testDeps(ds, &fakeOutbox{}), vCaller, "/v1/suggestions")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp SuggestionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	s := resp.Suggestions[0]
	// When an existing unused agent matches, the prompt flips to "try X" even
	// though the signal was probe-all-declined.
	if s.Action != "try_agent" {
		t.Errorf("action = %q, want try_agent", s.Action)
	}
	if len(s.MatchingAgents) != 1 || s.MatchingAgents[0].Name != "tell-me-a-joke" {
		t.Errorf("matching_agents = %+v", s.MatchingAgents)
	}
	if !strings.Contains(s.Prompt, "tell-me-a-joke") {
		t.Errorf("prompt should name the agent: %q", s.Prompt)
	}
	// The pattern (not the sample) is what's matched against agents.
	if len(ds.gotMatchPatterns) != 1 || ds.gotMatchPatterns[0] != "programming joke" {
		t.Errorf("match patterns = %v", ds.gotMatchPatterns)
	}
}

func TestHandleSuggestions_AgentMatchErrorIsBestEffort(t *testing.T) {
	// A MatchingUnusedAgents failure must not fail the request — the suggestion
	// still comes back, just without recommendations (build_or_request).
	ds := &fakeStore{
		suggestions: []Gap{{Query: "legal advice", SampleQuery: "legal advice", Total: 2, ProbeAllDeclined: 2}},
		matchErr:    errors.New("agents query failed"),
	}
	rec := suggestions(testDeps(ds, &fakeOutbox{}), vCaller, "/v1/suggestions")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp SuggestionsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if len(resp.Suggestions) != 1 || resp.Suggestions[0].Action != "build_or_request" {
		t.Errorf("expected a build_or_request suggestion despite match error, got %+v", resp.Suggestions)
	}
}

func TestHandleSuggestions_QueryParams(t *testing.T) {
	ds := &fakeStore{}
	suggestions(testDeps(ds, &fakeOutbox{}), vCaller, "/v1/suggestions?min=5&limit=3")
	if ds.gotMinOcc != 5 || ds.gotLimit != 3 {
		t.Errorf("min=%d limit=%d, want 5/3", ds.gotMinOcc, ds.gotLimit)
	}
}

func TestHandleSuggestions_EmptyIsArrayNotNull(t *testing.T) {
	rec := suggestions(testDeps(&fakeStore{}, &fakeOutbox{}), vCaller, "/v1/suggestions")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	// suggestions must serialize as [] not null so clients can iterate safely.
	if !strings.Contains(rec.Body.String(), `"suggestions":[]`) {
		t.Errorf("expected empty array, got %s", rec.Body.String())
	}
}

func TestHandleSuggestions_Errors(t *testing.T) {
	t.Run("no caller → 500", func(t *testing.T) {
		if rec := suggestions(testDeps(&fakeStore{}, &fakeOutbox{}), "", "/v1/suggestions"); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("caller not a UUID → 400", func(t *testing.T) {
		if rec := suggestions(testDeps(&fakeStore{}, &fakeOutbox{}), "nope", "/v1/suggestions"); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		ds := &fakeStore{suggestErr: errors.New("db down")}
		if rec := suggestions(testDeps(ds, &fakeOutbox{}), vCaller, "/v1/suggestions"); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}
