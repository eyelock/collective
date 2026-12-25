package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func confirmWorkspaceChange(t *testing.T, result string) (s *server, con *fakeCaller, sess *session, rec *httptest.ResponseRecorder, logs *bytes.Buffer) {
	t.Helper()
	con = newFake().
		on(http.MethodPost, "/v1/concierge/tools/confirm", http.StatusOK, result).
		on(http.MethodPost, "/v1/concierge/chat", http.StatusOK, `{"result":{"reply":"You're welcome."}}`)
	s = newTestServer(t, newFake(), nil, nil)
	s.concierge = con
	s.publicBaseURL = "https://c.example"
	logs = &bytes.Buffer{}
	s.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	sess = &session{AccessToken: "tok", Concierge: []conciergeTurn{
		{Role: "you", Text: "change my workspace"},
		{Role: "concierge", DiffCard: &conciergeDiffCard{Tool: "invite_or_assign_role", ConfirmToken: "card-1"}},
	}}
	rec = httptest.NewRecorder()
	s.handleConciergeToolConfirm(rec, ctxReqSession(http.MethodPost, "/concierge/tool-confirm",
		"tool=invite_or_assign_role&confirm_token=card-1", sess))
	return s, con, sess, rec, logs
}

// A confirmed invite shows its activation link once; the link is not kept in
// the thread, sent to the model with a later message, or logged.
func TestConciergeToolConfirm_InviteShowsTheLinkOnce(t *testing.T) {
	const token = "raw-invite-token"
	s, con, sess, rec, logs := confirmWorkspaceChange(t,
		`{"status":"ok","invitation_id":"i1","token":"`+token+`"}`)

	body := rec.Body.String()
	for _, want := range []string{
		"Invitation created — copy this link now",
		`value="https://c.example/public?invite=` + token + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("confirm response is missing %q:\n%s", want, body)
		}
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}

	next := httptest.NewRecorder()
	s.handleConciergeAsk(next, ctxReqSession(http.MethodPost, "/concierge/ask", "question=thanks", sess))
	if strings.Contains(next.Body.String(), token) {
		t.Errorf("the link is shown a second time:\n%s", next.Body.String())
	}
	sent := con.lastTo(http.MethodPost, "/v1/concierge/chat")
	if sent == nil {
		t.Fatal("no chat call")
	}
	if strings.Contains(string(sent.body), token) {
		t.Errorf("the link was sent to the model: %s", sent.body)
	}
	// The same thread composed for a targeted agent.
	if prompt := composeConciergePrompt("", sess.Concierge, "again?"); strings.Contains(prompt, token) {
		t.Errorf("the link is in the composed prompt: %s", prompt)
	}
	if strings.Contains(logs.String(), token) {
		t.Errorf("the link was logged: %s", logs)
	}
}

func TestConciergeToolConfirm_RoleChangeShowsNoLink(t *testing.T) {
	_, _, _, rec, _ := confirmWorkspaceChange(t, `{"status":"ok"}`)

	body := rec.Body.String()
	if !strings.Contains(body, "Done — that change has been saved.") {
		t.Errorf("role change not confirmed:\n%s", body)
	}
	if strings.Contains(body, "Invitation created") || strings.Contains(body, "/public?invite=") {
		t.Errorf("a role change shows a link:\n%s", body)
	}
}
