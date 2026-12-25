package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/auth"
)

type fakeInboundStore struct {
	claimed    bool
	claimErr   error
	sender     string
	collective string
	senderErr  error
	kind       string
	kindErr    error

	finCalled                                bool
	finStatus, finReason, finSender, finColl string
}

func (f *fakeInboundStore) ClaimInbound(_ context.Context, _ inboundMessage) (bool, error) {
	return f.claimed, f.claimErr
}
func (f *fakeInboundStore) LookupSender(_ context.Context, _, _, _ string) (string, string, error) {
	return f.sender, f.collective, f.senderErr
}
func (f *fakeInboundStore) LookupSubjectKind(_ context.Context, _, _ string) (string, error) {
	return f.kind, f.kindErr
}
func (f *fakeInboundStore) FinalizeInbound(_ context.Context, _ inboundMessage, status, reason, sender, coll string) (string, string) {
	f.finCalled = true
	f.finStatus, f.finReason, f.finSender, f.finColl = status, reason, sender, coll
	return status, reason
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestProcessInbound(t *testing.T) {
	signer, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	msg := replyFrom(t, signer, inboundMessage{ExternalID: "email:1", Source: "email", From: "sam@x.io", SubjectID: replyThread}, "p-1")

	tests := []struct {
		name       string
		store      *fakeInboundStore
		msg        inboundMessage
		wantStatus string
		wantReason string
		wantFinal  bool
		noSigner   bool
	}{
		{
			name:       "claim error short-circuits",
			store:      &fakeInboundStore{claimErr: errors.New("db down")},
			msg:        msg,
			wantStatus: "error",
			wantReason: "claim failed: db down",
		},
		{
			name:       "not claimed is a duplicate",
			store:      &fakeInboundStore{claimed: false},
			msg:        msg,
			wantStatus: "duplicate",
			wantReason: "already processed",
		},
		{
			name:       "missing subject id rejected",
			store:      &fakeInboundStore{claimed: true},
			msg:        inboundMessage{ExternalID: "email:2", Source: "email", From: "sam@x.io"},
			wantStatus: "rejected",
			wantReason: "missing X-Collective-Subject-ID header or reply address",
			wantFinal:  true,
		},
		{
			name:       "subject id that is not an id rejected",
			store:      &fakeInboundStore{claimed: true},
			msg:        inboundMessage{ExternalID: "email:3", Source: "email", From: "sam@x.io", SubjectID: "null"},
			wantStatus: "rejected",
			wantReason: "X-Collective-Subject-ID is not a valid id",
			wantFinal:  true,
		},
		{
			name:       "sender not enrolled rejected",
			store:      &fakeInboundStore{claimed: true, senderErr: errors.New("no rows")},
			msg:        msg,
			wantStatus: "rejected",
			wantReason: "sender not enrolled: sam@x.io",
			wantFinal:  true,
		},
		{
			name:       "unknown subject rejected",
			store:      &fakeInboundStore{claimed: true, sender: "p-1", collective: "c0", kind: "unknown"},
			msg:        msg,
			wantStatus: "rejected",
			wantReason: "subject_id not found in this collective",
			wantFinal:  true,
		},
		{
			name:       "subject lookup error rejected",
			store:      &fakeInboundStore{claimed: true, sender: "p-1", collective: "c0", kindErr: errors.New("boom")},
			msg:        msg,
			wantStatus: "rejected",
			wantReason: "subject_id not found in this collective",
			wantFinal:  true,
		},
		{
			// nil signer at dispatch stage → fail-closed error (ADR-0071).
			name:       "nil signer → dispatch error",
			store:      &fakeInboundStore{claimed: true, sender: "p-1", collective: "c0", kind: "review"},
			msg:        msg,
			wantStatus: "error",
			wantReason: "dispatch error: call-token signer not configured",
			wantFinal:  true,
			noSigner:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			use := signer
			if tt.noSigner {
				use = nil
			}
			status, reason := processInbound(context.Background(), discardLogger(), tt.store, tt.msg, "", use, testMailbox())
			if status != tt.wantStatus || reason != tt.wantReason {
				t.Errorf("processInbound = (%q,%q), want (%q,%q)", status, reason, tt.wantStatus, tt.wantReason)
			}
			if tt.store.finCalled != tt.wantFinal {
				t.Errorf("FinalizeInbound called = %v, want %v", tt.store.finCalled, tt.wantFinal)
			}
		})
	}
}

// Attribution (sender, collective) is captured even on rejected paths that
// short-circuit before dispatch.
func TestProcessInbound_PassesAttributionOnRejectedPath(t *testing.T) {
	store := &fakeInboundStore{claimed: true, sender: "p-1", collective: "c0", kind: "unknown"}
	signer, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	msg := replyFrom(t, signer, inboundMessage{ExternalID: "email:9", Source: "email", From: "sam@x.io", SubjectID: replyThread}, "p-1")
	processInbound(context.Background(), discardLogger(), store, msg, "", signer, testMailbox())
	if store.finSender != "p-1" || store.finColl != "c0" {
		t.Errorf("finalize attribution = (%q,%q), want (p-1,c0)", store.finSender, store.finColl)
	}
	if store.finStatus != "rejected" {
		t.Errorf("finalize status = %q, want rejected", store.finStatus)
	}
}

// With a signer configured, a successful dispatch finalises "processed"/"dispatched"
// and sends the verified sender as caller_partner (ADR-0071).
func TestProcessInbound_DispatchesToGateway(t *testing.T) {
	signer, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}

	var gotPath, gotAuth string
	var gotBody map[string]any
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer gw.Close()

	store := &fakeInboundStore{claimed: true, sender: "p-1", collective: "c0", kind: "question"}
	msg := replyFrom(t, signer, inboundMessage{ExternalID: "email:9", Source: "email", From: "sam@x.io", SubjectID: replyThread, Body: "my answer"}, "p-1")
	status, reason := processInbound(context.Background(), discardLogger(), store, msg, gw.URL, signer, testMailbox())

	if status != "processed" || reason != "dispatched" {
		t.Errorf("got (%q,%q), want (processed, dispatched)", status, reason)
	}
	if gotPath != "/v1/internal/dispatch" {
		t.Errorf("path = %q", gotPath)
	}
	// Auth header must be a JWT, not a static token.
	if !strings.HasPrefix(gotAuth, "Bearer ") || len(gotAuth) < 30 {
		t.Errorf("auth = %q, want Bearer <JWT>", gotAuth)
	}
	if gotBody["caller_partner"] != "p-1" || gotBody["kind"] != "question" || gotBody["subject_id"] != replyThread {
		t.Errorf("dispatch body = %v", gotBody)
	}
}

// A gateway error on dispatch surfaces as "error" with the reason recorded.
func TestProcessInbound_DispatchFailureRecorded(t *testing.T) {
	signer, _ := auth.GenerateSigner("http://localhost:7100")
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer gw.Close()

	store := &fakeInboundStore{claimed: true, sender: "p-1", collective: "c0", kind: "review"}
	msg := replyFrom(t, signer, inboundMessage{ExternalID: "email:1", Source: "email", From: "sam@x.io", SubjectID: replyThread, Body: "reply"}, "p-1")
	status, reason := processInbound(context.Background(), discardLogger(), store, msg, gw.URL, signer, testMailbox())
	if status != "error" || !strings.Contains(reason, "dispatch failed") {
		t.Errorf("got (%q,%q), want error/dispatch failed", status, reason)
	}
}

// A failed update of the audit row is reported, not ignored.
func TestFinalizeInbound_FailedUpdateReported(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var logged strings.Builder
	store := pgxInboundStore{pool: pool, logger: slog.New(slog.NewTextHandler(&logged, nil))}

	status, reason := store.FinalizeInbound(context.Background(), inboundMessage{ExternalID: "email:1"}, "rejected", "why", "", "")

	if status != "error" || !strings.HasPrefix(reason, "outcome not recorded: ") {
		t.Errorf("FinalizeInbound = (%q,%q), want error, outcome not recorded", status, reason)
	}
	if !strings.Contains(logged.String(), "inbound outcome not recorded") {
		t.Errorf("log = %q", logged.String())
	}
}
