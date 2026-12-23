package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/adapters/channels"
	"github.com/eyelock/collective/libs/auth"
)

// dispatchDelivery is the notifier→gateway hop (ADR-0122). The DB drain loop
// around it is E2E-owned (ADR-0036); this covers the HTTP/verdict mapping.
func TestDispatchDelivery_OK(t *testing.T) {
	var gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	signer, _ := auth.GenerateSigner("http://gw.local")

	status, err := dispatchDelivery(context.Background(), srv.URL, signer, deliverPayload{
		CollectiveID: "c0", IntegrationID: "i1", Adapter: "slack", Address: "C1",
	})
	if status != channels.StatusOK || err != nil {
		t.Fatalf("got (%q,%v), want ok", status, err)
	}
	if !strings.HasPrefix(gotAuth, "Bearer ") {
		t.Errorf("missing bearer call-token: %q", gotAuth)
	}
	if !strings.Contains(gotBody, `"adapter":"slack"`) {
		t.Errorf("body missing adapter: %s", gotBody)
	}
}

func TestDispatchDelivery_HTTPErrorRetries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	signer, _ := auth.GenerateSigner("http://gw.local")
	status, err := dispatchDelivery(context.Background(), srv.URL, signer, deliverPayload{CollectiveID: "c0"})
	if status != channels.StatusRetry || err == nil {
		t.Fatalf("got (%q,%v), want retry+err", status, err)
	}
}

func TestDispatchDelivery_VerdictWithError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"permanent_failure","error":"channel_not_found"}`))
	}))
	defer srv.Close()
	signer, _ := auth.GenerateSigner("http://gw.local")
	status, err := dispatchDelivery(context.Background(), srv.URL, signer, deliverPayload{CollectiveID: "c0"})
	if status != channels.StatusPermanentFailure {
		t.Fatalf("status = %q, want permanent_failure", status)
	}
	if err == nil || !strings.Contains(err.Error(), "channel_not_found") {
		t.Errorf("err = %v, want channel_not_found", err)
	}
}
