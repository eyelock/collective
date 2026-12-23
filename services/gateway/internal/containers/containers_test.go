package containers

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

const (
	vCaller = "11111111-1111-1111-1111-111111111111"
	vSlug   = "c0"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func ctxReq(partnerID, collectiveSlug, id string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/v1/integrations/"+id+"/containers", nil)
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", "test-user")
	r = r.WithContext(ctx)
	r.SetPathValue("id", id)
	return r
}

// fakeResolver fakes collective.Resolver.
type fakeResolver struct {
	id string
}

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return f.id, nil }

// fakeIntegrations fakes IntegrationCredsResolver, narrowed to what
// HandleIntegrationContainers uses.
type fakeIntegrations struct {
	head      IntegrationHead
	found     bool
	headErr   error
	creds     map[string]string
	credsErr  error
	adapterOK bool
}

func (f fakeIntegrations) IntegrationHead(_ context.Context, _, _ string) (IntegrationHead, bool, error) {
	return f.head, f.found, f.headErr
}

func (f fakeIntegrations) GetPartnerIntegrationCreds(_ context.Context, _ string) (map[string]string, error) {
	return f.creds, f.credsErr
}

func (f fakeIntegrations) AdapterTypeForSpine(kind, _ string) (string, bool) {
	if f.adapterOK {
		return kind, true
	}
	return "", false
}

func TestHandleIntegrationContainers(t *testing.T) {
	t.Run("malformed id → 404", func(t *testing.T) {
		d := &Deps{Collectives: fakeResolver{id: "c-uuid"}, Logger: discardLogger()}
		rec := httptest.NewRecorder()
		d.HandleIntegrationContainers(rec, ctxReq(vCaller, vSlug, "not-a-uuid"))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("collective row browsable by any member", func(t *testing.T) {
		// Collective instances back the binding pickers — any member may
		// browse (names only, never creds). email has no containers, so
		// authz passing shows up as an empty 200.
		id := uuid.New().String()
		d := &Deps{
			Collectives: fakeResolver{id: "c-uuid"},
			Integrations: fakeIntegrations{
				found: true,
				head:  IntegrationHead{OwnerScope: "collective", Kind: "email"},
				creds: map[string]string{},
			},
			Logger: discardLogger(),
		}
		rec := httptest.NewRecorder()
		d.HandleIntegrationContainers(rec, ctxReq(vCaller, vSlug, id))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("foreign partner row is 404", func(t *testing.T) {
		id := uuid.New().String()
		d := &Deps{
			Collectives: fakeResolver{id: "c-uuid"},
			Integrations: fakeIntegrations{
				found: true,
				head:  IntegrationHead{OwnerScope: ownerScopePartner, PartnerID: "someone-else", Kind: "slack"},
			},
			Logger: discardLogger(),
		}
		rec := httptest.NewRecorder()
		d.HandleIntegrationContainers(rec, ctxReq(vCaller, vSlug, id))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("not found row is 404", func(t *testing.T) {
		id := uuid.New().String()
		d := &Deps{
			Collectives:  fakeResolver{id: "c-uuid"},
			Integrations: fakeIntegrations{found: false},
			Logger:       discardLogger(),
		}
		rec := httptest.NewRecorder()
		d.HandleIntegrationContainers(rec, ctxReq(vCaller, vSlug, id))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("integration lookup error is 500", func(t *testing.T) {
		id := uuid.New().String()
		d := &Deps{
			Collectives:  fakeResolver{id: "c-uuid"},
			Integrations: fakeIntegrations{headErr: errors.New("db unavailable")},
			Logger:       discardLogger(),
		}
		rec := httptest.NewRecorder()
		d.HandleIntegrationContainers(rec, ctxReq(vCaller, vSlug, id))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("creds load error is 500", func(t *testing.T) {
		id := uuid.New().String()
		d := &Deps{
			Collectives: fakeResolver{id: "c-uuid"},
			Integrations: fakeIntegrations{
				found:    true,
				head:     IntegrationHead{OwnerScope: "collective", Kind: "email"},
				credsErr: errors.New("decrypt failed"),
			},
			Logger: discardLogger(),
		}
		rec := httptest.NewRecorder()
		d.HandleIntegrationContainers(rec, ctxReq(vCaller, vSlug, id))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("list containers error is 500", func(t *testing.T) {
		// Unsupported adapter kind (no spine mapping, so adapterType falls
		// back to head.Kind) → ListContainersForAdapter itself errors.
		id := uuid.New().String()
		d := &Deps{
			Collectives: fakeResolver{id: "c-uuid"},
			Integrations: fakeIntegrations{
				found: true,
				head:  IntegrationHead{OwnerScope: "collective", Kind: "teams"},
				creds: map[string]string{},
			},
			Logger: discardLogger(),
		}
		rec := httptest.NewRecorder()
		d.HandleIntegrationContainers(rec, ctxReq(vCaller, vSlug, id))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestListContainersForAdapter_Email_Empty(t *testing.T) {
	resp, err := ListContainersForAdapter(context.Background(), "email", nil, contract.ListContainersRequest{})
	if err != nil || len(resp.Containers) != 0 {
		t.Errorf("email: containers=%d err=%v", len(resp.Containers), err)
	}
}

func TestListContainersForAdapter_Unknown(t *testing.T) {
	_, err := ListContainersForAdapter(context.Background(), "teams", nil, contract.ListContainersRequest{})
	if err == nil {
		t.Error("expected error for unknown adapter")
	}
}

func TestListContainersForAdapter_Slack_NoToken(t *testing.T) {
	_, err := ListContainersForAdapter(context.Background(), "slack", map[string]string{}, contract.ListContainersRequest{})
	if err == nil {
		t.Error("expected error when bot_token absent")
	}
}

func TestListContainersForAdapter_GitHub_NoToken(t *testing.T) {
	_, err := ListContainersForAdapter(context.Background(), "github-issues", map[string]string{}, contract.ListContainersRequest{})
	if err == nil {
		t.Error("expected error when token absent")
	}
}

func TestListContainersForAdapter_DiscussionsRepoStage(t *testing.T) {
	// Two-stage discussions picker: until the filter names a repo, the
	// instance's own stored owner + token list the candidate repos — the
	// user never retypes what the instance already knows.
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/repos") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"full_name":"eyelock/c0-collective-ghAll01","name":"c0-collective-ghAll01"}]`))
	}))
	defer gh.Close()
	resp, err := ListContainersForAdapter(context.Background(), "github-discussions",
		map[string]string{"token": "ghp_x", "org": "eyelock", "api_base": gh.URL},
		contract.ListContainersRequest{CollectiveID: "c0", PageSize: 8})
	if err != nil {
		t.Fatalf("repo stage err = %v", err)
	}
	if len(resp.Containers) != 1 || resp.Containers[0].Ref != "eyelock/c0-collective-ghAll01" {
		t.Fatalf("containers = %+v, want the owner's repos", resp.Containers)
	}
	if resp.Containers[0].Adapter != "github-discussions" {
		t.Errorf("adapter = %q — repo-stage rows must carry the instance's adapter", resp.Containers[0].Adapter)
	}
}
