package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/eyelock/collective/libs/auth"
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
		agentEvals:   store,
		logger:       discardLogger(),
		collectives:  happyResolver(),
		registry:     reg,
		outbox:       &fakeOutboxStore{},
		llm:          nopLLM, // never available → canned invocation path
		signer:       signer,
	}
	srv.interactHandler = authn.Middleware(http.HandlerFunc(srv.handleInteract))
	return srv, store
}

// TestDispatchAgentEvalCase_DistinguishesARefusalFromOtherFailure: a refused
// dispatch reads apart from any other non-ok outcome, via the REAL
// mint→verify→registry→handleInteract chain (no in-process shortcut).
func TestDispatchAgentEvalCase_DistinguishesARefusalFromOtherFailure(t *testing.T) {
	// gardening-guidance carries no canned fallback, so a no-LLM invoke here
	// genuinely fails rather than succeeding canned.
	args := AgentEvalArgs{
		AgentID: vUUID, AgentName: "gardening-guidance", ResponseField: "tune",
		CollectiveID: "c-uuid", CollectiveSlug: vSlug, CallerID: vCaller,
	}

	t.Run("the runner cannot edit the agent -> denied, with why", func(t *testing.T) {
		srv, _ := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("gardening-guidance")})
		srv.agentEditors = &fakeAgentEditor{resp: allowedAccess("gardening-guidance"), refuse: true}
		ir, status, err := srv.dispatchAgentEvalCase(context.Background(), args, "recommend me a tune", &testRun{})
		if err != nil {
			t.Fatalf("unexpected transient error: %v", err)
		}
		if status != http.StatusForbidden || ir.Status != "denied" || ir.Reason != reasonNotAgentEditor {
			t.Fatalf("status=%d ir=%+v, want 403 denied %q", status, ir, reasonNotAgentEditor)
		}
	})

	t.Run("no LLM configured -> error, different from a denial", func(t *testing.T) {
		srv, _ := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("gardening-guidance")})
		ir, status, err := srv.dispatchAgentEvalCase(context.Background(), args, "recommend me a tune", &testRun{})
		if err != nil {
			t.Fatalf("unexpected transient error: %v", err)
		}
		if status != http.StatusOK || ir.Status != "error" {
			t.Fatalf("status=%d ir.Status=%q, want 200 (the INVOCATION fails) and error", status, ir.Status)
		}
	})

	t.Run("ok dispatch (canned agent) grades through", func(t *testing.T) {
		srv, _ := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
		jokeArgs := args
		jokeArgs.AgentName, jokeArgs.ResponseField = "tell-me-a-joke", "answer"
		ir, status, err := srv.dispatchAgentEvalCase(context.Background(), jokeArgs, "tell me a joke", &testRun{})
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

// A refused case fails the run with a reachability_error rather than an
// assertion or check failure.
func TestRunAgentEval_EndToEnd(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("pick-me-some-music")})
	srv.agentEditors = &gateThenRefuse{resp: allowedAccess("pick-me-some-music")}
	raw, _ := json.Marshal(oneCaseDoc())
	args := AgentEvalArgs{
		RunID: "run-1", AgentID: vUUID, AgentName: "pick-me-some-music", ResponseField: "tune",
		CollectiveID: "c-uuid", CollectiveSlug: vSlug, CallerID: vCaller, EvalsJSON: raw,
	}
	if err := srv.runAgentEval(context.Background(), args); err != nil {
		t.Fatalf("runAgentEval: %v", err)
	}
	if len(store.completed) != 1 || store.completed[0] != "run-1:failed" {
		t.Fatalf("expected run-1 completed as failed, got %+v", store.completed)
	}
	if got := store.cases[1].ReachabilityError; got != "denied: "+reasonNotAgentEditor {
		t.Fatalf("reachability_error = %q", got)
	}
}

// gateThenRefuse lets the runner edit the agent when the job starts and no longer
// when the first case is asked.
type gateThenRefuse struct {
	resp  *registryAccessResponse
	asked int
}

func (g *gateThenRefuse) ResolveEditor(context.Context, string, string, string) (*registryAccessResponse, error) {
	g.asked++
	resp := *g.resp
	resp.Manages = g.asked == 1
	return &resp, nil
}

// The right to edit is checked again when the job starts: without it nothing is
// sent to the agent.
func TestRunAgentEval_ChecksTheEditorAgain(t *testing.T) {
	raw, _ := json.Marshal(oneCaseDoc())
	args := AgentEvalArgs{
		RunID: "run-1", AgentID: vUUID, AgentName: "tell-me-a-joke", CallerID: vCaller,
		CollectiveID: "c-uuid", CollectiveSlug: vSlug, EvalsJSON: raw,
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
			if store.failReason == "" {
				t.Fatal("want the reason stored")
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
