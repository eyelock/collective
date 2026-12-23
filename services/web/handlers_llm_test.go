package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSplitModelPick(t *testing.T) {
	cases := []struct {
		in           string
		wantV, wantM string
	}{
		{"anthropic|claude-opus-4-8", "anthropic", "claude-opus-4-8"},
		{"openai|gpt-5.5", "openai", "gpt-5.5"},
		{"  openai | gpt-5.5 ", "openai", "gpt-5.5"},
		{"", "", ""},
		{"no-pipe", "", ""},
	}
	for _, c := range cases {
		v, m := splitModelPick(c.in)
		if v != c.wantV || m != c.wantM {
			t.Errorf("splitModelPick(%q) = (%q,%q), want (%q,%q)", c.in, v, m, c.wantV, c.wantM)
		}
	}
}

func TestIsLLMAdapter(t *testing.T) {
	for _, v := range []string{"anthropic", "openai"} {
		if !isLLMAdapter(v) {
			t.Errorf("isLLMAdapter(%q) = false, want true", v)
		}
	}
	for _, v := range []string{"slack", "github-issues", "email", ""} {
		if isLLMAdapter(v) {
			t.Errorf("isLLMAdapter(%q) = true, want false", v)
		}
	}
}

func TestSplitLLMKeys(t *testing.T) {
	in := []map[string]any{
		{"kind": "openai", "id": "1"},
		{"kind": "slack", "id": "2"},
		{"kind": "anthropic", "id": "3"},
		{"kind": "github", "id": "4"},
	}
	llm, rest := splitLLMKeys(in)
	if len(llm) != 2 || len(rest) != 2 {
		t.Fatalf("split = %d llm / %d rest, want 2 / 2", len(llm), len(rest))
	}
	for _, k := range llm {
		if at := k["kind"]; at != "openai" && at != "anthropic" {
			t.Errorf("non-LLM adapter in llm bucket: %v", at)
		}
	}
}

func TestPartnerLacksKeyForVendor(t *testing.T) {
	keys := []map[string]any{
		{"kind": "anthropic", "id": "1"},
	}
	cases := []struct {
		name   string
		vendor string
		keys   []map[string]any
		want   bool
	}{
		{"empty vendor never flagged", "", keys, false},
		{"has matching key", "anthropic", keys, false},
		{"selected vendor with no key", "openai", keys, true},
		{"no keys at all", "openai", nil, true},
	}
	for _, c := range cases {
		if got := partnerLacksKeyForVendor(c.vendor, c.keys); got != c.want {
			t.Errorf("%s: partnerLacksKeyForVendor(%q) = %v, want %v", c.name, c.vendor, got, c.want)
		}
	}
}

// --- retirement (ADR-0149) ---------------------------------------------------

func TestSplitModelsByRetired(t *testing.T) {
	models := []map[string]any{
		{"vendor": "anthropic", "model": "claude-haiku-4-5"},
		{"vendor": "anthropic", "model": "claude-sonnet-4-5", "retired_at": "2026-06-01T00:00:00Z"},
		{"vendor": "anthropic", "model": "claude-opus-4-8", "retired_at": nil},
	}
	active, retired := splitModelsByRetired(models)
	if len(active) != 2 || len(retired) != 1 {
		t.Fatalf("active=%d retired=%d, want 2/1", len(active), len(retired))
	}
	if retired[0]["model"] != "claude-sonnet-4-5" {
		t.Errorf("retired = %+v", retired)
	}
}

func TestHandleModelAction(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"

	t.Run("retire → PRG ok, gateway POST to retire", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/llm/models/"+id+"/retire", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleModelAction(rec, ctxReq(http.MethodPost, "/x", "intent=retire", map[string]string{"id": id}))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "ok=llm_model_retire") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		if gw.lastTo(http.MethodPost, "/v1/llm/models/"+id+"/retire") == nil {
			t.Error("expected a retire call to the gateway")
		}
	})

	t.Run("unretire → PRG ok, gateway POST to unretire", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/llm/models/"+id+"/unretire", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleModelAction(rec, ctxReq(http.MethodPost, "/x", "intent=unretire", map[string]string{"id": id}))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "ok=llm_model_unretire") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("set_replacement → gateway POST carries replacement_model_id", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/llm/models/"+id+"/replacement", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleModelAction(rec, ctxReq(http.MethodPost, "/x", "intent=set_replacement&replacement_model_id=22222222-2222-2222-2222-222222222222", map[string]string{"id": id}))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "ok=llm_model_set_replacement") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		c := gw.lastTo(http.MethodPost, "/v1/llm/models/"+id+"/replacement")
		if c == nil || !strings.Contains(string(c.body), "22222222-2222-2222-2222-222222222222") {
			t.Errorf("replacement body wrong: %v", c)
		}
	})

	t.Run("gateway forbidden → forbidden flash", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/llm/models/"+id+"/retire", http.StatusForbidden, `{"reason":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleModelAction(rec, ctxReq(http.MethodPost, "/x", "intent=retire", map[string]string{"id": id}))
		if !strings.Contains(rec.Header().Get("Location"), "err=llm_model_forbidden") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})

	t.Run("unknown intent → bad-intent flash, no gateway call", func(t *testing.T) {
		gw := newFake()
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleModelAction(rec, ctxReq(http.MethodPost, "/x", "intent=bogus", map[string]string{"id": id}))
		if !strings.Contains(rec.Header().Get("Location"), "err=llm_model_bad_intent") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
		if len(gw.seen) != 0 {
			t.Errorf("expected no gateway call, got %+v", gw.seen)
		}
	})
}

func TestResolvePreferredModel(t *testing.T) {
	t.Run("found → enriched display + retired + replacement", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/llm/models/lookup", http.StatusOK,
			`{"found":true,"model":{"display_name":"Claude Sonnet 4.5","retired":true,"replacement_display_name":"Claude Sonnet 4.6"}}`)
		s := newTestServer(t, nil, gw, nil)
		display, retired, replacement := s.resolvePreferredModel(context.Background(), testSession(), "anthropic", "claude-sonnet-4-5")
		if display != "Claude Sonnet 4.5" || !retired || replacement != "Claude Sonnet 4.6" {
			t.Errorf("got (%q, %v, %q)", display, retired, replacement)
		}
	})

	t.Run("miss → degrades to raw model string, not retired", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/llm/models/lookup", http.StatusOK, `{"found":false}`)
		s := newTestServer(t, nil, gw, nil)
		display, retired, replacement := s.resolvePreferredModel(context.Background(), testSession(), "anthropic", "some-legacy-model")
		if display != "some-legacy-model" || retired || replacement != "" {
			t.Errorf("got (%q, %v, %q)", display, retired, replacement)
		}
	})

	t.Run("empty vendor/model → no gateway call, raw passthrough", func(t *testing.T) {
		gw := newFake()
		s := newTestServer(t, nil, gw, nil)
		display, retired, _ := s.resolvePreferredModel(context.Background(), testSession(), "", "")
		if display != "" || retired {
			t.Errorf("got (%q, %v)", display, retired)
		}
		if len(gw.seen) != 0 {
			t.Errorf("expected no gateway call for an empty pin, got %+v", gw.seen)
		}
	})
}

func TestFetchLLMModelsAll(t *testing.T) {
	t.Run("gateway hiccup degrades to nil, not a panic", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/llm/models", http.StatusInternalServerError, `{}`)
		s := newTestServer(t, nil, gw, nil)
		if got := s.fetchLLMModelsAll(context.Background(), testSession()); got != nil {
			t.Errorf("got %+v, want nil on a gateway error", got)
		}
	})
}

// --- platform model admins (ADR-0150) ----------------------------------------

func TestFetchPlatformModelAdmins(t *testing.T) {
	t.Run("200 → admin, list returned", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/platform/model-admins", http.StatusOK,
			`{"admins":[{"username":"kai","granted_at":"2026-07-02T00:00:00Z","granted_by":""}]}`)
		s := newTestServer(t, nil, gw, nil)
		admins, isAdmin := s.fetchPlatformModelAdmins(context.Background(), testSession())
		if !isAdmin || len(admins) != 1 || admins[0]["username"] != "kai" {
			t.Errorf("admins=%+v isAdmin=%v", admins, isAdmin)
		}
	})

	t.Run("403 → not an admin, nil list, no error surfaced", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/platform/model-admins", http.StatusForbidden, `{"status":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		admins, isAdmin := s.fetchPlatformModelAdmins(context.Background(), testSession())
		if isAdmin || admins != nil {
			t.Errorf("admins=%+v isAdmin=%v, want (nil,false)", admins, isAdmin)
		}
	})

	t.Run("gateway unreachable → degrades to not-an-admin, never fail-open", func(t *testing.T) {
		gw := newFake().onErr(http.MethodGet, "/v1/platform/model-admins", errMeterDown)
		s := newTestServer(t, nil, gw, nil)
		_, isAdmin := s.fetchPlatformModelAdmins(context.Background(), testSession())
		if isAdmin {
			t.Error("a gateway hiccup must never resolve to isAdmin=true")
		}
	})
}

func TestHandleGrantPlatformModelAdminWeb(t *testing.T) {
	t.Run("ok → PRG success", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/platform/model-admins", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "username=sam", nil))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "ok=platform_admin_granted") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("gateway forbidden → forbidden flash", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/platform/model-admins", http.StatusForbidden, `{"status":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "username=sam", nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=platform_admin_forbidden") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})

	t.Run("gateway unreachable → unreachable flash", func(t *testing.T) {
		gw := newFake().onErr(http.MethodPost, "/v1/platform/model-admins", errMeterDown)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "username=sam", nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=platform_admin_unreachable") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})

	t.Run("no such account → unknown flash", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/platform/model-admins", http.StatusNotFound, `{"status":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "username=sam&collective=c1", nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=platform_admin_unknown") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})

	t.Run("gateway 400 → failed flash", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/platform/model-admins", http.StatusBadRequest, `{"status":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleGrantPlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "username=sam", nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=platform_admin_failed") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})
}

func TestHandleRevokePlatformModelAdminWeb(t *testing.T) {
	t.Run("ok → PRG success", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/platform/model-admins/id-c0/p-sam/revoke", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"collective_id": "id-c0", "partner_id": "p-sam"}))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "ok=platform_admin_revoked") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("last admin → platform_admin_last flash", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/platform/model-admins/id-c0/p-kai/revoke", http.StatusBadRequest, `{"status":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"collective_id": "id-c0", "partner_id": "p-kai"}))
		if !strings.Contains(rec.Header().Get("Location"), "err=platform_admin_last") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})

	t.Run("gateway forbidden → forbidden flash", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/platform/model-admins/id-c0/p-sam/revoke", http.StatusForbidden, `{"status":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"collective_id": "id-c0", "partner_id": "p-sam"}))
		if !strings.Contains(rec.Header().Get("Location"), "err=platform_admin_forbidden") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})

	t.Run("gateway unreachable → unreachable flash", func(t *testing.T) {
		gw := newFake().onErr(http.MethodPost, "/v1/platform/model-admins/id-c0/p-sam/revoke", errMeterDown)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleRevokePlatformModelAdmin(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"collective_id": "id-c0", "partner_id": "p-sam"}))
		if !strings.Contains(rec.Header().Get("Location"), "err=platform_admin_unreachable") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})
}

func TestHandleCreateLLMModelWeb(t *testing.T) {
	const formBody = "vendor=anthropic&model=claude-sonnet-5&display_name=Claude+Sonnet+5&context_window=1000000&supports_tools=on&input_per_mtok=2.00&output_per_mtok=10.00"

	t.Run("ok → PRG success, body carries typed fields", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/llm/models", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/x", formBody, nil))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "ok=llm_model_created") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		c := gw.lastTo(http.MethodPost, "/v1/llm/models")
		if c == nil {
			t.Fatal("expected a gateway call")
		}
		var body map[string]any
		_ = json.Unmarshal(c.body, &body)
		if body["vendor"] != "anthropic" || body["model"] != "claude-sonnet-5" || body["context_window"] != float64(1000000) || body["supports_tools"] != true {
			t.Errorf("body = %+v", body)
		}
	})

	t.Run("gateway forbidden → forbidden flash", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/llm/models", http.StatusForbidden, `{"status":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/x", formBody, nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=llm_model_create_forbidden") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})

	t.Run("gateway conflict → exists flash", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/llm/models", http.StatusConflict, `{"status":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/x", formBody, nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=llm_model_create_exists") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})

	t.Run("gateway 400 → failed flash", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/llm/models", http.StatusBadRequest, `{"status":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/x", formBody, nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=llm_model_create_failed") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})

	t.Run("gateway unreachable → unreachable flash", func(t *testing.T) {
		gw := newFake().onErr(http.MethodPost, "/v1/llm/models", errMeterDown)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/x", formBody, nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=llm_model_create_unreachable") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})
}
