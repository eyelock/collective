package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeEvidence dumps a rendered page under the test's temp dir and logs the
// path, so a local run can open the captured HTML.
func writeEvidence(t *testing.T, dir, name, html string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(html), 0o644); err != nil {
		t.Logf("could not write evidence %s: %v", p, err)
		return
	}
	t.Logf("rendered evidence: %s", p)
}

// TestC1_LiveRenderCapture renders the two ADR-0078 surfaces through the REAL
// templates and dumps the HTML to /tmp for the live-verification evidence:
//   - the home stream collapsing a 3-turn conversation to ONE row
//   - the stitched conversation page showing all turns in order
//
// It also asserts the load-bearing properties so it doubles as a regression guard.
func TestC1_LiveRenderCapture(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)

	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{"questions":[],"reviews":[],"consultancy":[]}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	// Three turns of ONE conversation (newest-first, the gateway's order), plus a
	// lone ungrouped ask. alice is the asker on the conversation.
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[
		{"id":"o3","conversation_id":"conv-77","owner_partner":"p-kai","asker_partner":"`+tPartner+`","asker_username":"alice","agent_name":"tell-me-a-joke","question":"And generics?","answer":"…","status":"ok","occurred_at":"2026-06-05T12:02:00Z"},
		{"id":"o2","conversation_id":"conv-77","owner_partner":"p-kai","asker_partner":"`+tPartner+`","asker_username":"alice","agent_name":"tell-me-a-joke","question":"What about Go?","answer":"…","status":"ok","occurred_at":"2026-06-05T12:01:00Z"},
		{"id":"o1","conversation_id":"conv-77","owner_partner":"p-kai","asker_partner":"`+tPartner+`","asker_username":"alice","agent_name":"tell-me-a-joke","question":"Tell me a joke","answer":"…","status":"ok","occurred_at":"2026-06-05T12:00:00Z"},
		{"id":"lone1","owner_partner":"p-kai","asker_partner":"`+tPartner+`","asker_username":"alice","agent_name":"tomatoes","question":"A lone ask","answer":"…","status":"ok","occurred_at":"2026-06-04T09:00:00Z"}
	]`)
	s := newTestServer(t, reg, gw, nil)

	// Dump the rendered HTML for the live-verification evidence. t.TempDir keeps
	// this portable (CI-safe) — the path is logged so a local run can inspect it.
	dir := t.TempDir()

	// --- Home stream: the conversation is ONE row ---
	rec := httptest.NewRecorder()
	s.handleHome(rec, ctxReq(http.MethodGet, "/home?show=yours", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("home code=%d", rec.Code)
	}
	home := rec.Body.String()
	writeEvidence(t, dir, "home-stream.html", home)

	if strings.Count(home, "/collab/conversation/conv-77") < 1 {
		t.Errorf("home stream should link the grouped conversation row to /collab/conversation/conv-77")
	}
	if !strings.Contains(home, "Tell me a joke") {
		t.Errorf("conversation row title should be the FIRST turn's question")
	}
	if !strings.Contains(home, "3 turns") {
		t.Errorf("conversation row should summarise the turn count")
	}
	if strings.Contains(home, "What about Go?") || strings.Contains(home, "And generics?") {
		t.Errorf("middle/last turns must NOT appear as separate rows (collapsed)")
	}
	if !strings.Contains(home, "A lone ask") || !strings.Contains(home, "/collab/ask/lone1") {
		t.Errorf("the ungrouped ask should still render as its own /collab/ask row")
	}

	// --- Conversation page: all turns in order ---
	gw.on(http.MethodGet, "/v1/conversations/conv-77", http.StatusOK, `{
		"conversation_id":"conv-77",
		"title":"Tell me a joke",
		"turns":[
			{"id":"o1","question":"Tell me a joke","answer":"A1","agent_name":"tell-me-a-joke","asker_username":"alice","owner_username":"kai","status":"ok","occurred_at":"2026-06-05T12:00:00Z"},
			{"id":"o2","question":"What about Go?","answer":"A2","agent_name":"tell-me-a-joke","asker_username":"alice","owner_username":"kai","status":"ok","occurred_at":"2026-06-05T12:01:00Z"},
			{"id":"o3","question":"And generics?","answer":"A3","agent_name":"tell-me-a-joke","asker_username":"alice","owner_username":"kai","status":"ok","occurred_at":"2026-06-05T12:02:00Z"}
		]
	}`)
	rec2 := httptest.NewRecorder()
	s.handleConversation(rec2, ctxReq(http.MethodGet, "/collab/conversation/conv-77", "", map[string]string{"id": "conv-77"}))
	if rec2.Code != http.StatusOK {
		t.Fatalf("conversation code=%d", rec2.Code)
	}
	page := rec2.Body.String()
	writeEvidence(t, dir, "conversation-page.html", page)

	// All three turns render, in order, the agent's answers attributed by name,
	// the page titled by the first question (no UUID shown).
	for _, want := range []string{"Tell me a joke", "What about Go?", "And generics?", "A1", "A2", "A3", "tell-me-a-joke (agent)"} {
		if !strings.Contains(page, want) {
			t.Errorf("conversation page missing %q", want)
		}
	}
	iJoke := strings.Index(page, "Tell me a joke")
	iGo := strings.Index(page, "What about Go?")
	iGen := strings.Index(page, "And generics?")
	if iJoke >= iGo || iGo >= iGen {
		t.Errorf("turns must render chronologically: joke<go<generics, got %d %d %d", iJoke, iGo, iGen)
	}
	if strings.Contains(page, "conv-77") {
		// The conversation id must not leak into the user-facing page text.
		// (It may appear in href attributes elsewhere, but not as a visible title;
		// collab.html shows $d.Title, which is the first question.)
		// Allow it only inside an href; flag a bare visible occurrence in the <h1>.
		if h1 := page[strings.Index(page, "<h1"):]; strings.Contains(h1[:min(200, len(h1))], "conv-77") {
			t.Errorf("conversation id must never be the visible page title")
		}
	}
}
