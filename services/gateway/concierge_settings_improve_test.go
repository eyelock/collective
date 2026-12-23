package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeConciergeSettingsReader struct {
	view *conciergeSettingsView
	err  error
}

func (f *fakeConciergeSettingsReader) Get(_ context.Context, _ string) (*conciergeSettingsView, error) {
	return f.view, f.err
}

func conciergeImproveServer(reader conciergeSettingsReader) *server {
	return &server{
		logger:            quietLogger(),
		collectives:       happyResolver(),
		llm:               nopLLM,
		outbox:            &fakeOutboxStore{},
		conciergeSettings: reader,
	}
}

func conciergeImproveReq() *http.Request {
	return ctxReq(http.MethodPost, "/v1/me/concierge-settings/improve", "", vCaller, vSlug, nil)
}

func TestHandleImproveConciergePrompt(t *testing.T) {
	t.Run("registry lookup fails → 502", func(t *testing.T) {
		s := conciergeImproveServer(&fakeConciergeSettingsReader{err: errors.New("registry unreachable")})
		rec := httptest.NewRecorder()
		s.handleImproveConciergePrompt(rec, conciergeImproveReq())
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("HTTP %d, want 502: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("no bio set → 400", func(t *testing.T) {
		s := conciergeImproveServer(&fakeConciergeSettingsReader{view: &conciergeSettingsView{Bio: ""}})
		rec := httptest.NewRecorder()
		s.handleImproveConciergePrompt(rec, conciergeImproveReq())
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("HTTP %d, want 400: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("nopLLM returns no candidates → 502", func(t *testing.T) {
		s := conciergeImproveServer(&fakeConciergeSettingsReader{
			view: &conciergeSettingsView{Bio: "I'm an operator, a disco dancer."},
		})
		rec := httptest.NewRecorder()
		s.handleImproveConciergePrompt(rec, conciergeImproveReq())
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("HTTP %d, want 502 (nopLLM yields no candidates): %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("working LLM returns 200 with candidates", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"type":"message","content":[{"type":"text","text":"{\"candidates\":[\"Be terse.\",\"Prefer bullet points.\"]}"}],"model":"test-model","usage":{"input_tokens":10,"output_tokens":5}}`))
		}))
		defer ts.Close()

		s := conciergeImproveServer(&fakeConciergeSettingsReader{
			view: &conciergeSettingsView{Bio: "I'm an operator, a disco dancer."},
		})
		s.llm = &LLMClient{APIKey: "test-key", Endpoint: ts.URL, HTTP: ts.Client()}

		rec := httptest.NewRecorder()
		s.handleImproveConciergePrompt(rec, conciergeImproveReq())
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Be terse.") {
			t.Errorf("response should carry the candidates, got: %s", rec.Body.String())
		}
	})

	t.Run("LLM error surfaces as 502, not a panic", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"try again"}}`))
		}))
		defer ts.Close()

		s := conciergeImproveServer(&fakeConciergeSettingsReader{
			view: &conciergeSettingsView{Bio: "I'm an operator, a disco dancer."},
		})
		s.llm = &LLMClient{APIKey: "test-key", Endpoint: ts.URL, HTTP: ts.Client()}

		rec := httptest.NewRecorder()
		s.handleImproveConciergePrompt(rec, conciergeImproveReq())
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("HTTP %d, want 502: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestImproveConciergePromptPrompt(t *testing.T) {
	p := improveConciergePromptPrompt("I'm an operator, a disco dancer.")
	if !strings.Contains(p, "I'm an operator, a disco dancer.") {
		t.Errorf("prompt should include the bio verbatim, got: %s", p)
	}
	if !strings.Contains(p, `"candidates"`) {
		t.Errorf("prompt should request the candidates JSON shape, got: %s", p)
	}
}
