// forums_gaps_test.go — closes diff-coverage gaps in forums.go left by the
// ADR-0179 Tier 2 slice 8 port: postDiscussionReplyCore's generic-lookup-error
// branch, postForumMessage's best-effort metering emit failure, reactToMessage's
// store/registry/invoke error and skip branches, and MemberSlackHandle (never
// directly exercised before this file).
package forums

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// TestPostDiscussionReplyWithProvenance covers the outer wrapper around
// postDiscussionReplyCore: it forwards a non-zero (code, reason) unchanged,
// and — on success — the attrs/DB branch (no attrs → short-circuit; attrs
// present but d.DB nil, the only DB state reachable without a live
// Postgres connection, since Deps.DB is a concrete *pgxpool.Pool).
func TestPostDiscussionReplyWithProvenance(t *testing.T) {
	t.Run("core failure is forwarded unchanged", func(t *testing.T) {
		fs := &fakeStore{postCtxErr: errors.New("db down")}
		code, _ := depsFor(fs).PostDiscussionReplyWithProvenance(context.Background(), "c", vCaller, vUUID, "hi", map[string]string{"message-id": "<1@x>"})
		if code != 500 {
			t.Fatalf("code = %d, want 500 (core error forwarded)", code)
		}
	})
	t.Run("success, no attrs → short-circuits before the DB update", func(t *testing.T) {
		fs := &fakeStore{postCtx: DiscussionPostContext{ForumID: vUUID, Status: "open"}}
		code, reason := depsFor(fs).PostDiscussionReplyWithProvenance(context.Background(), "c", vCaller, vUUID, "hi", nil)
		if code != 0 || reason != "" {
			t.Fatalf("code,reason = %d,%q want 0,\"\"", code, reason)
		}
	})
	t.Run("success with attrs, no DB configured → still succeeds (attrs persist is best-effort)", func(t *testing.T) {
		fs := &fakeStore{postCtx: DiscussionPostContext{ForumID: vUUID, Status: "open"}}
		d := depsFor(fs) // d.DB is nil — no live Postgres in this unit test
		code, reason := d.PostDiscussionReplyWithProvenance(context.Background(), "c", vCaller, vUUID, "an emailed reply",
			map[string]string{"message-id": "<1@x>", "in-reply-to": "<0@x>"})
		if code != 0 || reason != "" {
			t.Fatalf("code,reason = %d,%q want 0,\"\" (DB persist is best-effort/non-fatal)", code, reason)
		}
		if len(fs.posted) != 1 {
			t.Errorf("expected the message to still post, got %d posted", len(fs.posted))
		}
	})
}

func TestPostDiscussionReplyCore_LookupErrorNotNoRows(t *testing.T) {
	fs := &fakeStore{postCtxErr: errors.New("connection reset")}
	code, reason := depsFor(fs).postDiscussionReplyCore(context.Background(), "c", vCaller, vUUID, "hi")
	if code != 500 {
		t.Fatalf("code = %d, want 500 (reason: %s)", code, reason)
	}
}

func TestPostForumMessage_MeteringEmitFailureIsSwallowed(t *testing.T) {
	fs := &fakeStore{}
	ob := &fakeOutbox{err: errors.New("outbox insert failed")}
	d := depsFor(fs)
	d.Outbox = ob

	msgID, err := d.postForumMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, "", "agent-1", "hello", 0,
		&meteringResult{Agent: agentToOutboxAgent(Agent{ID: "agent-1", Name: "bot"})})
	if err != nil {
		t.Fatalf("postForumMessage returned error, want nil (metering failure must not fail the post): %v", err)
	}
	if msgID == "" {
		t.Fatal("expected a message id even though metering emit failed")
	}
	if ob.calls != 1 {
		t.Errorf("EmitOutbox calls = %d, want 1", ob.calls)
	}
}

func TestReactToMessage_ListForumAgentsErrorReturnsEarly(t *testing.T) {
	fs := &fakeStore{agentsErr: errors.New("db down")}
	d := depsFor(fs)
	// Must not panic; returns without invoking anything further.
	d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, "hello @tell-me-a-joke", 0, true)
}

func TestReactToMessage_LookupAgentsByNameErrorIsLogged(t *testing.T) {
	// A member trigger match keeps `targets` non-empty (so the func proceeds past
	// the mention loop) while the unhandled-name lookup independently errors.
	fs := &fakeStore{
		agents:      []ForumAgentMember{{AgentID: "a1", AgentName: "concierge", TriggerMode: "always"}},
		summonedErr: errors.New("lookup failed"),
	}
	d := depsFor(fs)
	d.Registry = fakeAccessResolver{allowed: false} // no access → no downstream invoke needed
	d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, "hey @unhandled-name", 0, true)
}

func TestReactToMessage_ResolveAccessDeniedSkipsInvoke(t *testing.T) {
	fs := &fakeStore{agents: []ForumAgentMember{{AgentID: "a1", AgentName: "concierge", TriggerMode: "always"}}}
	d := depsFor(fs)
	d.Registry = fakeAccessResolver{allowed: false}
	inv := &fakeAgentInvoker{}
	d.LLM = inv
	d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, "hello @concierge", 0, true)
	if inv.calls != 0 {
		t.Errorf("Invoke must not be called when access is denied, got %d calls", inv.calls)
	}
}

func TestReactToMessage_NonOKInvokeStatusSkipsPost(t *testing.T) {
	fs := &fakeStore{agents: []ForumAgentMember{{AgentID: "a1", AgentName: "concierge", TriggerMode: "always"}}}
	d := depsFor(fs)
	d.Registry = fakeAccessResolver{agent: Agent{ID: "a1", Name: "concierge"}, allowed: true}
	d.LLM = &fakeAgentInvoker{result: json.RawMessage(`{"answer":"nope"}`), status: "error"}
	d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, "hello @concierge", 0, true)
	if len(fs.posted) != 0 {
		t.Errorf("a non-ok invoke status must not post a reply, got %d posted", len(fs.posted))
	}
}

func TestReactToMessage_PostForumMessageErrorIsLogged(t *testing.T) {
	fs := &fakeStore{
		agents:  []ForumAgentMember{{AgentID: "a1", AgentName: "concierge", TriggerMode: "always"}},
		postErr: errors.New("insert failed"),
	}
	d := depsFor(fs)
	d.Registry = fakeAccessResolver{agent: Agent{ID: "a1", Name: "concierge"}, allowed: true}
	d.LLM = &fakeAgentInvoker{result: json.RawMessage(`{"answer":"hi there"}`), status: "ok"}
	// Must not panic even though the reply post fails downstream.
	d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, "hello @concierge", 0, true)
}

func TestMemberSlackHandle(t *testing.T) {
	t.Run("empty partnerID short-circuits", func(t *testing.T) {
		d := depsFor(&fakeStore{})
		if got := d.MemberSlackHandle(context.Background(), "c", "", "i1"); got != "" {
			t.Errorf("got %q, want empty", got)
		}
	})
	t.Run("SlackHandleLookup override wins over the DB path", func(t *testing.T) {
		d := depsFor(&fakeStore{})
		d.SlackHandleLookup = func(_ context.Context, collectiveID, partnerID, integrationID string) string {
			return "U-" + partnerID
		}
		if got := d.MemberSlackHandle(context.Background(), "c", vCaller, "i1"); got != "U-"+vCaller {
			t.Errorf("got %q, want override result", got)
		}
	})
	t.Run("no lookup override and no DB returns empty", func(t *testing.T) {
		d := depsFor(&fakeStore{}) // DB is nil (depsFor never sets it)
		if got := d.MemberSlackHandle(context.Background(), "c", vCaller, "i1"); got != "" {
			t.Errorf("got %q, want empty (no DB, no override)", got)
		}
	})
}
