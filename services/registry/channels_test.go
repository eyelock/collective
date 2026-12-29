package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// --- fake channelStore ------------------------------------------------------

type fakeChannelStore struct {
	createRouteID  string
	createRouteErr error
	routes         []DeliveryRoute
	routesErr      error
	setAffected    int64
	setErr         error
	delAffected    int64
	delErr         error
	routeAdapter   string
	routeEnabled   bool
	routeCarrier   bool
	loadErr        error
	notifID        string
	insertErr      error

	carriers       []Carrier
	carriersErr    error
	carrierOK      bool
	carrierErr     error
	createIdentity string
	createIDErr    error
	// createdIntegration is what the last CreateIdentity was given.
	createdIntegration string
	identities         []IdentityLink
	identitiesErr      error
	delIDAffected      int64
	delIDErr           error
	collectiveRtes     []CollectiveRoute
	collectiveErr      error
	held               []HeldHandle
	heldErr            error
	released           []ReleasedHandle
	releasedErr        error
	releaseErr         error
	// releasedBy is "id collective admin" of each ReleaseHandle call.
	releasedBy []string
}

func (f *fakeChannelStore) ListHeldHandles(_ context.Context, _ string) ([]HeldHandle, error) {
	return f.held, f.heldErr
}
func (f *fakeChannelStore) ListReleasedHandles(_ context.Context, _ string) ([]ReleasedHandle, error) {
	return f.released, f.releasedErr
}
func (f *fakeChannelStore) ReleaseHandle(_ context.Context, id, cid, admin string) error {
	f.releasedBy = append(f.releasedBy, id+" "+cid+" "+admin)
	return f.releaseErr
}

func (f *fakeChannelStore) CreateRoute(_ context.Context, _, _, _, _, _ string) (string, error) {
	return f.createRouteID, f.createRouteErr
}
func (f *fakeChannelStore) ListRoutes(_ context.Context, _, _ string) ([]DeliveryRoute, error) {
	return f.routes, f.routesErr
}
func (f *fakeChannelStore) SetRouteEnabled(_ context.Context, _, _, _ string, _ bool) (int64, error) {
	return f.setAffected, f.setErr
}
func (f *fakeChannelStore) DeleteRoute(_ context.Context, _, _, _ string) (int64, error) {
	return f.delAffected, f.delErr
}
func (f *fakeChannelStore) LoadOwnedRoute(_ context.Context, _, _, _ string) (string, string, bool, bool, error) {
	return f.routeAdapter, "addr", f.routeEnabled, f.routeCarrier, f.loadErr
}
func (f *fakeChannelStore) InsertTestNotification(_ context.Context, _, _, _ string) (string, error) {
	return f.notifID, f.insertErr
}
func (f *fakeChannelStore) ListCarriers(_ context.Context, _, _, _ string) ([]Carrier, error) {
	return f.carriers, f.carriersErr
}
func (f *fakeChannelStore) CarrierValid(_ context.Context, _, _, _, _ string) (bool, error) {
	return f.carrierOK, f.carrierErr
}
func (f *fakeChannelStore) CreateIdentity(_ context.Context, _, _, _, _, integrationID string) (string, error) {
	f.createdIntegration = integrationID
	return f.createIdentity, f.createIDErr
}
func (f *fakeChannelStore) ListIdentities(_ context.Context, _, _ string) ([]IdentityLink, error) {
	return f.identities, f.identitiesErr
}
func (f *fakeChannelStore) DeleteIdentity(_ context.Context, _, _, _ string) (int64, error) {
	return f.delIDAffected, f.delIDErr
}
func (f *fakeChannelStore) ListCollectiveRoutes(_ context.Context, _ string) ([]CollectiveRoute, error) {
	return f.collectiveRtes, f.collectiveErr
}

func channelServer(ch channelStore, ws workspaceStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		workspaces:  ws,
		channels:    ch,
	}
}

// ownerWS resolves the username to the standard caller (ownership passes).
func ownerWS() *fakeWorkspaceStore { return &fakeWorkspaceStore{partnerID: vCaller} }

// --- handleCreateRoute ------------------------------------------------------

func TestHandleCreateRoute(t *testing.T) {
	uPath := map[string]string{"username": "me"}
	good := `{"adapter":"email","carrier_id":"i1","address":"me@x.io"}`

	t.Run("partner not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, &fakeWorkspaceStore{partnerErr: pgx.ErrNoRows}).handleCreateRoute(rec, req(http.MethodPost, q, good, uPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("not yours → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, &fakeWorkspaceStore{partnerID: "someone-else"}).handleCreateRoute(rec, req(http.MethodPost, q, good, uPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, ownerWS()).handleCreateRoute(rec, req(http.MethodPost, q, "{bad", uPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing fields → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, ownerWS()).handleCreateRoute(rec, req(http.MethodPost, q, `{"adapter":"email"}`, uPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("carrier not valid → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carrierOK: false}, ownerWS()).handleCreateRoute(rec, req(http.MethodPost, q, good, uPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carrierOK: true, createRouteErr: errors.New("boom")}, ownerWS()).handleCreateRoute(rec, req(http.MethodPost, q, good, uPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carrierOK: true, createRouteID: "r1"}, ownerWS()).handleCreateRoute(rec, req(http.MethodPost, q, good, uPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestHandleListRoutesAndCarriers(t *testing.T) {
	uPath := map[string]string{"username": "me"}

	t.Run("list not yours → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, &fakeWorkspaceStore{partnerID: "other"}).handleListRoutes(rec, req(http.MethodGet, q, "", uPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("list success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{routes: []DeliveryRoute{{ID: "r1"}}}, ownerWS()).handleListRoutes(rec, req(http.MethodGet, q, "", uPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("carriers missing adapter → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, ownerWS()).handleListCarriers(rec, req(http.MethodGet, q, "", uPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("carriers success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carriers: []Carrier{{ID: "i1", Name: "Mailer"}}}, ownerWS()).handleListCarriers(rec, req(http.MethodGet, q+"&adapter=email", "", uPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestHandlePatchAndDeleteRoute(t *testing.T) {
	idPath := map[string]string{"id": "r1"}

	t.Run("patch missing enabled → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, ownerWS()).handlePatchRoute(rec, req(http.MethodPatch, q, `{}`, idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("patch not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{setAffected: 0}, ownerWS()).handlePatchRoute(rec, req(http.MethodPatch, q, `{"enabled":true}`, idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("patch success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{setAffected: 1}, ownerWS()).handlePatchRoute(rec, req(http.MethodPatch, q, `{"enabled":false}`, idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("delete not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{delAffected: 0}, ownerWS()).handleDeleteRoute(rec, req(http.MethodDelete, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("delete success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{delAffected: 1}, ownerWS()).handleDeleteRoute(rec, req(http.MethodDelete, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestHandleTestRoute(t *testing.T) {
	idPath := map[string]string{"id": "r1"}

	t.Run("route not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{loadErr: pgx.ErrNoRows}, ownerWS()).handleTestRoute(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("disabled → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{routeAdapter: "email", routeEnabled: false}, ownerWS()).handleTestRoute(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("no carrier → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{routeAdapter: "email", routeEnabled: true, routeCarrier: false}, ownerWS()).handleTestRoute(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{routeAdapter: "email", routeEnabled: true, routeCarrier: true, notifID: "n1"}, ownerWS()).handleTestRoute(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// TestChannelHandlerErrorBranches covers the 403 ownership and 500 store-error
// arms across the route/carrier/identity handlers.
func TestChannelHandlerErrorBranches(t *testing.T) {
	uPath := map[string]string{"username": "me"}
	idPath := map[string]string{"id": "x1"}
	notMine := func() *fakeWorkspaceStore { return &fakeWorkspaceStore{partnerID: "other"} }

	t.Run("create route carrier-check error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carrierErr: errors.New("db")}, ownerWS()).handleCreateRoute(rec,
			req(http.MethodPost, q, `{"adapter":"email","carrier_id":"i1","address":"a@b"}`, uPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
	t.Run("list routes store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{routesErr: errors.New("db")}, ownerWS()).handleListRoutes(rec, req(http.MethodGet, q, "", uPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
	t.Run("carriers not yours → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, notMine()).handleListCarriers(rec, req(http.MethodGet, q+"&adapter=email", "", uPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
	})
	t.Run("carriers store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carriersErr: errors.New("db")}, ownerWS()).handleListCarriers(rec, req(http.MethodGet, q+"&adapter=email", "", uPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
	t.Run("identity create not yours → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, notMine()).handleCreateIdentity(rec, req(http.MethodPost, q, `{"adapter":"slack","address":"U1"}`, uPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
	})
	t.Run("identity create store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carrierOK: true, createIDErr: errors.New("db")}, ownerWS()).handleCreateIdentity(rec, req(http.MethodPost, q, `{"adapter":"slack","address":"U1","integration_id":"i1"}`, uPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
	t.Run("identity list store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{identitiesErr: errors.New("db")}, ownerWS()).handleListIdentities(rec, req(http.MethodGet, q, "", uPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
	t.Run("identity delete store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{delIDErr: errors.New("db")}, ownerWS()).handleDeleteIdentity(rec, req(http.MethodDelete, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
	t.Run("route delete store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{delErr: errors.New("db")}, ownerWS()).handleDeleteRoute(rec, req(http.MethodDelete, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
	t.Run("route patch store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{setErr: errors.New("db")}, ownerWS()).handlePatchRoute(rec, req(http.MethodPatch, q, `{"enabled":true}`, idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
}

func TestHandleIdentityLinks(t *testing.T) {
	uPath := map[string]string{"username": "me"}
	idPath := map[string]string{"id": "id1"}
	good := `{"adapter":"slack","address":"U123","integration_id":"i1"}`

	t.Run("create missing fields → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, ownerWS()).handleCreateIdentity(rec, req(http.MethodPost, q, `{"adapter":"slack"}`, uPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	for _, adapter := range []string{"slack", "github", "jira"} {
		t.Run("create a "+adapter+" link without an integration → 400", func(t *testing.T) {
			rec := httptest.NewRecorder()
			channelServer(&fakeChannelStore{createIdentity: "id1"}, ownerWS()).handleCreateIdentity(rec, req(http.MethodPost, q, `{"adapter":"`+adapter+`","address":"a1"}`, uPath))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "name the "+adapter+" integration") {
				t.Fatalf("status = %d body = %s, want 400 naming the integration", rec.Code, rec.Body)
			}
		})
	}
	t.Run("create an email link with no integration → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		st := &fakeChannelStore{createIdentity: "id1"}
		channelServer(st, ownerWS()).handleCreateIdentity(rec, req(http.MethodPost, q, `{"adapter":"email","address":"me@x.io"}`, uPath))
		if rec.Code != http.StatusOK || st.createdIntegration != "" {
			t.Fatalf("status = %d integration = %q, want 200 and none", rec.Code, st.createdIntegration)
		}
	})
	t.Run("an integration sent with an email link is not stored", func(t *testing.T) {
		rec := httptest.NewRecorder()
		st := &fakeChannelStore{createIdentity: "id1"}
		channelServer(st, ownerWS()).handleCreateIdentity(rec, req(http.MethodPost, q, `{"adapter":"email","address":"me@x.io","integration_id":"i1"}`, uPath))
		if rec.Code != http.StatusOK || st.createdIntegration != "" {
			t.Fatalf("status = %d integration = %q, want 200 and none", rec.Code, st.createdIntegration)
		}
	})
	t.Run("create with an unknown adapter → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{}, ownerWS()).handleCreateIdentity(rec, req(http.MethodPost, q, `{"adapter":"irc","address":"a1"}`, uPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("create with an unknown integration → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carrierOK: false}, ownerWS()).handleCreateIdentity(rec, req(http.MethodPost, q, good, uPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (integration not valid for adapter)", rec.Code)
		}
	})
	t.Run("create store failure → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carrierOK: true, createIDErr: errors.New("boom")}, ownerWS()).handleCreateIdentity(rec, req(http.MethodPost, q, good, uPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("create success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{carrierOK: true, createIdentity: "id1"}, ownerWS()).handleCreateIdentity(rec, req(http.MethodPost, q, good, uPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("list success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{identities: []IdentityLink{{ID: "id1"}}}, ownerWS()).handleListIdentities(rec, req(http.MethodGet, q, "", uPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("delete not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{delIDAffected: 0}, ownerWS()).handleDeleteIdentity(rec, req(http.MethodDelete, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("delete success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		channelServer(&fakeChannelStore{delIDAffected: 1}, ownerWS()).handleDeleteIdentity(rec, req(http.MethodDelete, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}
