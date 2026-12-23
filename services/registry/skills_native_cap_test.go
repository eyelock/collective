package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GET /v1/collectives/skills-native-allowed reflects the rbac store's verdict.
func TestHandleGetSkillsNativeAllowed(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{id: "c-uuid"},
			rbac:        &fakeRBAC{nativeAllowed: allowed},
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/collectives/skills-native-allowed", nil)
		req = req.WithContext(withCaller(req.Context(), "00000000-0000-0000-0000-000000000001", "c0"))
		s.handleGetSkillsNativeAllowed(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("allowed=%v: status %d, want 200", allowed, rec.Code)
		}
		body := decodeBody(t, rec)
		if got, _ := body["allowed"].(bool); got != allowed {
			t.Fatalf("allowed=%v: body allowed=%v", allowed, got)
		}
	}
}

// PUT is gated on collective:admin and forwards the desired state to the store.
func TestHandleSetSkillsNativeAllowed(t *testing.T) {
	const caller = "00000000-0000-0000-0000-000000000001"

	t.Run("non-admin → 403, store untouched", func(t *testing.T) {
		rbac := &fakeRBAC{hasAllowed: false}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, rbac: rbac}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/v1/collectives/skills-native-allowed", strings.NewReader(`{"allowed":false}`))
		req = req.WithContext(withCaller(req.Context(), caller, "c0"))
		s.handleSetSkillsNativeAllowed(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status %d, want 403", rec.Code)
		}
		if rbac.nativeSetCalled {
			t.Fatal("store must not be written when the caller lacks collective:admin")
		}
	})

	t.Run("admin → 200, store flipped to requested state", func(t *testing.T) {
		rbac := &fakeRBAC{hasAllowed: true}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, rbac: rbac}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/v1/collectives/skills-native-allowed", strings.NewReader(`{"allowed":false}`))
		req = req.WithContext(withCaller(req.Context(), caller, "c0"))
		s.handleSetSkillsNativeAllowed(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d, want 200", rec.Code)
		}
		if !rbac.nativeSetCalled || rbac.nativeSetTo != false {
			t.Fatalf("store set called=%v to=%v, want called=true to=false", rbac.nativeSetCalled, rbac.nativeSetTo)
		}
	})

	t.Run("bad JSON → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, rbac: &fakeRBAC{hasAllowed: true}}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/v1/collectives/skills-native-allowed", strings.NewReader(`{bad`))
		req = req.WithContext(withCaller(req.Context(), caller, "c0"))
		s.handleSetSkillsNativeAllowed(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status %d, want 400", rec.Code)
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		rbac := &fakeRBAC{hasAllowed: true, nativeSetErr: errors.New("db down")}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, rbac: rbac}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/v1/collectives/skills-native-allowed", strings.NewReader(`{"allowed":true}`))
		req = req.WithContext(withCaller(req.Context(), caller, "c0"))
		s.handleSetSkillsNativeAllowed(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status %d, want 500", rec.Code)
		}
	})
}

func TestHandleGetSkillsNativeAllowed_StoreError(t *testing.T) {
	s := &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{nativeErr: errors.New("registry down")},
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/collectives/skills-native-allowed", nil)
	req = req.WithContext(withCaller(req.Context(), "00000000-0000-0000-0000-000000000001", "c0"))
	s.handleGetSkillsNativeAllowed(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
}
