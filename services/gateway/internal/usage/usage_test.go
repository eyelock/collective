package usage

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

// --- fakes -------------------------------------------------------------------

type gatherCall struct{ cid, partnerID string }

type fakeGatherer struct {
	calls []gatherCall
	err   error
}

func (f *fakeGatherer) GatherUsage(_ context.Context, cid, partnerID string) (json.RawMessage, error) {
	f.calls = append(f.calls, gatherCall{cid, partnerID})
	if f.err != nil {
		return nil, f.err
	}
	return json.RawMessage(`{"daily":[]}`), nil
}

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

type happyResolver struct{}

func (happyResolver) Resolve(_ context.Context, _ string) (string, error) { return "c-uuid", nil }

type fakeResolver struct{ err error }

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return "", f.err }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

const vCaller = "11111111-1111-1111-1111-111111111111"
const vSlug = "c0"
const otherParty = "99999999-9999-9999-9999-999999999999"

func ctxReq(method, target, body, partnerID, collectiveSlug string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	return r.WithContext(authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", ""))
}

func testDeps(g Gatherer, ob *fakeOutbox, res interface {
	Resolve(context.Context, string) (string, error)
}) *Deps {
	return &Deps{Gatherer: g, Outbox: ob, Collectives: res, Logger: discardLogger()}
}

// --- HandleMyUsage (#573) ----------------------------------------------------

func TestHandleMyUsage(t *testing.T) {
	t.Run("no caller identity → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeGatherer{}, &fakeOutbox{}, happyResolver{}).
			HandleMyUsage(rec, ctxReq(http.MethodGet, "/v1/me/usage", "", "", vSlug))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("collective resolve fails → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeGatherer{}, &fakeOutbox{}, fakeResolver{err: errors.New("x")}).
			HandleMyUsage(rec, ctxReq(http.MethodGet, "/v1/me/usage", "", vCaller, vSlug))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeGatherer{err: errors.New("boom")}, &fakeOutbox{}, happyResolver{}).
			HandleMyUsage(rec, ctxReq(http.MethodGet, "/v1/me/usage", "", vCaller, vSlug))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("happy path returns the gathered usage, scoped to the caller's own id", func(t *testing.T) {
		g := &fakeGatherer{}
		rec := httptest.NewRecorder()
		testDeps(g, &fakeOutbox{}, happyResolver{}).
			HandleMyUsage(rec, ctxReq(http.MethodGet, "/v1/me/usage", "", vCaller, vSlug))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if len(g.calls) != 1 {
			t.Fatalf("calls = %d, want 1", len(g.calls))
		}
		call := g.calls[0]
		if call.cid != "c-uuid" || call.partnerID != vCaller {
			t.Fatalf("unexpected gather call: %+v", call)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
	})

	t.Run("never accepts a client-supplied partner filter — always the caller's own id", func(t *testing.T) {
		g := &fakeGatherer{}
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodGet, "/v1/me/usage?partner="+otherParty, "", vCaller, vSlug)
		testDeps(g, &fakeOutbox{}, happyResolver{}).HandleMyUsage(rec, req)
		if len(g.calls) != 1 || g.calls[0].partnerID != vCaller {
			t.Fatalf("expected gather scoped to caller %s, got %+v", vCaller, g.calls)
		}
	})
}

// --- HandleLLMUsageReport -----------------------------------------------------

func llmUsageReport(d *Deps, partnerID, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	d.HandleLLMUsageReport(rec, ctxReq(http.MethodPost, "/v1/llm/usage", body, partnerID, vSlug))
	return rec
}

func TestHandleLLMUsageReport_GuardBranches(t *testing.T) {
	valid := `{"vendor":"anthropic","model":"claude-sonnet-4-6","input_tokens":1000,"output_tokens":500}`

	t.Run("no caller identity → 500", func(t *testing.T) {
		rec := llmUsageReport(testDeps(&fakeGatherer{}, &fakeOutbox{}, happyResolver{}), "", valid)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("caller id not a UUID → 400", func(t *testing.T) {
		rec := llmUsageReport(testDeps(&fakeGatherer{}, &fakeOutbox{}, happyResolver{}), "not-a-uuid", valid)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		d := testDeps(&fakeGatherer{}, &fakeOutbox{}, fakeResolver{err: errors.New("x")})
		rec := llmUsageReport(d, vCaller, valid)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid JSON body → 400", func(t *testing.T) {
		rec := llmUsageReport(testDeps(&fakeGatherer{}, &fakeOutbox{}, happyResolver{}), vCaller, "{bad")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing vendor/model → 400", func(t *testing.T) {
		rec := llmUsageReport(testDeps(&fakeGatherer{}, &fakeOutbox{}, happyResolver{}), vCaller, `{"vendor":"  ","model":""}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("outbox failure → 500", func(t *testing.T) {
		rec := llmUsageReport(testDeps(&fakeGatherer{}, &fakeOutbox{err: errors.New("db down")}, happyResolver{}), vCaller, valid)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

func TestHandleLLMUsageReport_EmitsLLMUsage(t *testing.T) {
	ob := &fakeOutbox{}
	// A negative bucket exercises nonNegInt64's clamp branch; the collective is
	// taken from the verified resolver (c-uuid), not the body.
	rec := llmUsageReport(testDeps(&fakeGatherer{}, ob, happyResolver{}), vCaller,
		`{"vendor":"anthropic","model":"claude-sonnet-4-6","input_tokens":1000,"cache_read_tokens":2000,"output_tokens":500,"cache_write_tokens":-5}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(ob.events) != 1 {
		t.Fatalf("expected exactly 1 outbox event, got %d", len(ob.events))
	}
	if got := ob.events[0].eventType; got != "llm.usage" {
		t.Errorf("event type = %q, want llm.usage", got)
	}
	if ob.events[0].collectiveID != "c-uuid" {
		t.Errorf("collectiveID = %q, want c-uuid", ob.events[0].collectiveID)
	}
}
