package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const actionCardResponse = `{"result":{"diff_card":{"tool":"ask","title":"Send this question?","fields":[],"confirm_token":"act-1",` +
	`"recipient":"helper, @kai's agent","exact_text":[{"name":"question","value":"See [this](https://example.com) <b>now</b>"}]}}}`

// The card names the recipient and shows the value as plain text: markdown and
// HTML in it are shown, not rendered.
func TestConciergeActionCard_ShowsRecipientAndExactText(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/chat", http.StatusOK, actionCardResponse)
	s := newTestServer(t, newFake(), nil, nil)
	s.concierge = con
	sess := &session{AccessToken: "tok"}

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=ask+kai", sess))

	body := rec.Body.String()
	for _, want := range []string{
		"Send this question?",
		"helper, @kai&#39;s agent",
		"See [this](https://example.com) &lt;b&gt;now&lt;/b&gt;",
		`hx-post="/concierge/tool-confirm"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("card is missing %q:\n%s", want, body)
		}
	}
}

func TestConciergeToolConfirm_HandOffShowsTheAgentsReply(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/tools/confirm", http.StatusOK,
		`{"status":"ok","agent_name":"helper","owner_username":"kai","result":{"reply":"Here is the answer."},"safeguards":{"ai_declaration":"An AI wrote this."}}`)
	s := newTestServer(t, newFake(), nil, nil)
	s.concierge = con
	sess := &session{AccessToken: "tok", Concierge: []conciergeTurn{{Role: "concierge", DiffCard: &conciergeDiffCard{Tool: "interact", ConfirmToken: "act-1"}}}}

	rec := httptest.NewRecorder()
	s.handleConciergeToolConfirm(rec, ctxReqSession(http.MethodPost, "/concierge/tool-confirm", "tool=interact&confirm_token=act-1", sess))

	if len(sess.Concierge) != 2 {
		t.Fatalf("turns = %d, want the card and the reply", len(sess.Concierge))
	}
	got := sess.Concierge[1]
	if got.Text != "Here is the answer." || got.AgentName != "helper" || got.AgentOwnerUsername != "kai" || got.Safeguards == nil {
		t.Errorf("reply turn = %+v", got)
	}
}

func TestDiffConfirmReplyText_UsesTheReplyGiven(t *testing.T) {
	if got, ok := diffConfirmReplyText([]byte(`{"status":"ok","result":{"reply":"Your question was sent."}}`)); !ok || got != "Your question was sent." {
		t.Errorf("reply = %q", got)
	}
}

// An agent's earlier reply goes back to the Concierge marked as someone else's,
// and a card turn (no text) does not hide it.
func TestBuildChatMessages_MarksAgentTurnsAsExternal(t *testing.T) {
	msgs := buildChatMessages([]conciergeTurn{
		{Role: "you", Text: "ask the helper"},
		{Role: "concierge", DiffCard: &conciergeDiffCard{}},
		{Role: "concierge", Text: "agent says", AgentName: "helper"},
	}, "and then?")

	if len(msgs) != 3 || msgs[1].Content != "agent says" || !msgs[1].External {
		t.Fatalf("messages = %+v", msgs)
	}
	if msgs[0].External || msgs[2].External {
		t.Errorf("the Partner's own turns must not be marked: %+v", msgs)
	}
}

func TestConciergeToolConfirm_RefusalShowsTheReasonAndSpendsTheCard(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/tools/confirm", http.StatusOK,
		`{"status":"refused","reason":"out of credit"}`)
	s := newTestServer(t, newFake(), nil, nil)
	s.concierge = con
	sess := &session{AccessToken: "tok", Concierge: []conciergeTurn{{Role: "concierge", DiffCard: &conciergeDiffCard{Tool: "interact", Recipient: "helper", ConfirmToken: "act-1"}}}}

	rec := httptest.NewRecorder()
	s.handleConciergeToolConfirm(rec, ctxReqSession(http.MethodPost, "/concierge/tool-confirm", "tool=interact&confirm_token=act-1", sess))

	body := rec.Body.String()
	if !strings.Contains(body, "out of credit") || !strings.Contains(body, "Not completed.") || strings.Contains(body, "/concierge/tool-confirm") {
		t.Errorf("thread = %s", body)
	}
}

func TestConciergeToolConfirm_AFailedCallSpendsTheCard(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/tools/confirm", http.StatusConflict, `{"status":"error"}`)
	s := newTestServer(t, newFake(), nil, nil)
	s.concierge = con
	card := &conciergeDiffCard{Tool: "ask", ConfirmToken: "act-1"}
	sess := &session{AccessToken: "tok", Concierge: []conciergeTurn{{Role: "concierge", DiffCard: card}}}

	s.handleConciergeToolConfirm(httptest.NewRecorder(), ctxReqSession(http.MethodPost, "/concierge/tool-confirm", "tool=ask&confirm_token=act-1", sess))

	if card.Decided != "failed" {
		t.Errorf("decided = %q", card.Decided)
	}
}

func TestBuildChatMessages_LeavesOutADiscardedRequest(t *testing.T) {
	msgs := buildChatMessages([]conciergeTurn{
		{Role: "you", Text: "hello"},
		{Role: "concierge", Text: "hi"},
		{Role: "you", Text: "ask the helper my secret"},
		{Role: "concierge", DiffCard: &conciergeDiffCard{Decided: "discarded"}},
	}, "what agents are there?")

	if len(msgs) != 3 || msgs[2].Content != "what agents are there?" {
		t.Fatalf("messages = %+v", msgs)
	}
}

func TestBuildChatMessages_KeepsARefusedRequestWithItsReason(t *testing.T) {
	msgs := buildChatMessages([]conciergeTurn{
		{Role: "you", Text: "ask the helper"},
		{Role: "concierge", DiffCard: &conciergeDiffCard{Decided: "refused"}},
		{Role: "concierge", Text: "out of credit"},
	}, "and then?")

	if len(msgs) != 3 || msgs[0].Content != "ask the helper" || msgs[1].Content != "out of credit" {
		t.Fatalf("messages = %+v", msgs)
	}
}

// The six tools that change something, confirmed from a diff card.
var confirmGatedTools = []string{
	"update_my_profile", "set_workspace_defaults", "set_notification_prefs",
	"escalate_engagement", "invite_or_assign_role", "grant_agent_acl",
}

// confirmChange confirms a card for tool against the answer given, and returns
// the session and the rendered thread.
func confirmChange(t *testing.T, tool, answer string) (*session, string) {
	t.Helper()
	s := newTestServer(t, newFake(), nil, nil)
	s.concierge = newFake().on(http.MethodPost, "/v1/concierge/tools/confirm", http.StatusOK, answer)
	sess := &session{AccessToken: "tok", Concierge: []conciergeTurn{
		{Role: "you", Text: "change it"},
		{Role: "concierge", DiffCard: &conciergeDiffCard{Tool: tool, ConfirmToken: "tok-1"}},
	}}
	rec := httptest.NewRecorder()
	s.handleConciergeToolConfirm(rec, ctxReqSession(http.MethodPost, "/concierge/tool-confirm", "tool="+tool+"&confirm_token=tok-1", sess))
	return sess, rec.Body.String()
}

func TestConciergeToolConfirm_SuccessReadsConfirmed(t *testing.T) {
	for _, tool := range confirmGatedTools {
		t.Run(tool, func(t *testing.T) {
			sess, body := confirmChange(t, tool, `{"status":"ok"}`)

			if !strings.Contains(body, "Confirmed.") || strings.Contains(body, "Not completed.") {
				t.Errorf("thread = %s", body)
			}
			if got := sess.Concierge[len(sess.Concierge)-1].Text; got != "Done — that change has been saved." {
				t.Errorf("reply = %q", got)
			}
		})
	}
}

func TestConciergeToolConfirm_AFailedChangeIsNeverShownAsSaved(t *testing.T) {
	const noReason = "That didn't go through — try again."
	for _, tc := range []struct{ name, answer, want string }{
		{"refusal", `{"status":"refused","reason":"out of credit"}`, "out of credit"},
		{"error status", `{"status":"error","reason":"forbidden"}`, "That didn't go through: forbidden"},
		{"denied", `{"status":"denied","reason":"account not active"}`, "That didn't go through: account not active"},
		{"error body with no status", `{"statusCode":500,"error":"Internal Server Error","message":"boom"}`, noReason},
		{"reason with no status", `{"reason":"forbidden"}`, "That didn't go through: forbidden"},
		{"unknown status", `{"status":"queued"}`, noReason},
		{"status of another type", `{"status":500}`, noReason},
		{"not JSON", `<html>oops</html>`, noReason},
		{"empty", ``, noReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess, body := confirmChange(t, "update_my_profile", tc.answer)

			if !strings.Contains(body, "Not completed.") || strings.Contains(body, "Confirmed.") || strings.Contains(body, "/concierge/tool-confirm") {
				t.Errorf("thread = %s", body)
			}
			reply := sess.Concierge[len(sess.Concierge)-1].Text
			if reply != tc.want {
				t.Errorf("reply = %q, want %q", reply, tc.want)
			}
			// The next question still carries what happened.
			msgs := buildChatMessages(sess.Concierge, "why?")
			if len(msgs) != 3 || msgs[1].Content != tc.want {
				t.Errorf("messages = %+v", msgs)
			}
		})
	}
}
