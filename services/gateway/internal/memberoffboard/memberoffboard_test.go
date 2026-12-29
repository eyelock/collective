package memberoffboard

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// fakeIdP is a minimal identityProvider stub covering only the three methods
// this domain needs (unlike the invitations domain's fakeIdP, which also
// needs Configured/CreateUser).
type fakeIdP struct {
	calls      []string
	deleted    bool
	enabled    bool
	disableErr error
	enableErr  error
	deleteErr  error
}

func (f *fakeIdP) DisableUser(context.Context, string, string) error {
	f.calls = append(f.calls, "disable")
	return f.disableErr
}
func (f *fakeIdP) EnableUser(context.Context, string, string) error {
	f.calls = append(f.calls, "enable")
	f.enabled = true
	return f.enableErr
}
func (f *fakeIdP) DeleteUser(context.Context, string, string) error {
	f.deleted = true
	return f.deleteErr
}

// fakeOffboarder satisfies Offboarder for handler unit tests.
type fakeOffboarder struct {
	deactivateCalls  int
	deactivateStatus int
	deactivateErr    error
	reactivateStatus int
	reactivateErr    error
	purgeStatus      int
	purgeErr         error
}

func (f *fakeOffboarder) DeactivateMemberDB(_ context.Context, _, _, _, _, _ string) (int, error) {
	f.deactivateCalls++
	return f.deactivateStatus, f.deactivateErr
}

func (f *fakeOffboarder) ReactivateMemberDB(_ context.Context, _, _, _ string) (int, error) {
	return f.reactivateStatus, f.reactivateErr
}

func (f *fakeOffboarder) PurgeMemberDB(_ context.Context, _, _, _ string) (int, error) {
	return f.purgeStatus, f.purgeErr
}

type fakePerms struct{ allow bool }

func (f *fakePerms) HasPermission(context.Context, string, string, string, string, string) (bool, error) {
	return f.allow, nil
}

type happyResolver struct{}

func (happyResolver) Resolve(_ context.Context, _ string) (string, error) { return "c-uuid", nil }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

const vCaller = "11111111-1111-1111-1111-111111111111"
const vSlug = "c0"

// offboardDeps builds a minimal Deps wired for offboard handler tests.
func offboardDeps(kc IdentityProvider, mo Offboarder, permsAllow bool) *Deps {
	return &Deps{
		Logger:      discardLogger(),
		Collectives: happyResolver{},
		KC:          kc,
		Offboarder:  mo,
		Perms:       &fakePerms{allow: permsAllow},
	}
}

func ctxReq(method, target, body, partnerID, collectiveSlug string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", "")
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}

// ---- HandleDeactivateMember -------------------------------------------------

func TestHandleDeactivateMember_NonAdmin(t *testing.T) {
	deps := offboardDeps(&fakeIdP{}, &fakeOffboarder{}, false)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/target-uuid/deactivate",
		`{"reason_category":"inactivity"}`,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandleDeactivateMember(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

func TestHandleDeactivateMember_SelfDeactivate(t *testing.T) {
	deps := offboardDeps(&fakeIdP{}, &fakeOffboarder{}, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/"+vCaller+"/deactivate",
		`{"reason_category":"inactivity"}`,
		vCaller, vSlug,
		map[string]string{"partner_id": vCaller})
	deps.HandleDeactivateMember(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

func TestHandleDeactivateMember_MissingReasonCategory(t *testing.T) {
	deps := offboardDeps(&fakeIdP{}, &fakeOffboarder{}, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/target-uuid/deactivate",
		`{}`,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandleDeactivateMember(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleDeactivateMember_UnknownReasonChangesNothing(t *testing.T) {
	kc := &fakeIdP{}
	mo := &fakeOffboarder{deactivateStatus: http.StatusOK}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/x", `{"reason_category":"holiday"}`, vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	offboardDeps(kc, mo, true).HandleDeactivateMember(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	for _, want := range []string{`"reason":"unknown_reason_category"`, "voluntary_departure, misconduct, inactivity, gdpr_request, other"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body %s lacks %q", rec.Body.String(), want)
		}
	}
	if len(kc.calls) != 0 || mo.deactivateCalls != 0 {
		t.Errorf("keycloak calls %v, registry calls %d; want none", kc.calls, mo.deactivateCalls)
	}
}

func TestHandleDeactivateMember_KCDisableFails(t *testing.T) {
	kc := &fakeIdP{disableErr: errors.New("kc down")}
	deps := offboardDeps(kc, &fakeOffboarder{}, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/target-uuid/deactivate",
		`{"reason_category":"inactivity"}`,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandleDeactivateMember(rec, r)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}

func TestHandleDeactivateMember_RegistryConflict(t *testing.T) {
	mo := &fakeOffboarder{deactivateStatus: http.StatusConflict}
	deps := offboardDeps(&fakeIdP{}, mo, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/target-uuid/deactivate",
		`{"reason_category":"inactivity"}`,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandleDeactivateMember(rec, r)
	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", rec.Code)
	}
}

// The Keycloak calls matter as much as the answer: a deactivation the registry
// did not make must not leave the member unable to sign in, and one it may have
// made must not give the login back.
func TestHandleDeactivateMember_RegistryFailure(t *testing.T) {
	const gaveBack, leftOff = "disable,enable", "disable"
	for _, tc := range []struct {
		name       string
		status     int
		err        error
		enableErr  error
		wantCalls  string
		wantReason string
	}{
		{"500", 500, nil, nil, gaveBack, "deactivate failed"},
		{"401", 401, nil, nil, gaveBack, "deactivate failed"},
		{"400", 400, nil, nil, gaveBack, "deactivate failed"},
		{"500, login not given back", 500, nil, errors.New("kc down"), gaveBack, "deactivate_failed_login_disabled"},
		{"unreachable", 0, errors.New("dial tcp: refused"), nil, leftOff, "deactivate_unconfirmed"},
		{"502", 502, nil, nil, leftOff, "deactivate_unconfirmed"},
		{"503", 503, nil, nil, leftOff, "deactivate_unconfirmed"},
		{"504", 504, nil, nil, leftOff, "deactivate_unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kc := &fakeIdP{enableErr: tc.enableErr}
			mo := &fakeOffboarder{deactivateStatus: tc.status, deactivateErr: tc.err}
			rec := httptest.NewRecorder()
			r := ctxReq(http.MethodPost, "/x", `{"reason_category":"inactivity"}`, vCaller, vSlug,
				map[string]string{"partner_id": "target-uuid"})
			offboardDeps(kc, mo, true).HandleDeactivateMember(rec, r)
			if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"reason":"`+tc.wantReason+`"`) {
				t.Errorf("got %d %s, want 502 %s", rec.Code, rec.Body.String(), tc.wantReason)
			}
			if got := strings.Join(kc.calls, ","); got != tc.wantCalls {
				t.Errorf("keycloak calls = %s, want %s", got, tc.wantCalls)
			}
		})
	}
}

// A second try after an unanswered one ends in a known state either way.
func TestHandleDeactivateMember_RetryAfterUnconfirmed(t *testing.T) {
	for name, tc := range map[string]struct{ second, want int }{
		"first try did not deactivate": {http.StatusOK, http.StatusOK},
		"first try did deactivate":     {http.StatusConflict, http.StatusConflict},
	} {
		t.Run(name, func(t *testing.T) {
			kc := &fakeIdP{}
			mo := &fakeOffboarder{deactivateErr: errors.New("timeout")}
			deps := offboardDeps(kc, mo, true)
			try := func() int {
				rec := httptest.NewRecorder()
				deps.HandleDeactivateMember(rec, ctxReq(http.MethodPost, "/x", `{"reason_category":"inactivity"}`, vCaller, vSlug,
					map[string]string{"partner_id": "target-uuid"}))
				return rec.Code
			}
			try()
			mo.deactivateErr, mo.deactivateStatus = nil, tc.second
			if got := try(); got != tc.want {
				t.Errorf("second try = %d, want %d", got, tc.want)
			}
			if got := strings.Join(kc.calls, ","); got != "disable,disable" {
				t.Errorf("keycloak calls = %s, want the login left disabled", got)
			}
		})
	}
}

func TestHandleDeactivateMember_HappyPath(t *testing.T) {
	mo := &fakeOffboarder{deactivateStatus: http.StatusOK}
	deps := offboardDeps(&fakeIdP{}, mo, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/target-uuid/deactivate",
		`{"reason_category":"inactivity","reason_note":"gone quiet"}`,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandleDeactivateMember(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

// ---- HandleReactivateMember -------------------------------------------------

func TestHandleReactivateMember_NonAdmin(t *testing.T) {
	deps := offboardDeps(&fakeIdP{}, &fakeOffboarder{}, false)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/target-uuid/reactivate",
		``,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandleReactivateMember(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

func TestHandleReactivateMember_KCEnableFails(t *testing.T) {
	kc := &fakeIdP{enableErr: errors.New("kc down")}
	deps := offboardDeps(kc, &fakeOffboarder{}, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/target-uuid/reactivate",
		``,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandleReactivateMember(rec, r)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}

func TestHandleReactivateMember_RegistryConflict(t *testing.T) {
	mo := &fakeOffboarder{reactivateStatus: http.StatusConflict}
	deps := offboardDeps(&fakeIdP{}, mo, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/target-uuid/reactivate",
		``,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandleReactivateMember(rec, r)
	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", rec.Code)
	}
}

func TestHandleReactivateMember_HappyPath(t *testing.T) {
	mo := &fakeOffboarder{reactivateStatus: http.StatusOK}
	deps := offboardDeps(&fakeIdP{}, mo, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/admin/members/target-uuid/reactivate",
		``,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandleReactivateMember(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

func TestHandleReactivateMember_Self(t *testing.T) {
	const caller = "0a1b2c3d-1111-2222-3333-444455556666"
	for name, target := range map[string]string{
		"same spelling": caller,
		"upper case":    strings.ToUpper(caller),
		"no hyphens":    strings.ReplaceAll(caller, "-", ""),
	} {
		t.Run(name, func(t *testing.T) {
			kc := &fakeIdP{}
			deps := offboardDeps(kc, &fakeOffboarder{reactivateStatus: http.StatusOK}, true)
			rec := httptest.NewRecorder()
			r := ctxReq(http.MethodPost, "/v1/admin/members/"+target+"/reactivate", ``,
				caller, vSlug, map[string]string{"partner_id": target})
			deps.HandleReactivateMember(rec, r)
			if rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403", rec.Code)
			}
			if kc.enabled {
				t.Error("login was re-enabled for a refused request")
			}
		})
	}
}

// ---- HandlePurgeMember ------------------------------------------------------

func TestHandlePurgeMember_SelfPurge(t *testing.T) {
	deps := offboardDeps(&fakeIdP{}, &fakeOffboarder{}, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/admin/members/"+vCaller,
		``,
		vCaller, vSlug,
		map[string]string{"partner_id": vCaller})
	deps.HandlePurgeMember(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

func TestHandlePurgeMember_RegistryConflict(t *testing.T) {
	mo := &fakeOffboarder{purgeStatus: http.StatusConflict}
	deps := offboardDeps(&fakeIdP{}, mo, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/admin/members/target-uuid",
		``,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandlePurgeMember(rec, r)
	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", rec.Code)
	}
}

func TestHandlePurgeMember_RegistryError(t *testing.T) {
	mo := &fakeOffboarder{purgeErr: errors.New("db down")}
	deps := offboardDeps(&fakeIdP{}, mo, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/admin/members/target-uuid",
		``,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandlePurgeMember(rec, r)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}

func TestHandlePurgeMember_KCDeleteFailsAfterRegistrySuccess(t *testing.T) {
	// KC delete failure is non-fatal: the registry row is already gone.
	mo := &fakeOffboarder{purgeStatus: http.StatusOK}
	kc := &fakeIdP{deleteErr: errors.New("kc down")}
	deps := offboardDeps(kc, mo, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/admin/members/target-uuid",
		``,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandlePurgeMember(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (KC failure non-fatal after registry purge)", rec.Code)
	}
}

func TestHandlePurgeMember_HappyPath(t *testing.T) {
	mo := &fakeOffboarder{purgeStatus: http.StatusOK}
	deps := offboardDeps(&fakeIdP{}, mo, true)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/admin/members/target-uuid",
		``,
		vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	deps.HandlePurgeMember(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

// ---- the only active platform model admin (ADR-0150) ------------------------

func TestOffboard_LastPlatformAdminIsRefused(t *testing.T) {
	mo := &fakeOffboarder{deactivateStatus: http.StatusUnprocessableEntity, purgeStatus: http.StatusUnprocessableEntity}
	for _, tc := range []struct {
		name, body  string
		wantEnabled bool
		handle      func(*Deps) http.HandlerFunc
	}{
		{"deactivate", `{"reason_category":"inactivity"}`, true, func(d *Deps) http.HandlerFunc { return d.HandleDeactivateMember }},
		{"purge", "", false, func(d *Deps) http.HandlerFunc { return d.HandlePurgeMember }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kc := &fakeIdP{}
			rec := httptest.NewRecorder()
			tc.handle(offboardDeps(kc, mo, true))(rec, ctxReq(http.MethodPost, "/x", tc.body, vCaller, vSlug,
				map[string]string{"partner_id": "target-uuid"}))
			if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "last_platform_admin") {
				t.Errorf("got %d %s, want 422 last_platform_admin", rec.Code, rec.Body.String())
			}
			if tc.wantEnabled && strings.Join(kc.calls, ",") != "disable,enable" {
				t.Errorf("keycloak calls = %v, want disable then enable", kc.calls)
			}
			if kc.enabled != tc.wantEnabled || kc.deleted {
				t.Errorf("enabled=%v deleted=%v, want enabled=%v deleted=false", kc.enabled, kc.deleted, tc.wantEnabled)
			}
		})
	}
}

// A refusal whose login cannot be given back must not read as an ordinary
// refusal: the only platform model admin is still unable to sign in.
func TestHandleDeactivateMember_LastPlatformAdminLoginStaysDisabled(t *testing.T) {
	kc := &fakeIdP{enableErr: errors.New("kc down")}
	mo := &fakeOffboarder{deactivateStatus: http.StatusUnprocessableEntity}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/x", `{"reason_category":"inactivity"}`, vCaller, vSlug,
		map[string]string{"partner_id": "target-uuid"})
	offboardDeps(kc, mo, true).HandleDeactivateMember(rec, r)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "login_still_disabled") {
		t.Errorf("got %d %s, want 502 login_still_disabled", rec.Code, rec.Body.String())
	}
}
