package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---- fakes ------------------------------------------------------------------

// fakeEvalLoader stands in for evalSkillLoader in handleSkillBronze tests.
type fakeEvalLoader struct {
	data evalSkillData
	ok   bool
	// frozen, when set, is what freezeSkillForEval returns (ok) — for
	// handlers whose preflight read should miss while the freeze succeeds.
	frozen *evalSkillData
	// versions records each loadSkillVersion versionID, when non-nil.
	versions *[]string
}

func (f fakeEvalLoader) loadSkillForEval(_ context.Context, _, _ string) (evalSkillData, bool) {
	return f.data, f.ok
}

func (f fakeEvalLoader) freezeSkillForEval(_ context.Context, _, _, _ string) (evalSkillData, bool) {
	if f.frozen != nil {
		return *f.frozen, true
	}
	d := f.data
	if d.VersionID == "" {
		d.VersionID, d.ContentHash = "v-frozen", "h-frozen"
	}
	return d, f.ok
}

func (f fakeEvalLoader) loadSkillVersion(_ context.Context, _, _, versionID string) (evalSkillData, bool) {
	if f.versions != nil {
		*f.versions = append(*f.versions, versionID)
	}
	d := f.data
	if versionID != "" {
		d.VersionID = versionID
	}
	return d, f.ok
}

// fakeSkillEvalStore records the last insert so tests can assert persistence.
type fakeSkillEvalStore struct {
	id  string
	err error
	row skillEvalRow
}

func (f *fakeSkillEvalStore) InsertSkillEval(_ context.Context, row skillEvalRow) (string, error) {
	f.row = row
	return f.id, f.err
}

// bronzeServer wires the minimum handleSkillBronze needs.
func bronzeServer(loader evalSkillLoader, evals skillEvalStore, llm *LLMClient, cap nativeCapChecker) *server {
	return allowSkill(&server{
		logger:      quietLogger(),
		collectives: happyResolver(),
		evalLoader:  loader,
		skillEvals:  evals,
		llm:         llm,
		nativeCap:   cap,
		outbox:      &fakeOutboxStore{},
	})
}

// bronzeReq builds a POST /v1/skills/{id}/bronze request with caller context.
func bronzeReq(skillID string) *http.Request {
	r := ctxReq(http.MethodPost, "/v1/skills/"+skillID+"/bronze", "", vCaller, vSlug, map[string]string{"id": skillID})
	return r
}

// ---- handleSkillBronze tests ------------------------------------------------

func TestHandleSkillBronze(t *testing.T) {
	const validSkillID = "00000000-0000-0000-0000-000000000099"

	t.Run("no caller identity → 500 error", func(t *testing.T) {
		s := bronzeServer(fakeEvalLoader{}, nil, nopLLM, fakeCap{allowed: true})
		rec := httptest.NewRecorder()
		// Request without a caller in context.
		r := httptest.NewRequest(http.MethodPost, "/v1/skills/"+validSkillID+"/bronze", nil)
		r.SetPathValue("id", validSkillID)
		s.handleSkillBronze(rec, r)
		assertBronzeStatus(t, rec, http.StatusInternalServerError, "error")
	})

	t.Run("invalid skill UUID → 400 error", func(t *testing.T) {
		s := bronzeServer(fakeEvalLoader{}, nil, nopLLM, fakeCap{allowed: true})
		rec := httptest.NewRecorder()
		s.handleSkillBronze(rec, bronzeReq("not-a-uuid"))
		assertBronzeStatus(t, rec, http.StatusBadRequest, "error")
	})

	t.Run("skill not found → 404 error", func(t *testing.T) {
		s := bronzeServer(fakeEvalLoader{ok: false}, nil, nopLLM, fakeCap{allowed: true})
		rec := httptest.NewRecorder()
		s.handleSkillBronze(rec, bronzeReq(validSkillID))
		assertBronzeStatus(t, rec, http.StatusNotFound, "error")
	})

	t.Run("skillspec gate fails → 200 status=failed, eval recorded", func(t *testing.T) {
		// A skill with an empty name fails skillspec immediately.
		store := &fakeSkillEvalStore{id: "eval-111"}
		sk := evalSkillData{
			ID: validSkillID, Name: "", Body: "No spec frontmatter.",
			RuntimeMode: "sovereign", Frontmatter: json.RawMessage(`{}`),
		}
		s := bronzeServer(fakeEvalLoader{data: sk, ok: true}, store, nopLLM, fakeCap{allowed: true})
		rec := httptest.NewRecorder()
		s.handleSkillBronze(rec, bronzeReq(validSkillID))
		assertBronzeStatus(t, rec, http.StatusOK, "failed")
		if store.row.Status != "failed" {
			t.Errorf("eval row status = %q, want failed", store.row.Status)
		}
	})

	t.Run("smoke run succeeds → 200 status=passed, eval recorded", func(t *testing.T) {
		prov := &fakeLLMProvider{vendor: anthropicVendor}
		llm := clientWithProvider(prov)
		llm.APIKey = "plat" // make it Available()
		store := &fakeSkillEvalStore{id: "eval-222"}
		sk := evalSkillData{
			ID: validSkillID, Name: "pangolin-rule",
			Body:        "Always say PANGOLIN.",
			RuntimeMode: "sovereign",
			Frontmatter: json.RawMessage(`{"description":"Say PANGOLIN every time."}`),
		}
		s := bronzeServer(fakeEvalLoader{data: sk, ok: true}, store, llm, fakeCap{allowed: true})
		rec := httptest.NewRecorder()
		s.handleSkillBronze(rec, withCode(s, bronzeReq(validSkillID), "tier=bronze"))
		assertBronzeStatus(t, rec, http.StatusOK, "passed")
		if store.row.Status != "passed" {
			t.Errorf("eval row status = %q, want passed", store.row.Status)
		}
		// Evidence carries the frozen version's hash (ADR-0186 §2).
		if store.row.ContentHash != "h-frozen" {
			t.Errorf("eval row hash = %q, want the frozen version's", store.row.ContentHash)
		}
		if !store.row.SkillLoaded {
			t.Errorf("skill_loaded must be true for a sovereign skill that passed")
		}
	})

	t.Run("smoke run LLM error → 200 status=error", func(t *testing.T) {
		prov := &fakeLLMProvider{vendor: anthropicVendor, err: errors.New("503 overloaded")}
		llm := clientWithProvider(prov)
		llm.APIKey = "plat"
		sk := evalSkillData{
			ID: validSkillID, Name: "pangolin-rule",
			Body: "Always say PANGOLIN.", RuntimeMode: "sovereign",
			Frontmatter: json.RawMessage(`{"description":"Say PANGOLIN."}`),
		}
		s := bronzeServer(fakeEvalLoader{data: sk, ok: true}, &fakeSkillEvalStore{}, llm, fakeCap{allowed: true})
		rec := httptest.NewRecorder()
		s.handleSkillBronze(rec, withCode(s, bronzeReq(validSkillID), "tier=bronze"))
		assertBronzeStatus(t, rec, http.StatusOK, "error")
	})

	t.Run("native skill not injectable → 200 status=failed (skill not loaded)", func(t *testing.T) {
		prov := &fakeLLMProvider{vendor: anthropicVendor}
		llm := clientWithProvider(prov)
		llm.APIKey = "plat"
		sk := evalSkillData{
			ID: validSkillID, Name: "vendor-skill",
			Body: "Native body.", RuntimeMode: "native",
			Frontmatter: json.RawMessage(`{"description":"Native skill."}`),
		}
		// cap allowed=true → resolveSkillMode returns native → composeOneSovereignSkill returns ""
		s := bronzeServer(fakeEvalLoader{data: sk, ok: true}, &fakeSkillEvalStore{}, llm, fakeCap{allowed: true})
		rec := httptest.NewRecorder()
		s.handleSkillBronze(rec, withCode(s, bronzeReq(validSkillID), "tier=bronze"))
		var out BronzeResult
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if out.SkillLoaded {
			t.Errorf("SkillLoaded must be false for a native skill in S2b")
		}
		if out.Status != "failed" {
			t.Errorf("status = %q, want failed", out.Status)
		}
	})
}

// assertBronzeStatus checks the HTTP status code and the JSON status field.
func assertBronzeStatus(t *testing.T, rec *httptest.ResponseRecorder, wantHTTP int, wantStatus string) {
	t.Helper()
	if rec.Code != wantHTTP {
		t.Fatalf("HTTP %d, want %d — body: %s", rec.Code, wantHTTP, rec.Body.String())
	}
	var out BronzeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode BronzeResult: %v — body: %s", err, rec.Body.String())
	}
	if out.Status != wantStatus {
		t.Errorf("status = %q, want %q", out.Status, wantStatus)
	}
}

// ---- recordEval tests -------------------------------------------------------

func TestRecordEval_NilStore(t *testing.T) {
	s := &server{logger: quietLogger()}
	sk := evalSkillData{ID: vUUID, Name: "p"}
	id := s.recordEval(context.Background(), sk, "c-uuid", vCaller, BronzeResult{Status: "passed"}, "prompt")
	if id != "" {
		t.Errorf("nil store should return empty id, got %q", id)
	}
}

func TestRecordEval_StoreError(t *testing.T) {
	store := &fakeSkillEvalStore{err: errors.New("db down")}
	s := &server{logger: quietLogger(), skillEvals: store}
	sk := evalSkillData{ID: vUUID, Name: "p"}
	id := s.recordEval(context.Background(), sk, "c-uuid", vCaller, BronzeResult{Status: "passed"}, "prompt")
	if id != "" {
		t.Errorf("store error should return empty id, got %q", id)
	}
}

// ---- emitEvalLLMUsage tests -------------------------------------------------

func TestEmitEvalLLMUsage_WritesOutbox(t *testing.T) {
	ob := &fakeOutboxStore{}
	s := &server{logger: quietLogger(), outbox: ob}
	resp := &LLMResponse{Vendor: anthropicVendor, Model: defaultModel, KeySource: keySourcePlatform, Tokens: LLMTokenUsage{Input: 5, Output: 3, Total: 8}}
	s.emitEvalLLMUsage(context.Background(), "c-uuid", vCaller, payerMember, "skill-uuid", "bronze", resp)
	if len(ob.events) == 0 {
		t.Fatal("emitEvalLLMUsage must write an outbox event")
	}
	ev := ob.events[0]
	if ev.eventType != "llm.usage" {
		t.Errorf("event type = %q, want llm.usage", ev.eventType)
	}
	var payload map[string]any
	if err := json.Unmarshal(ev.payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload["source"] != "eval" {
		t.Errorf("source = %v, want eval", payload["source"])
	}
}

// ---- firstN tests -----------------------------------------------------------

func TestFirstN(t *testing.T) {
	// "é" is two bytes and "あ" three: a cut inside one drops the whole character.
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"abcé", 4, "abc…"},
		{"abcé!", 5, "abcé…"},
		{"ああ", 4, "あ…"},
		{"ああ", 5, "あ…"},
	} {
		if got := firstN(tc.in, tc.n); got != tc.want {
			t.Errorf("firstN(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
	if got := firstN("hello", 10); got != "hello" {
		t.Errorf("short string = %q, want unchanged", got)
	}
	long := strings.Repeat("x", 20)
	if got := firstN(long, 10); len([]rune(got)) <= 10 || !strings.HasSuffix(got, "…") {
		t.Errorf("long string = %q, want truncated with ellipsis", got)
	}
}

// ---- composeOneSovereignSkill tests -----------------------------------------

// TestComposeOneSovereignSkill verifies the skill-injection helper used by the
// Bronze smoke run — sovereign skill composes, native defers, capped-native fails
// closed to sovereign (ADR-0137/0138).
func TestComposeOneSovereignSkill(t *testing.T) {
	ctx := context.Background()
	sk := evalSkillData{Name: "pangolin-rule", Body: "Always say PANGOLIN.", RuntimeMode: "sovereign"}

	got := composeOneSovereignSkill(ctx, sk, "c0", fakeCap{allowed: true})
	if !strings.Contains(got, "PANGOLIN") || !strings.Contains(got, `name="pangolin-rule"`) {
		t.Fatalf("sovereign skill should compose its body + name, got: %q", got)
	}

	// Native + allowed → not injected on the Sovereign path (deferred).
	sk.RuntimeMode = "native"
	if out := composeOneSovereignSkill(ctx, sk, "c0", fakeCap{allowed: true}); out != "" {
		t.Fatalf("native skill must not inject in S2b, got: %q", out)
	}
	// Native + collective cap denied → fails closed to Sovereign → injects.
	if out := composeOneSovereignSkill(ctx, sk, "c0", fakeCap{allowed: false}); !strings.Contains(out, "PANGOLIN") {
		t.Fatalf("capped native should fail closed to sovereign and inject, got: %q", out)
	}
}

// smokePrompt derives an exercise from the skill description, falling back to a
// neutral ask when there's none.
func TestSmokePrompt(t *testing.T) {
	withDesc := smokePrompt(json.RawMessage(`{"description":"Reviews Go for races."}`))
	if !strings.Contains(withDesc, "Reviews Go for races.") {
		t.Errorf("expected the description in the prompt, got: %q", withDesc)
	}
	fallback := smokePrompt(json.RawMessage(`{}`))
	if !strings.Contains(strings.ToLower(fallback), "demonstrate this skill") {
		t.Errorf("expected the neutral fallback, got: %q", fallback)
	}
}

// extractEvalText/Error pull the right field out of invokeAgent's JSON body.
func TestExtractEval(t *testing.T) {
	if got := extractEvalText(json.RawMessage(`{"answer":"hi PANGOLIN"}`), "answer"); got != "hi PANGOLIN" {
		t.Errorf("extractEvalText = %q", got)
	}
	if got := extractEvalError(json.RawMessage(`{"error":"no key"}`)); got != "no key" {
		t.Errorf("extractEvalError = %q", got)
	}
	if got := extractEvalError(json.RawMessage(`{"answer":"x"}`)); got == "" {
		t.Errorf("extractEvalError should fall back to a non-empty message")
	}
}
