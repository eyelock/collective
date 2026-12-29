package forums

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
)

// The store, outbox and mirror below refuse a finished context, as the database
// and the outbound clients do.

type liveStore struct{ fakeStore }

func (s *liveStore) NotifyTargets(ctx context.Context, _, _, _ string) ([]string, error) {
	return nil, ctx.Err()
}

func (s *liveStore) PostMessage(ctx context.Context, m MessageInsert, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.fakeStore.PostMessage(ctx, m, payload)
}

type statusOutbox struct{ statuses []string }

func (o *statusOutbox) EmitOutbox(ctx context.Context, _, _ string, _ outboxemit.Agent, _, _ string, _, _ json.RawMessage, status string, _ any, _ *outboxemit.Usage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	o.statuses = append(o.statuses, status)
	return "outbox-id", nil
}

type liveBindings struct {
	fakeBindings
	mirrored int
}

func (b *liveBindings) MirrorDiscussionViaBindings(ctx context.Context, _, _, _, _, _, _ string) {
	if ctx.Err() == nil {
		b.mirrored++
	}
}

// leavingInvoker answers, with the poster gone by the time it does.
type leavingInvoker struct {
	fakeAgentInvoker
	leave context.CancelFunc
}

func (i *leavingInvoker) Invoke(ctx context.Context, agent Agent, collectiveID, callerID string, payload json.RawMessage, skills string) (json.RawMessage, string, *outboxemit.Usage, bool) {
	i.leave()
	return i.fakeAgentInvoker.Invoke(ctx, agent, collectiveID, callerID, payload, skills)
}

func TestForumReplyFinishedAfterThePosterLeftIsSavedAndMetered(t *testing.T) {
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	store := &liveStore{fakeStore{agents: []ForumAgentMember{
		{AgentID: "agent-1", AgentName: "bot", TriggerMode: "mention"},
		{AgentID: "agent-2", AgentName: "other", TriggerMode: "mention"},
	}}}
	invoker := &leavingInvoker{fakeAgentInvoker{result: json.RawMessage(`{"answer":"here you go"}`), status: "ok"}, leave}
	ob, bindings := &statusOutbox{}, &liveBindings{}
	d := depsFor(store)
	d.Registry = fakeAccessResolver{agent: Agent{ID: "agent-1", Name: "bot", ResponseField: "answer"}, allowed: true}
	d.LLM, d.Outbox, d.Bindings = invoker, ob, bindings

	// The reply mentions an agent too: nothing new is run for a poster who left.
	d.reactToMessage(ctx, "c", "slug", vUUID, vUUID, vCaller, "@bot @other help", 0, true)

	if len(store.posted) != 1 || store.posted[0].Body != "here you go" {
		t.Fatalf("saved replies = %+v, want the finished one", store.posted)
	}
	if len(ob.statuses) != 1 || ob.statuses[0] != "ok" {
		t.Errorf("records = %v, want one ok", ob.statuses)
	}
	if bindings.mirrored != 1 {
		t.Errorf("mirrored = %d, want the saved reply mirrored", bindings.mirrored)
	}
	if invoker.calls != 1 {
		t.Errorf("agent runs = %d, want no run after the poster left", invoker.calls)
	}
}

// deadlineSlack and deadlineBindings record whether each outside copy was
// given a time limit.
type deadlineSlack struct {
	fakeSlack
	limited []bool
}

func (s *deadlineSlack) PostAs(ctx context.Context, ch, thread, text, username string) (string, error) {
	_, ok := ctx.Deadline()
	s.limited = append(s.limited, ok)
	return s.fakeSlack.PostAs(ctx, ch, thread, text, username)
}

type deadlineBindings struct {
	fakeBindings
	limited []bool
}

func (b *deadlineBindings) MirrorDiscussionViaBindings(ctx context.Context, _, _, _, _, _, _ string) {
	_, ok := ctx.Deadline()
	b.limited = append(b.limited, ok)
}

// The copies are sent one after another, so a limit shared with the record
// would let one slow service lose the copies after it.
func TestAgentReplyIsMirroredWithoutTheRecordingLimit(t *testing.T) {
	store := &fakeStore{
		slackChannel: "C1",
		agents:       []ForumAgentMember{{AgentID: "agent-1", AgentName: "bot", TriggerMode: "mention"}},
	}
	slack, bindings := &deadlineSlack{}, &deadlineBindings{}
	d := depsFor(store)
	d.Registry = fakeAccessResolver{agent: Agent{ID: "agent-1", Name: "bot", ResponseField: "answer"}, allowed: true}
	d.LLM = &fakeAgentInvoker{result: json.RawMessage(`{"answer":"here you go"}`), status: "ok"}
	d.Slack, d.Bindings = slack, bindings

	d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, "@bot help", 0, true)

	if len(slack.limited) != 1 || slack.limited[0] {
		t.Errorf("slack copies with a time limit = %v, want one without", slack.limited)
	}
	if len(bindings.limited) != 1 || bindings.limited[0] {
		t.Errorf("binding copies with a time limit = %v, want one without", bindings.limited)
	}
}
