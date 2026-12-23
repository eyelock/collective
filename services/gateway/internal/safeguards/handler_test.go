package safeguards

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

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Shared test scaffolding, duplicated rather than imported from package
// main's seam_test.go (this package can't import package main) — same
// pattern as every other domain move in this ADR.

const (
	vCaller   = "11111111-1111-1111-1111-111111111111"
	vSlug     = "c0"
	vUUID     = "22222222-2222-2222-2222-222222222222"
	vUsername = "test-user"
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

// fakeAccessResolver fakes AccessResolver — mirrors package main's
// fakeAccessResolver (interact_test.go), narrowed to this package's Agent shape.
type fakeAccessResolver struct {
	agent   Agent
	allowed bool
	err     error
}

func (f fakeAccessResolver) ResolveAccess(_ context.Context, _, _, _ string) (Agent, bool, error) {
	if f.err != nil {
		return Agent{}, false, f.err
	}
	return f.agent, f.allowed, nil
}

func safeguardsPreview(d *Deps, partnerID, agentID string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	d.HandleAgentSafeguards(rec, ctxReq(http.MethodGet, "/v1/agents/x/safeguards", "", partnerID, vSlug, map[string]string{"id": agentID}))
	return rec
}

func TestHandleAgentSafeguards(t *testing.T) {
	t.Run("no caller identity → 500", func(t *testing.T) {
		d := &Deps{Registry: fakeAccessResolver{}, Logger: discardLogger()}
		if rec := safeguardsPreview(d, "", vUUID); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("agent_id not a UUID → 400", func(t *testing.T) {
		d := &Deps{Registry: fakeAccessResolver{}, Logger: discardLogger()}
		if rec := safeguardsPreview(d, vCaller, "nope"); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("agent not found → 404", func(t *testing.T) {
		d := &Deps{Registry: fakeAccessResolver{err: ErrAgentNotFound}, Logger: discardLogger()}
		if rec := safeguardsPreview(d, vCaller, vUUID); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("registry unreachable → 502", func(t *testing.T) {
		d := &Deps{Registry: fakeAccessResolver{err: errors.New("connection refused")}, Logger: discardLogger()}
		if rec := safeguardsPreview(d, vCaller, vUUID); rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
	})

	t.Run("access denied → 404 (NFR10 silent denial, not 403)", func(t *testing.T) {
		d := &Deps{Registry: fakeAccessResolver{agent: Agent{ID: vUUID, Name: "secret-agent"}, allowed: false}, Logger: discardLogger()}
		rec := safeguardsPreview(d, vCaller, vUUID)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (denial must be indistinguishable from absence)", rec.Code)
		}
	})

	t.Run("allowed → 200 with the same envelope ApplySafeguards produces", func(t *testing.T) {
		agent := Agent{ID: vUUID, Name: "tell-me-a-joke", OwnerPartner: vCaller, OwnerUsername: "kai"}
		d := &Deps{Registry: fakeAccessResolver{agent: agent, allowed: true}, Logger: discardLogger()}
		rec := safeguardsPreview(d, vCaller, vUUID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got apitypes.Safeguards
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		want := ApplySafeguards(agent)
		if got != want {
			t.Errorf("preview envelope drifted from ApplySafeguards:\n got=%+v\nwant=%+v", got, want)
		}
		// Spot-check the four pieces are populated (the contract the web renders).
		if got.AIDeclaration == "" || got.GuidanceDisclaimer == "" ||
			got.SourceAttribution.Agent == "" || got.EscalationPath.Method == "" {
			t.Errorf("safeguards missing a piece: %+v", got)
		}
	})
}
