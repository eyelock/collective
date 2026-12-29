// forums_wrapper_test.go — unit coverage for forums_wrapper.go's composition-
// root glue: the five narrow-interface adapters forums.Deps depends on
// (forumsRegistryAdapter, forumsAgentInvoker, forumsSkillsAdapter,
// forumsBindingsAdapter, forumsExternalAuthorsAdapter). Each adapter is
// exercised directly against a minimal *server so no HTTP dispatch or live
// DB is needed — the same pattern as interact_test.go's fakeAccessResolver
// and consultancy_wrapper_test.go's adapter-wiring tests.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/bindings"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

// --- forumsRegistryAdapter (ResolveAccess) ----------------------------------

func TestForumsRegistryAdapter_ResolveAccess(t *testing.T) {
	t.Run("resolver error is forwarded", func(t *testing.T) {
		a := forumsRegistryAdapter{resolver: fakeAccessResolver{err: errors.New("registry down")}}
		agent, allowed, err := a.ResolveAccess(context.Background(), "slug", "agent-1", "caller-1")
		if err == nil {
			t.Fatal("expected the resolver's error to be forwarded")
		}
		if allowed {
			t.Error("allowed must be false on error")
		}
		if agent != (forums.Agent{}) {
			t.Errorf("agent = %+v, want zero value on error", agent)
		}
	})
	t.Run("allowed decision maps registryAgent onto forums.Agent", func(t *testing.T) {
		resp := &registryAccessResponse{
			Agent: registryAgent{
				ID: "a1", Name: "concierge", OwnerUsername: "kai", OwnerPartner: "p1", OwnerScope: "partner",
				ResponseField: "answer", SystemPrompt: "be nice", PreferredVendor: "anthropic", PreferredModel: "sonnet",
			},
			Access: registryAccessDecision{Allowed: true},
		}
		a := forumsRegistryAdapter{resolver: fakeAccessResolver{resp: resp}}
		agent, allowed, err := a.ResolveAccess(context.Background(), "slug", "a1", "caller-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !allowed {
			t.Error("allowed = false, want true")
		}
		want := forums.Agent{
			ID: "a1", Name: "concierge", OwnerUsername: "kai", OwnerPartner: "p1", OwnerScope: "partner",
			ResponseField: "answer", SystemPrompt: "be nice", PreferredVendor: "anthropic", PreferredModel: "sonnet",
		}
		if agent != want {
			t.Errorf("agent = %+v, want %+v", agent, want)
		}
	})
	t.Run("denied decision still maps the agent", func(t *testing.T) {
		resp := &registryAccessResponse{
			Agent:  registryAgent{ID: "a1", Name: "concierge"},
			Access: registryAccessDecision{Allowed: false},
		}
		a := forumsRegistryAdapter{resolver: fakeAccessResolver{resp: resp}}
		_, allowed, err := a.ResolveAccess(context.Background(), "slug", "a1", "caller-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if allowed {
			t.Error("allowed = true, want false")
		}
	})
}

// --- forumsAgentInvoker (Invoke) --------------------------------------------

func TestForumsAgentInvoker_Invoke_CannedPath(t *testing.T) {
	// No LLM key and no system prompt → the dispatch pipeline (resolveLLM +
	// invokeAgent) falls to the canned reply, exercising the full adapter
	// without a live LLM.
	srv := &server{logger: discardLogger(), llm: nopLLM}
	inv := forumsAgentInvoker{srv: srv}

	agent := forums.Agent{ID: "a1", Name: "tell-me-a-joke", ResponseField: "answer"}
	result, status, usage, ran := inv.Invoke(context.Background(), agent, "collective-1", "caller-1",
		json.RawMessage(`{"query":"tell me a joke"}`), "")

	if status != "ok" || !ran {
		t.Fatalf("status = %q, ran = %v, want a run that is ok", status, ran)
	}
	if usage != nil {
		t.Errorf("usage = %+v, want nil on the canned/no-LLM path", usage)
	}
	var body map[string]string
	if err := json.Unmarshal(result, &body); err != nil {
		t.Fatalf("result not JSON: %v", err)
	}
	if body["answer"] == "" {
		t.Error("expected a non-empty canned answer")
	}
}

// --- forumsSkillsAdapter (ComposeSkillsContext) -----------------------------

func TestForumsSkillsAdapter_ComposeSkillsContext_NoRuntimeConfigured(t *testing.T) {
	srv := &server{logger: discardLogger()} // skillRuntime/keyStore nil → composeSkillsContext short-circuits
	a := forumsSkillsAdapter{srv: srv}
	if got := a.ComposeSkillsContext(context.Background(), "agent-1", "slug"); got != "" {
		t.Errorf("got %q, want empty (no skill runtime configured)", got)
	}
}

// --- forumsBindingsAdapter ---------------------------------------------------

// fakeBindingsStoreForForums implements bindings.Store by embedding it (nil)
// and overriding only ListBindingsForDiscussion — the one method this
// adapter calls. Any other method panics if exercised, which none of these
// tests do.
type fakeBindingsStoreForForums struct {
	bindings.Store
	binds []bindings.DiscussionBinding
	err   error
}

func (f *fakeBindingsStoreForForums) ListBindingsForDiscussion(_ context.Context, _, _ string) ([]bindings.DiscussionBinding, error) {
	return f.binds, f.err
}

func TestForumsBindingsAdapter_ListBindingsForDiscussion(t *testing.T) {
	t.Run("bindings domain not wired yet → nil, nil", func(t *testing.T) {
		a := forumsBindingsAdapter{srv: &server{}} // srv.bindings nil
		out, err := a.ListBindingsForDiscussion(context.Background(), "c1", "d1")
		if err != nil || out != nil {
			t.Fatalf("got %+v, %v; want nil, nil", out, err)
		}
	})
	t.Run("store error is forwarded", func(t *testing.T) {
		srv := &server{bindings: &fakeBindingsStoreForForums{err: errors.New("db down")}}
		a := forumsBindingsAdapter{srv: srv}
		_, err := a.ListBindingsForDiscussion(context.Background(), "c1", "d1")
		if err == nil {
			t.Fatal("expected the store error to be forwarded")
		}
	})
	t.Run("translates DiscussionBinding to forums.BindingRef", func(t *testing.T) {
		srv := &server{bindings: &fakeBindingsStoreForForums{binds: []bindings.DiscussionBinding{
			{AdapterType: "slack"}, {AdapterType: "github"},
		}}}
		a := forumsBindingsAdapter{srv: srv}
		out, err := a.ListBindingsForDiscussion(context.Background(), "c1", "d1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []forums.BindingRef{{AdapterType: "slack"}, {AdapterType: "github"}}
		if len(out) != len(want) || out[0] != want[0] || out[1] != want[1] {
			t.Errorf("got %+v, want %+v", out, want)
		}
	})
}

func TestForumsBindingsAdapter_ForumBindingAuthz(t *testing.T) {
	// callerID == "" short-circuits before touching Perms/Forums — exercisable
	// without any live dependency.
	a := forumsBindingsAdapter{srv: &server{}}
	owns, manage, err := a.ForumBindingAuthz(context.Background(), "c1", "forum", "f1", "")
	if err != nil || owns || manage {
		t.Fatalf("got owns=%v manage=%v err=%v; want false,false,nil", owns, manage, err)
	}
}

// --- forumsExternalAuthorsAdapter -------------------------------------------

func TestForumsExternalAuthorsAdapter_NoInboundResolverConfigured(t *testing.T) {
	// s.inboundResolver is nil on a bare *server → both calls degrade
	// gracefully instead of panicking, exercising the adapter without a live
	// external-identity resolver.
	a := forumsExternalAuthorsAdapter{srv: &server{logger: discardLogger()}}

	ds := []forums.DiscussionSummary{{StartedByExternal: "someone@example.com"}}
	out := a.ResolveExternalStarters(context.Background(), "c1", ds)
	if len(out) != 1 || out[0].StartedByExternal != "someone@example.com" {
		t.Errorf("got %+v, want the input passed through unresolved", out)
	}

	resolved := a.ResolveRowAuthors(context.Background(), "c1", []inbound.ExternalAuthorRef{{IntegrationID: "i1", Address: "octocat"}})
	if len(resolved) != 0 {
		t.Errorf("got %+v, want empty (no InboundResolver configured)", resolved)
	}
}
