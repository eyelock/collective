package forums

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
)

// messageRows is a pgx.Rows holding discussion messages in messageScanSelect's
// column order.
type messageRows struct {
	pgx.Rows
	rows [][]any
	next int
}

func (r *messageRows) Next() bool { r.next++; return r.next <= len(r.rows) }
func (r *messageRows) Err() error { return nil }
func (r *messageRows) Close()     {}

func (r *messageRows) Scan(dest ...any) error {
	for i, v := range r.rows[r.next-1] {
		switch d := dest[i].(type) {
		case *string:
			*d = v.(string)
		case *int:
			*d = v.(int)
		case *bool:
			*d = v.(bool)
		case *time.Time:
			*d = v.(time.Time)
		}
	}
	return nil
}

func TestScanMessagesAddsSafeguardsToAgentReplies(t *testing.T) {
	now := time.Now()
	msgs, err := scanMessages(&messageRows{rows: [][]any{
		{"m1", vCaller, "sam", "", "", "", "@bot help", 0, now, false, "", "", "", ""},
		{"m2", "", "", "agent-1", "bot", "", "here you go", 1, now, false, "", "owner-id", "kai", "partner"},
		{"m3", "", "", "agent-2", "joker", "", "a joke", 1, now, false, "", "", "", "collective"},
	}})
	if err != nil {
		t.Fatalf("scanMessages: %v", err)
	}
	if msgs[0].Safeguards != nil {
		t.Errorf("a member's message must carry no safeguards, got %+v", msgs[0].Safeguards)
	}
	sg := msgs[1].Safeguards
	if sg == nil {
		t.Fatal("an agent's reply must carry safeguards")
	}
	if sg.AIDeclaration != "This response is from an AI agent operated by kai, not from kai directly." {
		t.Errorf("ai_declaration = %q", sg.AIDeclaration)
	}
	if sg.GuidanceDisclaimer == "" || sg.EscalationPath.AgentID != "agent-1" {
		t.Errorf("incomplete safeguards: %+v", sg)
	}
	if sg.SourceAttribution.Agent != "bot" || sg.SourceAttribution.OwnerPartner != "owner-id" || sg.SourceAttribution.OwnerUsername != "kai" {
		t.Errorf("source_attribution = %+v", sg.SourceAttribution)
	}
	own := msgs[2].Safeguards
	if own == nil || own.SourceAttribution.OwnerScope != "collective" ||
		own.AIDeclaration != "This response is from an AI agent run by the collective, not by a person." {
		t.Errorf("collective-owned agent's reply safeguards = %+v", own)
	}
}

// safeguardsOutbox records what the audit event was given as safeguards.
type safeguardsOutbox struct{ got any }

func (o *safeguardsOutbox) EmitOutbox(_ context.Context, _, _ string, _ outboxemit.Agent, _, _ string, _, _ json.RawMessage, _ string, safeguards any, _ *outboxemit.Usage) (string, error) {
	o.got = safeguards
	return "outbox-id", nil
}

func TestForumAgentReplyRecordsSafeguards(t *testing.T) {
	ob := &safeguardsOutbox{}
	d := depsFor(&fakeStore{agents: []ForumAgentMember{{AgentID: "agent-1", AgentName: "bot", TriggerMode: "mention"}}})
	d.Registry = fakeAccessResolver{agent: Agent{ID: "agent-1", Name: "bot", OwnerUsername: "kai", ResponseField: "answer"}, allowed: true}
	d.LLM = &fakeAgentInvoker{result: json.RawMessage(`{"answer":"here you go"}`), status: "ok"}
	d.Outbox = ob

	d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, "@bot help", 0, true)

	sg, ok := ob.got.(apitypes.Safeguards)
	if !ok {
		t.Fatalf("audit event safeguards = %#v, want apitypes.Safeguards", ob.got)
	}
	if sg.SourceAttribution.Agent != "bot" || sg.SourceAttribution.OwnerUsername != "kai" {
		t.Errorf("source_attribution = %+v", sg.SourceAttribution)
	}
}

func TestForumCollectiveAgentReplyRecordsSafeguards(t *testing.T) {
	ob := &safeguardsOutbox{}
	d := depsFor(&fakeStore{agents: []ForumAgentMember{{AgentID: "agent-1", AgentName: "bot", TriggerMode: "mention"}}})
	d.Registry = fakeAccessResolver{agent: Agent{ID: "agent-1", Name: "bot", OwnerScope: "collective", ResponseField: "answer"}, allowed: true}
	d.LLM = &fakeAgentInvoker{result: json.RawMessage(`{"answer":"here you go"}`), status: "ok"}
	d.Outbox = ob

	d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, "@bot help", 0, true)

	sg, ok := ob.got.(apitypes.Safeguards)
	if !ok || sg.SourceAttribution.OwnerScope != "collective" {
		t.Errorf("audit event safeguards = %#v, want the collective's", ob.got)
	}
}

func TestForumMentionOfAgentNotTakingRequestsIsAnswered(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
	}{
		{"@Bot help", 1},
		// Triggered by subscription only: nobody asked it.
		{"help", 0},
	} {
		store := &fakeStore{agents: []ForumAgentMember{{AgentID: "agent-1", AgentName: "bot", TriggerMode: "both"}}}
		d := depsFor(store)
		d.Registry = fakeAccessResolver{agent: Agent{ID: "agent-1", Name: "bot"}, allowed: true}
		d.LLM = &fakeAgentInvoker{result: json.RawMessage(`"not right now"`), status: StatusNotTakingRequests, notRun: true}
		ob := &statusOutbox{}
		d.Outbox = ob

		d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, vCaller, tc.body, 0, true)

		if len(store.posted) != tc.want {
			t.Fatalf("%q: replies = %d, want %d", tc.body, len(store.posted), tc.want)
		}
		// A refused request is not a run, mentioned or not.
		if len(ob.statuses) != 0 {
			t.Errorf("%q: recorded = %v, want nothing", tc.body, ob.statuses)
		}
		if tc.want == 1 && (store.posted[0].Body != "not right now" || store.posted[0].AuthorAgent != "agent-1") {
			t.Errorf("reply = %+v", store.posted[0])
		}
	}
}
