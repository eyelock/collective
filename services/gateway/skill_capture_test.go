package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func captureServer(loader evalSkillLoader, llm *LLMClient, ob *fakeOutboxStore) *server {
	return allowSkill(&server{
		logger:      quietLogger(),
		collectives: happyResolver(),
		evalLoader:  loader,
		llm:         llm,
		outbox:      ob,
	})
}

func captureReq(body string) *http.Request {
	return ctxReq(http.MethodPost, "/v1/skills/draft-from-transcript", body, vCaller, vSlug, nil)
}

// availableLLM returns a fake platform LLM whose Complete() yields non-empty text.
func availableLLM() *LLMClient {
	llm := clientWithProvider(&fakeLLMProvider{vendor: anthropicVendor})
	llm.APIKey = "plat" // APIKey set → Available()==true
	return llm
}

func TestHandleDraftFromTranscript(t *testing.T) {
	const skillID = "00000000-0000-0000-0000-000000000099"

	t.Run("invalid JSON body → 400", func(t *testing.T) {
		s := captureServer(fakeEvalLoader{}, nopLLM, &fakeOutboxStore{})
		rec := httptest.NewRecorder()
		s.handleDraftFromTranscript(rec, captureReq(`not json`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("LLM error → 502", func(t *testing.T) {
		llm := clientWithProvider(&fakeLLMProvider{vendor: anthropicVendor, err: errors.New("overloaded")})
		llm.APIKey = "plat"
		s := captureServer(fakeEvalLoader{}, llm, &fakeOutboxStore{})
		rec := httptest.NewRecorder()
		s.handleDraftFromTranscript(rec, captureReq(`{"transcript":"t","mode":"new"}`))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
	})

	t.Run("empty model reply → 502", func(t *testing.T) {
		llm := clientWithProvider(&fakeLLMProvider{vendor: anthropicVendor,
			resp: &LLMResponse{Vendor: anthropicVendor, Text: "   ", Model: "m", Tokens: LLMTokenUsage{Input: 1, Output: 1, Total: 2}}})
		llm.APIKey = "plat"
		s := captureServer(fakeEvalLoader{}, llm, &fakeOutboxStore{})
		rec := httptest.NewRecorder()
		s.handleDraftFromTranscript(rec, captureReq(`{"transcript":"t","mode":"new"}`))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
	})

	t.Run("empty transcript → 400", func(t *testing.T) {
		s := captureServer(fakeEvalLoader{}, nopLLM, &fakeOutboxStore{})
		rec := httptest.NewRecorder()
		s.handleDraftFromTranscript(rec, captureReq(`{"transcript":"   ","mode":"new"}`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("unknown mode → 400", func(t *testing.T) {
		s := captureServer(fakeEvalLoader{}, nopLLM, &fakeOutboxStore{})
		rec := httptest.NewRecorder()
		s.handleDraftFromTranscript(rec, captureReq(`{"transcript":"t","mode":"sideways"}`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("append without a valid skill_id → 400", func(t *testing.T) {
		s := captureServer(fakeEvalLoader{}, nopLLM, &fakeOutboxStore{})
		rec := httptest.NewRecorder()
		s.handleDraftFromTranscript(rec, captureReq(`{"transcript":"t","mode":"append","skill_id":"nope"}`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("append when skill not found → 404", func(t *testing.T) {
		s := captureServer(fakeEvalLoader{ok: false}, nopLLM, &fakeOutboxStore{})
		rec := httptest.NewRecorder()
		s.handleDraftFromTranscript(rec, captureReq(`{"transcript":"t","mode":"append","skill_id":"`+skillID+`"}`))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("new drafts content and bills capture on the eval source (no skill_id)", func(t *testing.T) {
		ob := &fakeOutboxStore{}
		s := captureServer(fakeEvalLoader{}, availableLLM(), ob)
		rec := httptest.NewRecorder()
		s.handleDraftFromTranscript(rec, captureReq(`{"transcript":"### You\n\nhi","mode":"new"}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
		var resp struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Content == "" {
			t.Fatalf("expected non-empty content, got %s", rec.Body.String())
		}
		p := assertOneCaptureUsage(t, ob)
		if p["skill_id"] != "" {
			t.Errorf("new mode must leave skill_id empty (→ NULL), got %v", p["skill_id"])
		}
	})

	t.Run("append drafts an addendum and bills capture with the skill_id", func(t *testing.T) {
		ob := &fakeOutboxStore{}
		sk := evalSkillData{
			ID: skillID, Name: "pangolin-rule", Body: "Always say PANGOLIN.",
			Frontmatter: json.RawMessage(`{"description":"Say PANGOLIN."}`),
		}
		s := captureServer(fakeEvalLoader{data: sk, ok: true}, availableLLM(), ob)
		rec := httptest.NewRecorder()
		s.handleDraftFromTranscript(rec, captureReq(`{"transcript":"t","mode":"append","skill_id":"`+skillID+`"}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
		p := assertOneCaptureUsage(t, ob)
		if p["skill_id"] != skillID {
			t.Errorf("append mode must bill against the skill, skill_id = %v, want %s", p["skill_id"], skillID)
		}
	})
}

// assertOneCaptureUsage asserts exactly one llm.usage event was emitted on the
// eval source bucket with eval_kind="capture" (ADR-0158), and returns its payload.
func assertOneCaptureUsage(t *testing.T, ob *fakeOutboxStore) map[string]any {
	t.Helper()
	if len(ob.events) != 1 {
		t.Fatalf("want 1 outbox event, got %d", len(ob.events))
	}
	if ob.events[0].eventType != "llm.usage" {
		t.Fatalf("eventType = %q, want llm.usage", ob.events[0].eventType)
	}
	var p map[string]any
	if err := json.Unmarshal(ob.events[0].payload, &p); err != nil {
		t.Fatalf("payload unmarshal: %v", err)
	}
	if p["source"] != "eval" {
		t.Errorf("source = %v, want eval (capture bills on the eval bucket)", p["source"])
	}
	if p["eval_kind"] != "capture" {
		t.Errorf("eval_kind = %v, want capture", p["eval_kind"])
	}
	return p
}
