package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func judgeServer() *server {
	return &server{
		logger:      discardLogger(),
		collectives: happyResolver(),
		llm:         &LLMClient{Vendor: anthropicVendor, Model: defaultModel}, // no APIKey — keyless in tests
	}
}

func TestHandleJudgeExternal_ValidatesRequest(t *testing.T) {
	t.Run("missing assertions -> 400", func(t *testing.T) {
		s := judgeServer()
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodPost, "/v1/evals/judge", `{"output":"a reply"}`, vCaller, vSlug, nil)
		s.handleJudgeExternal(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("missing output -> 400", func(t *testing.T) {
		s := judgeServer()
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodPost, "/v1/evals/judge", `{"assertions":["on task"]}`, vCaller, vSlug, nil)
		s.handleJudgeExternal(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("invalid body -> 400", func(t *testing.T) {
		s := judgeServer()
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodPost, "/v1/evals/judge", `not json`, vCaller, vSlug, nil)
		s.handleJudgeExternal(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("well-formed request but no usable key -> 502, never a silent pass", func(t *testing.T) {
		s := judgeServer()
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodPost, "/v1/evals/judge",
			`{"expected_output":"x","assertions":["on task"],"output":"a reply","eval_kind":"concierge_journey"}`,
			vCaller, vSlug, nil)
		s.handleJudgeExternal(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502 (no key configured), body=%s", rec.Code, rec.Body.String())
		}
	})
}
