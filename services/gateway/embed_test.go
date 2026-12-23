package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func vec(n int) []float32 { return make([]float32, n) }

func embedServer(t *testing.T, store fakeLLMDispatchStore, fp *fakeLLMProvider) (*server, *fakeOutboxStore) {
	t.Helper()
	ob := &fakeOutboxStore{}
	return &server{
		logger:      quietLogger(),
		outbox:      ob,
		llmDispatch: store,
		llm:         &LLMClient{Vendor: anthropicVendor, Model: defaultModel, providers: map[string]LLMProvider{openAIVendor: fp}},
	}, ob
}

var embSmall = LLMModel{Vendor: openAIVendor, Model: "text-embedding-3-small", Capability: "embeddings", Dimensions: 1536}

func TestEmbedMetered_ReturnsCatalogueWidthAndLedgerRow(t *testing.T) {
	fp := &fakeLLMProvider{vendor: openAIVendor, embedVecs: [][]float32{vec(1536), vec(1536)}, embedTokens: 42}
	store := fakeLLMDispatchStore{
		models: []LLMModel{embSmall},
		keys:   map[string]struct{ key, src string }{openAIVendor: {"byok", keySourcePartner}},
	}
	s, ob := embedServer(t, store, fp)
	got, err := s.embedMetered(context.Background(), "c1", "caller-1", openAIVendor, "text-embedding-3-small", []string{"a", "b"})
	if err != nil {
		t.Fatalf("embedMetered: %v", err)
	}
	if len(got.Vectors) != 2 || len(got.Vectors[0]) != 1536 {
		t.Fatalf("vectors = %d x %d, want 2 x 1536", len(got.Vectors), len(got.Vectors[0]))
	}
	if fp.gotEmbed.APIKey != "byok" {
		t.Errorf("paid with %q, want the partner key", fp.gotEmbed.APIKey)
	}
	if len(ob.events) != 1 || ob.events[0].eventType != "llm.usage" {
		t.Fatalf("events = %+v, want one llm.usage", ob.events)
	}
	var p map[string]any
	_ = json.Unmarshal(ob.events[0].payload, &p)
	if p["key_source"] != keySourcePartner || p["model"] != "text-embedding-3-small" || p["input_tokens"] != float64(42) || p["output_tokens"] != float64(0) {
		t.Errorf("ledger payload = %v", p)
	}
}

func TestEmbedMetered_WidthMismatchFailsAndIsNotMetered(t *testing.T) {
	fp := &fakeLLMProvider{vendor: openAIVendor, embedVecs: [][]float32{vec(8)}}
	store := fakeLLMDispatchStore{models: []LLMModel{embSmall}, keys: map[string]struct{ key, src string }{openAIVendor: {"k", keySourcePlatform}}}
	s, ob := embedServer(t, store, fp)
	if _, err := s.embedMetered(context.Background(), "c1", "p", openAIVendor, "text-embedding-3-small", []string{"a"}); err == nil || !strings.Contains(err.Error(), "width") {
		t.Fatalf("err = %v, want a width error", err)
	}
	if len(ob.events) != 0 {
		t.Errorf("a failed call was metered: %+v", ob.events)
	}
}

func TestEmbedMetered_RefusesChatModelAndMissingKey(t *testing.T) {
	fp := &fakeLLMProvider{vendor: openAIVendor}
	chat := LLMModel{Vendor: openAIVendor, Model: "gpt-5-mini", Capability: "chat"}
	s, _ := embedServer(t, fakeLLMDispatchStore{models: []LLMModel{chat, embSmall}}, fp)
	if _, err := s.embedMetered(context.Background(), "c1", "p", openAIVendor, "gpt-5-mini", []string{"a"}); err == nil {
		t.Error("a chat model was embedded with")
	}
	if _, err := s.embedMetered(context.Background(), "c1", "p", openAIVendor, "text-embedding-3-small", []string{"a"}); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Errorf("err = %v, want a missing-key error", err)
	}
}

func TestEmbedMetered_ProviderErrorPropagates(t *testing.T) {
	fp := &fakeLLMProvider{vendor: openAIVendor, embedErr: errors.New("boom")}
	store := fakeLLMDispatchStore{models: []LLMModel{embSmall}, keys: map[string]struct{ key, src string }{openAIVendor: {"k", keySourcePlatform}}}
	s, ob := embedServer(t, store, fp)
	if _, err := s.embedMetered(context.Background(), "c1", "p", openAIVendor, "text-embedding-3-small", []string{"a"}); err == nil {
		t.Fatal("expected error")
	}
	if len(ob.events) != 0 {
		t.Errorf("failed call metered: %+v", ob.events)
	}
}

func TestOpenAIProvider_Embed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("bad request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var in struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Model != "text-embedding-3-small" || len(in.Input) != 2 {
			t.Errorf("body = %+v", in)
		}
		// Return out of order to prove the adapter honours "index".
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "text-embedding-3-small",
			"data": []any{
				map[string]any{"index": 1, "embedding": []float32{2, 2}},
				map[string]any{"index": 0, "embedding": []float32{1, 1}},
			},
			"usage": map[string]any{"prompt_tokens": 7},
		})
	}))
	defer srv.Close()
	p := newOpenAIProvider(srv.URL+"/v1/chat/completions", srv.Client())
	got, err := p.Embed(context.Background(), EmbedRequest{Model: "text-embedding-3-small", APIKey: "sk-test", Inputs: []string{"a", "b"}})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if got.InputTokens != 7 || got.Vectors[0][0] != 1 || got.Vectors[1][0] != 2 {
		t.Errorf("got %+v", got)
	}
}

func TestOpenAIProvider_EmbedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key","type":"authentication_error"}}`))
	}))
	defer srv.Close()
	p := newOpenAIProvider(srv.URL+"/v1/chat/completions", srv.Client())
	_, err := p.Embed(context.Background(), EmbedRequest{Model: "m", APIKey: "k", Inputs: []string{"a"}})
	if !isBillingOrAuthError(err) {
		t.Errorf("err = %v, want a classified auth error", err)
	}
}

func TestAnthropicProvider_EmbedUnsupported(t *testing.T) {
	_, err := newAnthropicProvider("", nil).Embed(context.Background(), EmbedRequest{})
	if !errors.Is(err, errEmbeddingsUnsupported) {
		t.Errorf("err = %v", err)
	}
}

func TestHandleRetireLLMModel_RefusedWhileAnIndexUsesIt(t *testing.T) {
	id := uuid.New()
	retired := map[uuid.UUID]bool{}
	store := fakeLLMDispatchStore{retiredIDs: retired, embeddingInUse: map[uuid.UUID]bool{id: true}}
	s := modelActionServer(store, true)
	rec := httptest.NewRecorder()
	s.handleRetireLLMModel(rec, ctxReq(http.MethodPost, "/x", "", "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409, body=%s", rec.Code, rec.Body.String())
	}
	if retired[id] {
		t.Error("model was retired despite an index using it")
	}
}
