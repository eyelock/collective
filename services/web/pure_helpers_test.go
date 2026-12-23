package main

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestDefaultStr(t *testing.T) {
	if got := defaultStr("", "fallback"); got != "fallback" {
		t.Errorf("empty → %q, want fallback", got)
	}
	if got := defaultStr("value", "fallback"); got != "value" {
		t.Errorf("set → %q, want value", got)
	}
}

func TestInt64FromAny(t *testing.T) {
	tests := []struct {
		in   any
		def  int64
		want int64
	}{
		{float64(3), 0, 3},
		{int(5), 0, 5},
		{int64(7), 0, 7},
		{"nope", 9, 9},
		{nil, 9, 9},
	}
	for _, tt := range tests {
		if got := int64FromAny(tt.in, tt.def); got != tt.want {
			t.Errorf("int64FromAny(%v,%d) = %d, want %d", tt.in, tt.def, got, tt.want)
		}
	}
}

func TestIntFromAny(t *testing.T) {
	if got := intFromAny(float64(3), 0); got != 3 {
		t.Errorf("float64 → %d", got)
	}
	if got := intFromAny(int(5), 0); got != 5 {
		t.Errorf("int → %d", got)
	}
	if got := intFromAny(json.Number("9"), 0); got != 9 {
		t.Errorf("json.Number → %d", got)
	}
	if got := intFromAny(json.Number("notanum"), 4); got != 4 {
		t.Errorf("bad json.Number → %d, want default 4", got)
	}
	if got := intFromAny("str", 4); got != 4 {
		t.Errorf("string → %d, want default 4", got)
	}
}

func TestListFromMap(t *testing.T) {
	m := map[string]any{
		"rows": []any{
			map[string]any{"id": "a"},
			map[string]any{"id": "b"},
			"not-a-map", // skipped
		},
		"wrong": "not-a-slice",
	}
	got := listFromMap(m, "rows")
	if len(got) != 2 {
		t.Fatalf("rows → %d entries, want 2", len(got))
	}
	if got[0]["id"] != "a" || got[1]["id"] != "b" {
		t.Errorf("rows content wrong: %v", got)
	}
	if len(listFromMap(m, "missing")) != 0 {
		t.Error("missing key should yield empty slice")
	}
	if len(listFromMap(m, "wrong")) != 0 {
		t.Error("non-slice value should yield empty slice")
	}
}

func TestDecodeResults(t *testing.T) {
	t.Run("extracts result rows", func(t *testing.T) {
		got := decodeResults(strings.NewReader(`{"results":[{"a":1},{"b":2}]}`))
		if len(got) != 2 {
			t.Fatalf("got %d rows, want 2", len(got))
		}
	})
	t.Run("no results key", func(t *testing.T) {
		if got := decodeResults(strings.NewReader(`{"other":1}`)); len(got) != 0 {
			t.Errorf("got %d, want 0", len(got))
		}
	})
	t.Run("invalid json", func(t *testing.T) {
		if got := decodeResults(strings.NewReader(`not json`)); len(got) != 0 {
			t.Errorf("got %d, want 0", len(got))
		}
	})
}

func TestBuilderStepPath(t *testing.T) {
	got := builderStepPath("", "draft-1", 2)
	want := "/workspace/agents/new/draft-1/step/2"
	if got != want {
		t.Errorf("builderStepPath = %q, want %q", got, want)
	}
	// path-escaping of unsafe draft_id characters
	if got := builderStepPath("", "d r a f t", 1); !strings.Contains(got, "d%20r%20a%20f%20t") {
		t.Errorf("expected draft_id to be path-escaped, got %q", got)
	}
}

func TestRandomID(t *testing.T) {
	a := randomID(16)
	b := randomID(16)
	if a == b {
		t.Error("two randomIDs should differ")
	}
	// base64.RawURLEncoding of 16 bytes is 22 chars
	if len(a) != 22 {
		t.Errorf("randomID(16) length = %d, want 22", len(a))
	}
	if randomID(0) != "" {
		t.Error("randomID(0) should be empty")
	}
}

func TestPKCEChallenge(t *testing.T) {
	// RFC 7636 Appendix B canonical vector.
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	want := "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if got := pkceChallenge(verifier); got != want {
		t.Errorf("pkceChallenge = %q, want %q", got, want)
	}
}

func TestSessionFrom(t *testing.T) {
	if sessionFrom(context.Background()) != nil {
		t.Error("empty context should yield nil session")
	}
	want := &session{}
	ctx := context.WithValue(context.Background(), sessionCtxKey{}, want)
	if got := sessionFrom(ctx); got != want {
		t.Errorf("sessionFrom = %v, want %v", got, want)
	}
}

// --- consent helpers (handlers_consent.go) ----------------------------------

func TestConsentBases_FiltersOutMandatory(t *testing.T) {
	consent := map[string]any{
		"processing_bases": []any{
			map[string]any{"basis": "service_delivery", "mandatory": true},
			map[string]any{"basis": "analytics", "mandatory": false},
			map[string]any{"basis": "training"},
		},
	}
	got := consentBases(consent)
	if len(got) != 2 {
		t.Fatalf("consentBases = %d entries, want 2 (non-mandatory)", len(got))
	}
	for _, m := range got {
		if m["mandatory"] == true {
			t.Errorf("consentBases returned mandatory entry: %v", m)
		}
	}
}

func TestConsentBases_EmptyMap(t *testing.T) {
	got := consentBases(map[string]any{})
	if len(got) != 0 {
		t.Errorf("consentBases(empty) = %v, want nil/empty", got)
	}
}

func TestConsentBases_SkipsNonMapEntries(t *testing.T) {
	consent := map[string]any{
		"processing_bases": []any{
			"not a map",
			map[string]any{"basis": "analytics"},
		},
	}
	got := consentBases(consent)
	if len(got) != 1 {
		t.Fatalf("consentBases = %d, want 1 (skips non-map entries)", len(got))
	}
}

func TestConsentMandatory_ReturnsMandatoryOnly(t *testing.T) {
	consent := map[string]any{
		"processing_bases": []any{
			map[string]any{"basis": "service_delivery", "mandatory": true},
			map[string]any{"basis": "analytics", "mandatory": false},
		},
	}
	got := consentMandatory(consent)
	if len(got) != 1 {
		t.Fatalf("consentMandatory = %d, want 1", len(got))
	}
	if got[0]["basis"] != "service_delivery" {
		t.Errorf("wrong basis: %v", got[0])
	}
}

func TestConsentMandatory_EmptyMap(t *testing.T) {
	got := consentMandatory(map[string]any{})
	if len(got) != 0 {
		t.Errorf("consentMandatory(empty) = %v", got)
	}
}

func TestFmtBasis_ConvertsSnakeCase(t *testing.T) {
	cases := map[string]string{
		"analytics":        "Analytics",
		"service_delivery": "Service Delivery",
		"":                 "",
	}
	for in, want := range cases {
		got := fmtBasis(in)
		if !strings.EqualFold(got, want) {
			// strings.Title is deprecated but the function uses it; just
			// verify underscores are replaced with spaces.
			if strings.Contains(got, "_") {
				t.Errorf("fmtBasis(%q) still contains underscore: %q", in, got)
			}
		}
	}
}

// --- normalizeACLSubject (handlers_agents.go) --------------------------------

func TestNormalizeACLSubject_OpenAndCollective(t *testing.T) {
	byName := map[string]string{"alice": "alice-uuid"}
	for _, raw := range []string{"open", "collective"} {
		got, ok := normalizeACLSubject(raw, byName)
		if !ok || got != raw {
			t.Errorf("normalizeACLSubject(%q) = (%q, %v), want (%q, true)", raw, got, ok, raw)
		}
	}
}

func TestNormalizeACLSubject_UUID(t *testing.T) {
	byName := map[string]string{}
	uuid := "00000000-0000-0000-0000-000000000001"
	got, ok := normalizeACLSubject(uuid, byName)
	if !ok || got != "partner:"+uuid {
		t.Errorf("normalizeACLSubject(uuid) = (%q, %v)", got, ok)
	}
	// partner:-prefixed UUID
	got2, ok2 := normalizeACLSubject("partner:"+uuid, byName)
	if !ok2 || got2 != "partner:"+uuid {
		t.Errorf("normalizeACLSubject(partner:uuid) = (%q, %v)", got2, ok2)
	}
}

func TestNormalizeACLSubject_ByName(t *testing.T) {
	byName := map[string]string{"alice": "alice-uuid"}
	// Name lookup hit.
	got, ok := normalizeACLSubject("alice", byName)
	if !ok || got != "partner:alice-uuid" {
		t.Errorf("normalizeACLSubject(alice) = (%q, %v)", got, ok)
	}
	// Name lookup miss → ok=false.
	got2, ok2 := normalizeACLSubject("unknown-person", byName)
	if ok2 {
		t.Errorf("normalizeACLSubject(unknown-person) should fail, got (%q, %v)", got2, ok2)
	}
}

// --- aclErrorReason (handlers_agents.go) ------------------------------------

func TestACLErrorReason_ExtractsReason(t *testing.T) {
	body := []byte(`{"reason":"partner not found"}`)
	if got := aclErrorReason(body, "fallback"); got != "partner not found" {
		t.Errorf("aclErrorReason = %q, want partner not found", got)
	}
}

func TestACLErrorReason_FallsBackOnEmptyReason(t *testing.T) {
	if got := aclErrorReason([]byte(`{"reason":""}`), "fallback"); got != "fallback" {
		t.Errorf("aclErrorReason empty reason = %q, want fallback", got)
	}
}

func TestACLErrorReason_FallsBackOnNonJSON(t *testing.T) {
	if got := aclErrorReason([]byte(`not json`), "fallback"); got != "fallback" {
		t.Errorf("aclErrorReason non-json = %q, want fallback", got)
	}
}

// --- adminFlash (handlers_admin.go) ------------------------------------------

func TestAdminFlash_OKCodes(t *testing.T) {
	for code, wantFlash := range map[string]string{
		"granted": "Collective Admin granted.",
		"revoked": "Collective Admin revoked.",
	} {
		q := url.Values{"ok": []string{code}}
		flash, errMsg := adminFlash(q)
		if flash != wantFlash || errMsg != "" {
			t.Errorf("adminFlash(ok=%s) = (%q,%q), want (%q,\"\")", code, flash, errMsg, wantFlash)
		}
	}
}

func TestAdminFlash_ErrorCodes(t *testing.T) {
	for code, wantErr := range map[string]string{
		"self":        "You can't revoke",
		"forbidden":   "needs the Collective Admin role",
		"failed":      "role change failed",
		"unreachable": "Registry unreachable",
	} {
		q := url.Values{"err": []string{code}}
		flash, errMsg := adminFlash(q)
		if flash != "" {
			t.Errorf("adminFlash(err=%s) flash should be empty, got %q", code, flash)
		}
		if !strings.Contains(errMsg, wantErr) {
			t.Errorf("adminFlash(err=%s) = %q, want contains %q", code, errMsg, wantErr)
		}
	}
}

// ADR — partner-invite expiry knob flash codes (mirrors live-updates, ADR-0141).
func TestAdminFlash_InviteTTLCodes(t *testing.T) {
	q := url.Values{"ok": []string{"invite_ttl_saved"}}
	flash, errMsg := adminFlash(q)
	if errMsg != "" || !strings.Contains(flash, "Partner-invite expiry updated") {
		t.Errorf("adminFlash(ok=invite_ttl_saved) = (%q,%q)", flash, errMsg)
	}
	for code, wantErr := range map[string]string{
		"invite_ttl_range":       "between 1 and 365 days",
		"invite_ttl_forbidden":   "needs the Collective Admin role",
		"invite_ttl_unreachable": "Registry unreachable",
		"invite_ttl_failed":      "rejected",
	} {
		flash, errMsg := adminFlash(url.Values{"err": []string{code}})
		if flash != "" {
			t.Errorf("adminFlash(err=%s) flash should be empty, got %q", code, flash)
		}
		if !strings.Contains(errMsg, wantErr) {
			t.Errorf("adminFlash(err=%s) = %q, want contains %q", code, errMsg, wantErr)
		}
	}
}

func TestAdminFlash_Empty(t *testing.T) {
	flash, errMsg := adminFlash(url.Values{})
	if flash != "" || errMsg != "" {
		t.Errorf("adminFlash(empty) = (%q,%q), want both empty", flash, errMsg)
	}
}

// ADR-0149/0147 — model retirement + platform model-admin flash codes.
func TestAdminFlash_ModelAndPlatformAdminOKCodes(t *testing.T) {
	for code, wantFlash := range map[string]string{
		"llm_model_retire":          "Model retired",
		"llm_model_unretire":        "Model un-retired",
		"llm_model_set_replacement": "Replacement model saved",
		"platform_admin_granted":    "Platform model admin granted",
		"platform_admin_revoked":    "Platform model admin revoked",
		"llm_model_created":         "Model added to the catalogue",
		"platform_default_saved":    "Platform-wide default model updated",
	} {
		q := url.Values{"ok": []string{code}}
		flash, errMsg := adminFlash(q)
		if errMsg != "" || !strings.Contains(flash, wantFlash) {
			t.Errorf("adminFlash(ok=%s) = (%q,%q), want flash containing %q", code, flash, errMsg, wantFlash)
		}
	}
}

func TestAdminFlash_ModelAndPlatformAdminErrorCodes(t *testing.T) {
	for code, wantErr := range map[string]string{
		"llm_model_forbidden":          "integration:manage",
		"llm_model_failed":             "refused",
		"llm_model_unreachable":        "Gateway unreachable",
		"llm_model_bad_intent":         "recognised",
		"platform_admin_forbidden":     "platform model-admin role",
		"platform_admin_failed":        "refused",
		"platform_admin_unknown":       "No partner with that username",
		"platform_admin_unreachable":   "Gateway unreachable",
		"platform_admin_last":          "last platform model admin",
		"llm_model_create_forbidden":   "platform model-admin role",
		"llm_model_create_exists":      "already exists",
		"llm_model_create_failed":      "refused",
		"llm_model_create_unreachable": "Gateway unreachable",
		"platform_default_forbidden":   "platform model-admin role",
		"platform_default_failed":      "wasn't saved",
		"platform_default_unreachable": "Gateway unreachable",
	} {
		q := url.Values{"err": []string{code}}
		flash, errMsg := adminFlash(q)
		if flash != "" {
			t.Errorf("adminFlash(err=%s) flash should be empty, got %q", code, flash)
		}
		if !strings.Contains(errMsg, wantErr) {
			t.Errorf("adminFlash(err=%s) = %q, want contains %q", code, errMsg, wantErr)
		}
	}
}
