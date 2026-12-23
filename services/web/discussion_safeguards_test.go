package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const discussionWithAgentReply = `{"discussion_id":"d1","topic":"CSS","status":"open","messages":[
	{"message_id":"m1","author_username":"sam","body":"hi"},
	{"message_id":"m2","author_agent":"a1","author_agent_name":"bot","body":"ha","safeguards":{
		"ai_declaration":"AI-DECLARATION","guidance_disclaimer":"GUIDANCE-ONLY",
		"source_attribution":{"agent":"bot","owner_username":"kai"},
		"escalation_path":{"method":"consultancy","agent_id":"a1","description":"ASK-A-PERSON"}}}]}`

// Every way a discussion's messages reach the page shows an agent reply's
// safeguards, once, and none for a member's message.
func TestDiscussionShowsAgentReplySafeguards(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200, discussionWithAgentReply)
	srv := newTestServer(t, nil, gw, nil)
	for name, h := range map[string]http.HandlerFunc{
		"page":  srv.handleDiscussionDetail,
		"live":  srv.handleDiscussionMessagesFragment,
		"older": srv.handleDiscussionMessagesOlder,
	} {
		rec := httptest.NewRecorder()
		h(rec, ctxReq(http.MethodGet, "/discussions/d1", "", map[string]string{"id": "d1"}))
		body := rec.Body.String()
		for _, want := range []string{"AI-DECLARATION", "GUIDANCE-ONLY", "ASK-A-PERSON"} {
			if n := strings.Count(body, want); n != 1 {
				t.Errorf("%s: %q appears %d times, want 1", name, want, n)
			}
		}
	}
}

func TestCollabDiscussionShowsAgentReplySafeguards(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200, discussionWithAgentReply)
	srv := newTestServer(t, nil, gw, nil)
	d, _ := srv.discussionDetail(t.Context(), &session{}, &nameResolver{}, "disc:d1", "d1")
	if len(d.Conversation) != 2 {
		t.Fatalf("conversation = %d lines, want 2", len(d.Conversation))
	}
	if d.Conversation[0].Safeguards != nil {
		t.Errorf("a member's message must carry no safeguards")
	}
	sg := d.Conversation[1].Safeguards
	if sg == nil || sg.AIDeclaration != "AI-DECLARATION" || sg.Escalation != "ASK-A-PERSON" {
		t.Errorf("agent reply safeguards = %+v", sg)
	}
}
