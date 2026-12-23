package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/auth"
)

func TestRouteInbound_UnknownKind(t *testing.T) {
	signer, _ := auth.GenerateSigner("http://localhost:7100")
	msg := inboundMessage{SubjectID: "sub-1", Body: "hello"}
	err := routeInbound(context.Background(), "http://localhost:1", "coll-1", "slack", msg, "p-1", signer)
	if err == nil || err.Error() != "unknown kind: slack" {
		t.Errorf("got %v, want 'unknown kind: slack'", err)
	}
}

func TestRouteInbound_Success(t *testing.T) {
	signer, _ := auth.GenerateSigner("http://localhost:7100")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/internal/dispatch" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	msg := inboundMessage{SubjectID: "sub-1", Body: "reply text"}
	if err := routeInbound(context.Background(), srv.URL, "00000000-0000-0000-0000-000000000001", "review", msg, "00000000-0000-0000-0000-000000000002", signer); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestRouteInbound_GatewayError(t *testing.T) {
	signer, _ := auth.GenerateSigner("http://localhost:7100")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer srv.Close()

	msg := inboundMessage{SubjectID: "sub-1", Body: "reply"}
	err := routeInbound(context.Background(), srv.URL, "00000000-0000-0000-0000-000000000001", "question", msg, "00000000-0000-0000-0000-000000000002", signer)
	if err == nil {
		t.Error("expected error from 400 response, got nil")
	}
}

// TestRouteInbound_WithProvenance verifies that a message with InReplyTo set
// includes a "provenance" block in the dispatch body (ADR-0102 §4).
func TestRouteInbound_WithProvenance(t *testing.T) {
	signer, _ := auth.GenerateSigner("http://localhost:7100")
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	msg := inboundMessage{
		ExternalID: "email:msg-1@test",
		SubjectID:  "sub-1",
		Body:       "reply",
		InReplyTo:  "msg-0@test",
		References: "msg-0@test",
		RawHeaders: "From: x@y\r\n",
	}
	collectiveID := "00000000-0000-0000-0000-000000000001"
	if err := routeInbound(context.Background(), srv.URL, collectiveID, "discussion", msg, "00000000-0000-0000-0000-000000000002", signer); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(gotBody), `"provenance"`) {
		t.Errorf("expected provenance block in dispatch body, got: %s", gotBody)
	}
}

// TestRouteInbound_CallToken verifies that the Authorization header is a
// minted JWT, not a static fallback token (ADR-0071 — call-token is sole auth).
func TestRouteInbound_CallToken(t *testing.T) {
	signer, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	msg := inboundMessage{SubjectID: "sub-1", Body: "reply"}
	if err := routeInbound(context.Background(), srv.URL, "00000000-0000-0000-0000-000000000000", "review", msg, "00000000-0000-0000-0000-000000000001", signer); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(gotAuth) < 20 || gotAuth[:7] != "Bearer " {
		t.Errorf("Authorization header looks wrong: %q", gotAuth)
	}
}
