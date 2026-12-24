package platformmodeladmin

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

// Shared test scaffolding, duplicated rather than imported from package
// main's seam_test.go — same pattern as every other domain move in this ADR.

const (
	vSlug     = "c0"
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

// fakeStore fakes the ADR-0150 platform-admin gate. IsPlatformModelAdmin
// ignores the account beyond emptiness and just returns allow — matching an
// account is the store's own concern (store_db_test.go), not the handlers'.
type fakeStore struct {
	allow   bool
	admins  []PlatformModelAdmin
	granted map[string]string // "collective_id/partner_id" -> granted_by
	revoked map[string]bool   // "collective_id/partner_id"

	// Error injection — nil unless a test exercises a store-failure branch.
	isAdminErr error
	listErr    error
	findErr    error
	grantErr   error
	revokeErr  error
}

func (f fakeStore) IsPlatformModelAdmin(_ context.Context, collectiveSlug, partnerID string) (bool, error) {
	if f.isAdminErr != nil {
		return false, f.isAdminErr
	}
	if collectiveSlug == "" || partnerID == "" {
		return false, nil
	}
	return f.allow, nil
}
func (f fakeStore) ListPlatformModelAdmins(_ context.Context) ([]PlatformModelAdmin, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.admins, nil
}

// FindAccount knows sam in the caller's collective and in "c1".
func (f fakeStore) FindAccount(_ context.Context, collectiveSlug, username string) (Account, bool, error) {
	if f.findErr != nil {
		return Account{}, false, f.findErr
	}
	if username != "sam" || (collectiveSlug != vSlug && collectiveSlug != "c1") {
		return Account{}, false, nil
	}
	return Account{CollectiveID: "id-" + collectiveSlug, Collective: collectiveSlug, PartnerID: "p-sam", Username: username}, true, nil
}
func (f fakeStore) GrantPlatformModelAdmin(_ context.Context, collectiveID, partnerID, grantedBy string) error {
	if f.grantErr != nil {
		return f.grantErr
	}
	if f.granted != nil {
		f.granted[collectiveID+"/"+partnerID] = grantedBy
	}
	return nil
}
func (f fakeStore) RevokePlatformModelAdmin(_ context.Context, collectiveID, partnerID string) error {
	if f.revokeErr != nil {
		return f.revokeErr
	}
	if len(f.admins) == 1 && f.admins[0].CollectiveID == collectiveID && f.admins[0].PartnerID == partnerID {
		return ErrLastActiveAdmin
	}
	if f.revoked != nil {
		f.revoked[collectiveID+"/"+partnerID] = true
	}
	return nil
}

// holder is a grant to username in the caller's collective.
func holder(username string) PlatformModelAdmin {
	return PlatformModelAdmin{Account: Account{CollectiveID: "id-c0", Collective: vSlug, PartnerID: "p-" + username, Username: username}}
}

func revokePaths(username string) map[string]string {
	return map[string]string{"collective_id": "id-c0", "partner_id": "p-" + username}
}

// fakeAuditStore records every RecordPlatformModelAudit call so a handler test
// can assert exactly one audit row was written, with the right actor/action.
type fakeAuditStore struct {
	entries *[]AuditEntry
	err     error
}

func (f fakeAuditStore) RecordPlatformModelAudit(_ context.Context, e AuditEntry) error {
	if f.err != nil {
		return f.err
	}
	if f.entries != nil {
		*f.entries = append(*f.entries, e)
	}
	return nil
}
func (f fakeAuditStore) ListPlatformModelAudit(_ context.Context, _ int) ([]AuditEntry, error) {
	if f.entries == nil {
		return nil, nil
	}
	return *f.entries, nil
}

func depsFor(store Store) *Deps {
	return &Deps{Admins: store, Logger: discardLogger()}
}

func auditingDepsFor(store Store, rec *[]AuditEntry) *Deps {
	return &Deps{Admins: store, Audit: fakeAuditStore{entries: rec}, Logger: discardLogger()}
}

func TestHandleListPlatformModelAdmins_ForbiddenForNonAdmin(t *testing.T) {
	d := depsFor(fakeStore{allow: false})
	rec := httptest.NewRecorder()
	d.HandleListPlatformModelAdmins(rec, ctxReq(http.MethodGet, "/v1/platform/model-admins", "", "p-uuid", vSlug, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestHandleListPlatformModelAdmins_OK(t *testing.T) {
	d := depsFor(fakeStore{allow: true, admins: []PlatformModelAdmin{
		{Account: holder("kai").Account, GrantedAt: time.Now()},
	}})
	rec := httptest.NewRecorder()
	d.HandleListPlatformModelAdmins(rec, ctxReq(http.MethodGet, "/v1/platform/model-admins", "", "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Admins []PlatformModelAdmin `json:"admins"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Admins) != 1 || out.Admins[0].Username != "kai" {
		t.Errorf("admins = %+v", out.Admins)
	}
}

func TestHandleGrantPlatformModelAdmin(t *testing.T) {
	t.Run("forbidden for non-admin", func(t *testing.T) {
		d := depsFor(fakeStore{allow: false})
		rec := httptest.NewRecorder()
		d.HandleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins", `{"username":"sam"}`, "p-uuid", vSlug, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("grants and records the granter", func(t *testing.T) {
		granted := map[string]string{}
		d := depsFor(fakeStore{allow: true, granted: granted})
		rec := httptest.NewRecorder()
		d.HandleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins", `{"username":"sam"}`, "p-uuid", vSlug, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
		if granted["id-c0/p-sam"] != vUsername {
			t.Errorf("granted = %v, want sam's account in the caller's collective, by %q", granted, vUsername)
		}
	})

	t.Run("rejects empty username", func(t *testing.T) {
		d := depsFor(fakeStore{allow: true})
		rec := httptest.NewRecorder()
		d.HandleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins", `{"username":"  "}`, "p-uuid", vSlug, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
}

func TestHandleRevokePlatformModelAdmin(t *testing.T) {
	t.Run("forbidden for non-admin", func(t *testing.T) {
		d := depsFor(fakeStore{allow: false})
		rec := httptest.NewRecorder()
		d.HandleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins/sam/revoke", "", "p-uuid", vSlug, revokePaths("sam")))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("revokes when more than one admin remains", func(t *testing.T) {
		revoked := map[string]bool{}
		store := fakeStore{allow: true, revoked: revoked, admins: []PlatformModelAdmin{
			holder("kai"), holder("sam"),
		}}
		d := depsFor(store)
		rec := httptest.NewRecorder()
		d.HandleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins/sam/revoke", "", "p-uuid", vSlug, revokePaths("sam")))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
		if !revoked["id-c0/p-sam"] {
			t.Error("sam was not recorded as revoked")
		}
	})

	t.Run("refuses to revoke the last admin", func(t *testing.T) {
		revoked := map[string]bool{}
		store := fakeStore{allow: true, revoked: revoked, admins: []PlatformModelAdmin{
			holder("kai"),
		}}
		d := depsFor(store)
		rec := httptest.NewRecorder()
		d.HandleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins/kai/revoke", "", "p-uuid", vSlug, revokePaths("kai")))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (last admin)", rec.Code)
		}
		if revoked["id-c0/p-kai"] {
			t.Error("kai should not have been revoked — they were the last admin")
		}
	})
}

func TestRequireAdmin_NilStoreIsInternalError(t *testing.T) {
	// An unconfigured Deps (no Admins store wired) must fail closed with a
	// 500, not panic or silently allow — this is the "gateway misconfigured"
	// branch, distinct from "caller isn't an admin".
	d := &Deps{Logger: discardLogger()}
	rec := httptest.NewRecorder()
	if d.RequireAdmin(rec, ctxReq(http.MethodGet, "/x", "", "p-uuid", vSlug, nil), "denied") {
		t.Error("RequireAdmin should deny when Admins store is nil")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestRequireAdmin_StoreErrorIsInternalError(t *testing.T) {
	// A failure in the underlying permission check (DB down, etc.) must
	// surface as a 500, not be treated as "not an admin" (403).
	d := depsFor(fakeStore{isAdminErr: errors.New("boom")})
	rec := httptest.NewRecorder()
	if d.RequireAdmin(rec, ctxReq(http.MethodGet, "/x", "", "p-uuid", vSlug, nil), "denied") {
		t.Error("RequireAdmin should deny when the store check errors")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleListPlatformModelAdmins_ListError(t *testing.T) {
	d := depsFor(fakeStore{allow: true, listErr: errors.New("boom")})
	rec := httptest.NewRecorder()
	d.HandleListPlatformModelAdmins(rec, ctxReq(http.MethodGet, "/v1/platform/model-admins", "", "p-uuid", vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleGrantPlatformModelAdmin_InvalidJSON(t *testing.T) {
	d := depsFor(fakeStore{allow: true})
	rec := httptest.NewRecorder()
	d.HandleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins", `not-json`, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleGrantPlatformModelAdmin_StoreError(t *testing.T) {
	d := depsFor(fakeStore{allow: true, grantErr: errors.New("boom")})
	rec := httptest.NewRecorder()
	d.HandleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins", `{"username":"sam"}`, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleRevokePlatformModelAdmin_EmptyUsername(t *testing.T) {
	d := depsFor(fakeStore{allow: true})
	rec := httptest.NewRecorder()
	d.HandleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins//revoke", "", "p-uuid", vSlug, map[string]string{"collective_id": "id-c0", "partner_id": "  "}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleRevokePlatformModelAdmin_ListError(t *testing.T) {
	d := depsFor(fakeStore{allow: true, listErr: errors.New("boom")})
	rec := httptest.NewRecorder()
	d.HandleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins/sam/revoke", "", "p-uuid", vSlug, revokePaths("sam")))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleRevokePlatformModelAdmin_StoreError(t *testing.T) {
	store := fakeStore{allow: true, revokeErr: errors.New("boom"), admins: []PlatformModelAdmin{
		holder("kai"), holder("sam"),
	}}
	d := depsFor(store)
	rec := httptest.NewRecorder()
	d.HandleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/v1/platform/model-admins/sam/revoke", "", "p-uuid", vSlug, revokePaths("sam")))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body=%s", rec.Code, rec.Body.String())
	}
}

func TestRequireAdmin_EmptyUsernameNeverMatches(t *testing.T) {
	// A request with no username claim (e.g. a call-token path) must never be
	// treated as a platform model admin, even if the fake would otherwise
	// "allow" — empty is never a wildcard (ADR-0150).
	d := depsFor(fakeStore{allow: true})
	r := httptest.NewRequest(http.MethodPost, "/v1/llm/models/x/retire", nil)
	rec := httptest.NewRecorder()
	if d.RequireAdmin(rec, r, "denied") {
		t.Error("RequireAdmin should deny a request with no username in context")
	}
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

func TestGrantPlatformModelAdmin_WritesAudit(t *testing.T) {
	var entries []AuditEntry
	d := auditingDepsFor(fakeStore{allow: true, granted: map[string]string{}}, &entries)
	rec := httptest.NewRecorder()
	d.HandleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", `{"username":"sam"}`, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(entries) != 1 || entries[0].Action != "grant_admin" || entries[0].Target != "sam" {
		t.Fatalf("audit entries = %+v, want one grant_admin for sam", entries)
	}
	if entries[0].Actor != vUsername {
		t.Errorf("actor = %q, want %q", entries[0].Actor, vUsername)
	}
}

func TestRevokePlatformModelAdmin_WritesAudit(t *testing.T) {
	var entries []AuditEntry
	store := fakeStore{allow: true, revoked: map[string]bool{}, admins: []PlatformModelAdmin{
		holder("kai"), holder("sam"),
	}}
	d := auditingDepsFor(store, &entries)
	rec := httptest.NewRecorder()
	d.HandleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "", "p-uuid", vSlug, revokePaths("sam")))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(entries) != 1 || entries[0].Action != "revoke_admin" || entries[0].Target != "sam" {
		t.Fatalf("audit entries = %+v, want one revoke_admin for sam", entries)
	}
}

func TestRevokeLastAdmin_WritesNoAudit(t *testing.T) {
	var entries []AuditEntry
	store := fakeStore{allow: true, revoked: map[string]bool{}, admins: []PlatformModelAdmin{holder("kai")}}
	d := auditingDepsFor(store, &entries)
	rec := httptest.NewRecorder()
	d.HandleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "", "p-uuid", vSlug, revokePaths("kai")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (last admin)", rec.Code)
	}
	if len(entries) != 0 {
		t.Fatalf("audit entries = %d, want 0 (revoke refused)", len(entries))
	}
}

func TestAuditModelAction_NilStoreIsNoOp(t *testing.T) {
	// A Deps with no audit store configured must not panic.
	d := &Deps{Logger: discardLogger()}
	d.AuditAction(context.Background(), "retire_model", "x", nil, nil)
}

func TestAuditModelAction_StoreErrorDoesNotPanic(t *testing.T) {
	// A store write failure is logged, never propagated — the mutation already
	// happened, so the request must not fail on an audit hiccup.
	var entries []AuditEntry
	d := &Deps{Logger: discardLogger(), Audit: fakeAuditStore{entries: &entries, err: errors.New("boom")}}
	d.AuditAction(context.Background(), "retire_model", "x", nil, map[string]any{"retired": true})
}

func TestAuditJSON(t *testing.T) {
	if got := string(auditJSON(nil)); got != "{}" {
		t.Errorf("auditJSON(nil) = %s, want {}", got)
	}
	if got := string(auditJSON(map[string]any{"a": 1})); got != `{"a":1}` {
		t.Errorf("auditJSON(map) = %s", got)
	}
	// An unmarshalable value degrades to {} rather than dropping the row.
	if got := string(auditJSON(make(chan int))); got != "{}" {
		t.Errorf("auditJSON(chan) = %s, want {} on marshal error", got)
	}
}

func TestHandleGrantPlatformModelAdmin_NamedCollective(t *testing.T) {
	granted := map[string]string{}
	d := depsFor(fakeStore{allow: true, granted: granted})
	rec := httptest.NewRecorder()
	d.HandleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", `{"username":"sam","collective":"c1"}`, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK || granted["id-c1/p-sam"] == "" {
		t.Fatalf("status = %d, granted = %v, want sam's c1 account", rec.Code, granted)
	}
}

func TestHandleGrantPlatformModelAdmin_NoSuchAccount(t *testing.T) {
	granted := map[string]string{}
	d := depsFor(fakeStore{allow: true, granted: granted})
	rec := httptest.NewRecorder()
	d.HandleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", `{"username":"nobody"}`, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusNotFound || len(granted) != 0 {
		t.Fatalf("status = %d, granted = %v, want 404 and no grant", rec.Code, granted)
	}
}

func TestHandleGrantPlatformModelAdmin_LookupError(t *testing.T) {
	d := depsFor(fakeStore{allow: true, findErr: errors.New("boom")})
	rec := httptest.NewRecorder()
	d.HandleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", `{"username":"sam"}`, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}
