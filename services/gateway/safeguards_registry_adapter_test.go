package main

import (
	"context"
	"errors"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/safeguards"
)

func TestSafeguardsRegistryAdapter(t *testing.T) {
	t.Run("projects registryAgent + allowed decision to safeguards.Agent", func(t *testing.T) {
		fake := fakeAccessResolver{resp: &registryAccessResponse{
			Agent: registryAgent{
				ID:            "agent-1",
				Name:          "tell-me-a-joke",
				OwnerPartner:  "partner-1",
				OwnerUsername: "kai",
			},
			Access: registryAccessDecision{Allowed: true, Level: "open", Reason: ""},
		}}
		a := safeguardsRegistryAdapter{resolver: fake}
		agent, allowed, err := a.ResolveAccess(context.Background(), "c0", "agent-1", "partner-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !allowed {
			t.Errorf("allowed = false, want true")
		}
		want := safeguards.Agent{ID: "agent-1", Name: "tell-me-a-joke", OwnerPartner: "partner-1", OwnerUsername: "kai"}
		if agent != want {
			t.Errorf("agent = %+v, want %+v", agent, want)
		}
	})

	t.Run("projects the owner scope of a collective-owned agent", func(t *testing.T) {
		fake := fakeAccessResolver{resp: &registryAccessResponse{
			Agent:  registryAgent{ID: "agent-1", Name: "tell-me-a-joke", OwnerScope: "collective"},
			Access: registryAccessDecision{Allowed: true, Level: "open"},
		}}
		a := safeguardsRegistryAdapter{resolver: fake}
		agent, _, err := a.ResolveAccess(context.Background(), "c0", "agent-1", "partner-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := safeguards.Agent{ID: "agent-1", Name: "tell-me-a-joke", OwnerScope: "collective"}
		if agent != want {
			t.Errorf("agent = %+v, want %+v", agent, want)
		}
	})

	t.Run("access denied is projected, not an error", func(t *testing.T) {
		fake := fakeAccessResolver{resp: &registryAccessResponse{
			Agent:  registryAgent{ID: "agent-1", Name: "secret"},
			Access: registryAccessDecision{Allowed: false, Reason: "no-acl"},
		}}
		a := safeguardsRegistryAdapter{resolver: fake}
		_, allowed, err := a.ResolveAccess(context.Background(), "c0", "agent-1", "partner-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if allowed {
			t.Errorf("allowed = true, want false")
		}
	})

	t.Run("errAgentNotFound maps to safeguards.ErrAgentNotFound", func(t *testing.T) {
		fake := fakeAccessResolver{err: errAgentNotFound}
		a := safeguardsRegistryAdapter{resolver: fake}
		_, allowed, err := a.ResolveAccess(context.Background(), "c0", "agent-1", "partner-1")
		if !errors.Is(err, safeguards.ErrAgentNotFound) {
			t.Fatalf("err = %v, want safeguards.ErrAgentNotFound", err)
		}
		if allowed {
			t.Errorf("allowed = true, want false")
		}
	})

	t.Run("other resolver errors pass through unwrapped", func(t *testing.T) {
		wantErr := errors.New("registry unreachable")
		fake := fakeAccessResolver{err: wantErr}
		a := safeguardsRegistryAdapter{resolver: fake}
		_, _, err := a.ResolveAccess(context.Background(), "c0", "agent-1", "partner-1")
		if !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
	})
}
