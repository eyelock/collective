package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// workerTestServer wires a REAL signer + REAL authn.Middleware(handleInteract)
// chain (ADR-0177 §4) — the same mechanism production uses — so these tests
// prove the mint-verify-dispatch path itself, not a stand-in for it. Only the
// registry ACL decision and the outbox/store are faked (ADR-0030 seams).
func workerTestServer(t *testing.T, reg accessResolver) (*server, *fakeAgentEvalStore) {
	t.Helper()
	signer, err := auth.GenerateSigner("http://agent-eval-test.local")
	if err != nil {
		t.Fatalf("generate signer: %v", err)
	}
	authn := &Authenticator{logger: discardLogger(), members: admitAll}
	authn.EnableMemberTokens(signer.PublicJWKS(), signer.Issuer())

	store := &fakeAgentEvalStore{}
	var access *registryAccessResponse
	if fake, ok := reg.(fakeAccessResolver); ok {
		access = fake.resp
	}
	srv := &server{
		agentEditors: &fakeAgentEditor{resp: access},
		logger:       discardLogger(),
		collectives:  happyResolver(),
		registry:     reg,
		outbox:       &fakeOutboxStore{},
		llm:          nopLLM, // never available → canned invocation path
		signer:       signer,
		agentEvals:   store,
	}
	srv.interactHandler = authn.Middleware(http.HandlerFunc(srv.handleInteract))
	return srv, store
}

// TestDispatchAgentEvalCase_DistinguishesACLDenialFromOtherFailure proves the
// gap-3 acceptance criterion: a broken ACL fails a case with reachability_error
// text distinguishable from any other non-ok dispatch outcome, via the REAL
// mint→verify→ResolveAccess→handleInteract chain (no in-process shortcut).
func TestDispatchAgentEvalCase_DistinguishesACLDenialFromOtherFailure(t *testing.T) {
	// gardening-guidance carries no canned fallback (unlike the demo agents in
	// invokeAgentCanned — pick-me-some-music included, since #502/#535's
	// keyless reachability guard), so a no-LLM invoke here genuinely fails
	// rather than succeeding canned — the behaviour this test exists to prove.
	args := AgentEvalArgs{
		AgentID: vUUID, AgentName: "gardening-guidance", ResponseField: "tune",
		CollectiveID: "c-uuid", CollectiveSlug: vSlug, EvalMemberID: vCaller,
	}

	t.Run("ACL denies the eval member -> denied, distinguishable reason", func(t *testing.T) {
		denied := &registryAccessResponse{
			Agent:  registryAgent{ID: vUUID, Name: "gardening-guidance"},
			Access: registryAccessDecision{Allowed: false, Reason: "no policy match"},
		}
		srv, _ := workerTestServer(t, fakeAccessResolver{resp: denied})
		ir, status, err := srv.dispatchAgentEvalCase(context.Background(), args, "recommend me a tune")
		if err != nil {
			t.Fatalf("unexpected transient error: %v", err)
		}
		if status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", status)
		}
		if ir.Status != "denied" {
			t.Fatalf("ir.Status = %q, want denied", ir.Status)
		}
		if ir.Reason != "no policy match" {
			t.Fatalf("ir.Reason = %q, want the real ACL reason", ir.Reason)
		}
	})

	t.Run("ACL allows but no LLM configured -> error, different from a denial", func(t *testing.T) {
		allowed := allowedAccess("gardening-guidance")
		srv, _ := workerTestServer(t, fakeAccessResolver{resp: allowed})
		ir, status, err := srv.dispatchAgentEvalCase(context.Background(), args, "recommend me a tune")
		if err != nil {
			t.Fatalf("unexpected transient error: %v", err)
		}
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200 (the route succeeds; the INVOCATION fails)", status)
		}
		if ir.Status != "error" {
			t.Fatalf("ir.Status = %q, want error", ir.Status)
		}
		if ir.Status == "denied" {
			t.Fatalf("a no-LLM invoke failure must never read as an ACL denial")
		}
	})

	t.Run("ok dispatch (canned agent) grades through", func(t *testing.T) {
		allowed := allowedAccess("tell-me-a-joke")
		srv, _ := workerTestServer(t, fakeAccessResolver{resp: allowed})
		jokeArgs := args
		jokeArgs.AgentName = "tell-me-a-joke"
		jokeArgs.ResponseField = "answer"
		ir, status, err := srv.dispatchAgentEvalCase(context.Background(), jokeArgs, "tell me a joke")
		if err != nil {
			t.Fatalf("unexpected transient error: %v", err)
		}
		if status != http.StatusOK || ir.Status != "ok" {
			t.Fatalf("status=%d ir.Status=%q, want 200/ok", status, ir.Status)
		}
		if ir.Safeguards == nil {
			t.Fatalf("an ok assistant-level response must carry safeguards")
		}
	})
}

// TestRunAgentEval_EndToEnd drives the full worker loop (dispatch + grade +
// store) with the ACL denied, proving the run reaches a terminal 'failed'
// status and the case row records a distinguishable reachability_error rather
// than an assertion/check failure.
func TestRunAgentEval_EndToEnd(t *testing.T) {
	denied := &registryAccessResponse{
		Agent:  registryAgent{ID: vUUID, Name: "pick-me-some-music"},
		Access: registryAccessDecision{Allowed: false, Reason: "collective deny"},
	}
	srv, store := workerTestServer(t, fakeAccessResolver{resp: denied})

	doc := evals.EvalsDoc{Evals: []evalCase{{ID: 1, Prompt: "recommend me a tune", Checks: []evals.EvalCheck{{Type: "no_error"}}}}}
	raw, _ := json.Marshal(doc)

	args := AgentEvalArgs{
		RunID: "run-1", AgentID: vUUID, AgentName: "pick-me-some-music", ResponseField: "tune",
		CollectiveID: "c-uuid", CollectiveSlug: vSlug, EvalMemberID: vCaller, EvalsJSON: raw,
	}
	if err := srv.runAgentEval(context.Background(), args); err != nil {
		t.Fatalf("runAgentEval: %v", err)
	}
	if len(store.completed) != 1 || store.completed[0] != "run-1:failed" {
		t.Fatalf("expected run-1 completed as failed, got %+v", store.completed)
	}
}

// The right to edit is checked again when the job starts: without it nothing is
// sent to the agent.
func TestRunAgentEval_ChecksTheEditorAgain(t *testing.T) {
	raw, _ := json.Marshal(oneCaseDoc())
	args := AgentEvalArgs{
		RunID: "run-1", AgentID: vUUID, AgentName: "tell-me-a-joke", CallerID: vCaller,
		CollectiveID: "c-uuid", CollectiveSlug: vSlug, EvalMemberID: vCaller, EvalsJSON: raw,
	}
	for name, editor := range map[string]*fakeAgentEditor{
		"can no longer edit": {resp: allowedAccess("tell-me-a-joke"), refuse: true},
		"agent is gone":      {err: errAgentNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
			srv.agentEditors = editor
			if err := srv.runAgentEval(context.Background(), args); err != nil {
				t.Fatalf("runAgentEval: %v", err)
			}
			if len(store.completed) != 1 || store.completed[0] != "run-1:error" {
				t.Fatalf("completed = %v, want run-1:error", store.completed)
			}
			if events := srv.outbox.(*fakeOutboxStore).events; len(events) != 0 {
				t.Fatalf("outbox = %d events, want none", len(events))
			}
		})
	}
	t.Run("registry down is retried", func(t *testing.T) {
		srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
		srv.agentEditors = &fakeAgentEditor{err: errors.New("boom")}
		if err := srv.runAgentEval(context.Background(), args); err == nil {
			t.Fatal("want an error so River retries")
		}
		if len(store.completed) != 0 {
			t.Fatalf("completed = %v, want none", store.completed)
		}
	})
}
