package spinewriters

import (
	"context"
	"errors"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

type fakeProofs struct {
	matched bool
	err     error
	asked   []string // adapter, sender, body
}

func (f *fakeProofs) ProveByComment(_ context.Context, _, adapter, sender, body string, _ inbound.Via) (bool, error) {
	f.asked = []string{adapter, sender, body}
	return f.matched, f.err
}

func commentStub(adapter, messageRef string) task.TaskStub {
	return task.TaskStub{
		ExternalRef:    contract.ExternalRef{Adapter: adapter, ThreadRef: "o/r/1", MessageRef: messageRef},
		AuthorExternal: "ann", Body: "a comment",
	}
}

func TestTaskWriter_ProofLine(t *testing.T) {
	ctx := context.Background()
	write := func(proofs *fakeProofs, echo bool, stub task.TaskStub, ticket string) (*fakeTicketsWriter, error) {
		ts := &fakeTicketsWriter{}
		w := newTaskWriter(ts, &fakeInboundResolver{ticketID: ticket})
		w.Proofs, w.Echos = proofs, &fakeEchoStore{isEcho: echo}
		return ts, w.AppendTaskStub(ctx, stub)
	}

	// A matching comment is not posted, on a bound issue or any other.
	for _, ticket := range []string{"t1", ""} {
		proofs := &fakeProofs{matched: true}
		ts, err := write(proofs, false, commentStub("github-issues", "comment:1"), ticket)
		if err != nil || ts.addedComment != nil || proofs.asked == nil {
			t.Errorf("ticket %q: err %v, added %v, asked %v", ticket, err, ts.addedComment, proofs.asked)
		}
		if proofs.asked[0] != "github" || proofs.asked[1] != "ann" || proofs.asked[2] != "a comment" {
			t.Errorf("asked %v", proofs.asked)
		}
	}
	if ts, err := write(&fakeProofs{}, false, commentStub("github-issues", "comment:1"), "t1"); err != nil || ts.addedComment == nil {
		t.Errorf("an ordinary comment: err %v, added %v", err, ts.addedComment)
	}
	down := &fakeProofs{err: errors.New("down")}
	if ts, err := write(down, false, commentStub("github-issues", "comment:1"), "t1"); err == nil || ts.addedComment != nil {
		t.Errorf("a failed check: err %v, added %v", err, ts.addedComment)
	}
	// Collective's own comment, and an issue's body, are never asked about.
	for name, tc := range map[string]struct {
		echo bool
		stub task.TaskStub
	}{
		"an echo":       {true, commentStub("github-issues", "comment:1")},
		"an issue body": {false, commentStub("github-issues", "1")},
	} {
		proofs := &fakeProofs{matched: true}
		if _, err := write(proofs, tc.echo, tc.stub, "t1"); err != nil || proofs.asked != nil {
			t.Errorf("%s: err %v, asked %v", name, err, proofs.asked)
		}
	}
}

func TestDiscussionWriter_ProofLine(t *testing.T) {
	for _, tc := range []struct {
		name, channel, messageRef string
		asked                     bool
	}{
		{"a discussion comment", "github-discussions", "comment:DC_1", true},
		{"a discussion body", "github-discussions", "discussion:D_1", false},
		{"a slack message", "slack", "1700000000.1", false},
	} {
		proofs := &fakeProofs{matched: true}
		forums := &fakeForumsWriter{}
		w := newDiscussionWriter(Deps{Forums: forums, InboundResolver: &fakeInboundResolver{}, Proofs: proofs}, "c-uuid", tc.channel)
		err := w.AppendStub(context.Background(), disc.SpineStub{
			ExternalRef:    contract.ExternalRef{Adapter: tc.channel, ThreadRef: "o/r/1", MessageRef: tc.messageRef},
			AuthorExternal: "ann", Body: "a comment",
		})
		if err != nil || (proofs.asked != nil) != tc.asked {
			t.Errorf("%s: err %v, asked %v", tc.name, err, proofs.asked)
		}
	}
	down := &fakeProofs{err: errors.New("down")}
	w := newDiscussionWriter(Deps{InboundResolver: &fakeInboundResolver{discussionID: "d1"}, Proofs: down}, "c-uuid", "github-discussions")
	stub := disc.SpineStub{ExternalRef: contract.ExternalRef{ThreadRef: "o/r/1", MessageRef: "comment:DC_1"}}
	if err := w.AppendStub(context.Background(), stub); err == nil {
		t.Error("a failed check: no error")
	}
}
