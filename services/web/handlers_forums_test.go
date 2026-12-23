package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleForumList(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/forums", 200,
		`{"forums":[{"forum_id":"f1","name":"General","description":"chat","discussion_count":2}]}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleForumList(rec, ctxReq(http.MethodGet, "/forums", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "General") {
		t.Errorf("expected forum name in body")
	}
}

func TestHandleForumList_Error(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/forums", 502, `nope`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleForumList(rec, ctxReq(http.MethodGet, "/forums", "", nil))
	if rec.Code != http.StatusOK { // page still renders, with an error banner
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "forums fetch failed") {
		t.Errorf("expected error banner, got %s", rec.Body.String())
	}
}

func TestHandleForumDetail_Error(t *testing.T) {
	gw := newFake().onErr(http.MethodGet, "/v1/forums/f1", errMeterDown)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleForumDetail(rec, ctxReq(http.MethodGet, "/forums/f1", "", map[string]string{"id": "f1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (error banner)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "forum fetch failed") {
		t.Errorf("expected error banner, got %s", rec.Body.String())
	}
}

func TestHandleForumDetail(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/forums/f1", 200,
		`{"forum_id":"f1","name":"General","discussions":[{"discussion_id":"d1","topic":"CSS","status":"open","message_count":1}]}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleForumDetail(rec, ctxReq(http.MethodGet, "/forums/f1", "", map[string]string{"id": "f1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "CSS") {
		t.Errorf("expected discussion topic in body")
	}
}

func TestHandleForumDetail_SettingsTabNotificationsToggle(t *testing.T) {
	// #365: the restored Settings tab exposes the per-Partner notification
	// toggle, defaulting to checked (notify) when nothing is stored.
	gw := newFake().on(http.MethodGet, "/v1/forums/f1", 200,
		`{"forum_id":"f1","name":"General","discussions":[]}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleForumDetail(rec, ctxReq(http.MethodGet, "/forums/f1", "", map[string]string{"id": "f1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="forum-tab-settings"`) {
		t.Error("expected a restored Settings tab")
	}
	if !strings.Contains(body, `action="/forums/f1/notifications"`) {
		t.Error("expected the notifications toggle form to post to /forums/f1/notifications")
	}
	if !strings.Contains(body, `name="enabled" value="true" checked`) {
		t.Error("expected the toggle checked by default (opt-out semantics)")
	}
}

func TestHandleForumDetail_ComposeWiredForMention(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/forums/f1", 200,
		`{"forum_id":"f1","name":"General","discussions":[]}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleForumDetail(rec, ctxReq(http.MethodGet, "/forums/f1", "", map[string]string{"id": "f1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	// Candidates are now fetched lazily from /mention-candidates (see
	// TestHandleMentionCandidates) rather than inlined; the compose box just
	// needs the data-mention hook.
	if !strings.Contains(rec.Body.String(), `data-mention`) {
		t.Error("compose box should be wired for @mention autocomplete")
	}
}

func TestHandleForumCreate(t *testing.T) {
	t.Run("success → 303 to the new forum", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/forums", 200, `{"status":"ok","forum_id":"fNew"}`)
		srv := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		srv.handleForumCreate(rec, ctxReq(http.MethodPost, "/forums", "slug=general&name=General&description=chat", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/forums/fNew" {
			t.Errorf("redirect = %q, want /forums/fNew", loc)
		}
	})
	t.Run("RBAC denial → 200 with inline error, page intact", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/forums", http.StatusForbidden, `{"reason":"channel:create denied"}`)
		srv := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		srv.handleForumCreate(rec, ctxReq(http.MethodPost, "/forums", "slug=general&name=General", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (error rendered inline)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "alert-destructive") {
			t.Error("a rejected create should render an inline error banner")
		}
	})
	t.Run("missing fields → 200 with error", func(t *testing.T) {
		srv := newTestServer(t, nil, nil, nil)
		rec := httptest.NewRecorder()
		srv.handleForumCreate(rec, ctxReq(http.MethodPost, "/forums", "slug=&name=", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestHandleStartDiscussion(t *testing.T) {
	t.Run("success redirects to the new discussion", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/forums/f1/discussions", 200, `{"discussion_id":"d9"}`)
		srv := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		srv.handleStartDiscussion(rec, ctxReq(http.MethodPost, "/forums/f1/discussions", "topic=CSS&text=look", map[string]string{"id": "f1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/discussions/d9" {
			t.Errorf("Location = %q, want /discussions/d9", loc)
		}
	})
	t.Run("gateway error → 502", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/forums/f1/discussions", 500, "boom")
		srv := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		srv.handleStartDiscussion(rec, ctxReq(http.MethodPost, "/forums/f1/discussions", "topic=CSS&text=look", map[string]string{"id": "f1"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
	})
	t.Run("no discussion_id in response → redirect to forum", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/forums/f1/discussions", 200, `{}`)
		srv := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		srv.handleStartDiscussion(rec, ctxReq(http.MethodPost, "/forums/f1/discussions", "topic=CSS&text=look", map[string]string{"id": "f1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/forums/f1" {
			t.Errorf("Location = %q, want /forums/f1", loc)
		}
	})
	t.Run("missing fields redirect back without calling gateway", func(t *testing.T) {
		gw := newFake()
		srv := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		srv.handleStartDiscussion(rec, ctxReq(http.MethodPost, "/forums/f1/discussions", "topic=&text=", map[string]string{"id": "f1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if gw.lastTo(http.MethodPost, "/v1/forums/f1/discussions") != nil {
			t.Errorf("gateway should not be called when fields are blank")
		}
	})
}

func TestHandleDiscussionDetail_Error(t *testing.T) {
	gw := newFake().onErr(http.MethodGet, "/v1/discussions/d1", errMeterDown)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionDetail(rec, ctxReq(http.MethodGet, "/discussions/d1", "", map[string]string{"id": "d1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (error banner)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "discussion fetch failed") {
		t.Errorf("expected error banner, got %s", rec.Body.String())
	}
}

func TestHandleDiscussionDetail(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200,
		`{"discussion_id":"d1","topic":"CSS","status":"open","forum_name":"General","messages":[{"message_id":"m1","author_username":"kai","body":"hi"},{"message_id":"m2","author_agent_name":"tell-me-a-joke","body":"ha"}]}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionDetail(rec, ctxReq(http.MethodGet, "/discussions/d1", "", map[string]string{"id": "d1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "tell-me-a-joke") || !strings.Contains(body, "agent") {
		t.Errorf("expected agent-authored message rendered with agent badge")
	}
}

func TestHandleDiscussionDetail_RendersMarkdown(t *testing.T) {
	// Message bodies are markdown (the compose form is a markdown textarea, and
	// release-announce posts markdown release notes) — the turn body must render
	// through goldmark like every other rich-text surface (profile bio, plugin
	// description, collab turn), not as escaped literal text.
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200,
		`{"discussion_id":"d1","topic":"Release v1.2.3","messages":[{"message_id":"m1","author_username":"kai","body":"## What's New\n\n- thing one\n- thing two"}]}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionDetail(rec, ctxReq(http.MethodGet, "/discussions/d1", "", map[string]string{"id": "d1"}))
	body := rec.Body.String()
	if strings.Contains(body, "## What's New") {
		t.Errorf("body rendered as literal markdown syntax, not converted to HTML: %s", body)
	}
	if !strings.Contains(body, "<h2>What&#39;s New</h2>") && !strings.Contains(body, "<h2>What's New</h2>") {
		t.Errorf("expected a rendered <h2> heading; got: %s", body)
	}
	if !strings.Contains(body, "<li>thing one</li>") {
		t.Errorf("expected a rendered <li> list item; got: %s", body)
	}
}

func TestHandleDiscussionDetail_RendersLivePoller(t *testing.T) {
	// The thread page wires the live-update poller (ADR-0141) at the collective's
	// cadence, primed with the read's next_cursor.
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200,
		`{"discussion_id":"d1","topic":"CSS","status":"open","messages":[{"message_id":"m1","author_username":"kai","body":"hi"}],"next_cursor":"2026-06-30T12:00:00.25Z","live_poll_seconds":9}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionDetail(rec, ctxReq(http.MethodGet, "/discussions/d1", "", map[string]string{"id": "d1"}))
	body := rec.Body.String()
	if !strings.Contains(body, `id="live-poller"`) {
		t.Errorf("thread page must include the live poller")
	}
	if !strings.Contains(body, "every 9s") {
		t.Errorf("poller must use the collective's poll cadence (9s); got: %s", body)
	}
	if !strings.Contains(body, "since=2026-06-30T12:00:00.25Z") {
		t.Errorf("poller must be primed with the read's next_cursor; got: %s", body)
	}
}

func TestHandleDiscussionMessagesFragment(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200,
		`{"discussion_id":"d1","messages":[{"message_id":"m9","author_username":"kai","body":"fresh news"}],"next_cursor":"2026-06-30T12:00:00.5Z","live_poll_seconds":7}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionMessagesFragment(rec,
		ctxReq(http.MethodGet, "/discussions/d1/messages?since=2026-06-30T11:00:00Z", "", map[string]string{"id": "d1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "fresh news") || !strings.Contains(body, "kai") {
		t.Errorf("new message not rendered as an appendable card: %s", body)
	}
	if !strings.Contains(body, `hx-swap-oob="true"`) {
		t.Errorf("poller must be swapped out-of-band so its cursor advances: %s", body)
	}
	if !strings.Contains(body, "since=2026-06-30T12:00:00.5Z") {
		t.Errorf("poller hx-get must advance to next_cursor: %s", body)
	}
	if !strings.Contains(body, "every 7s") {
		t.Errorf("poll cadence must reflect the collective setting (7s): %s", body)
	}
	if got := gw.lastTo(http.MethodGet, "/v1/discussions/d1"); got == nil || !strings.Contains(got.path, "since=2026-06-30T11") {
		t.Errorf("since cursor not forwarded to the gateway: %+v", got)
	}
}

func TestHandleDiscussionMessagesFragment_GatewayError(t *testing.T) {
	// A gateway failure must surface as a non-200 so htmx flips the reader's
	// indicator to "Offline" rather than silently going stale.
	gw := newFake().onErr(http.MethodGet, "/v1/discussions/d1", errMeterDown)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionMessagesFragment(rec,
		ctxReq(http.MethodGet, "/discussions/d1/messages?since=x", "", map[string]string{"id": "d1"}))
	if rec.Code == http.StatusOK {
		t.Fatalf("status = 200, want a non-200 so the indicator goes Offline")
	}
}

// #601 — the initial discussion load surfaces HasOlder/OlderCursor for the
// "Load older messages" control, independent of the live-poll cursor.
func TestHandleDiscussionDetail_HasOlder(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200,
		`{"discussion_id":"d1","topic":"CSS","status":"open","messages":[{"message_id":"m1","author_username":"kai","body":"hi"}],"has_older":true,"prev_cursor":"2026-06-30T11:00:00.1Z"}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionDetail(rec, ctxReq(http.MethodGet, "/discussions/d1", "", map[string]string{"id": "d1"}))
	body := rec.Body.String()
	if !strings.Contains(body, "Load older messages") {
		t.Errorf("expected the Load-older control when has_older=true: %s", body)
	}
	if !strings.Contains(body, "before=2026-06-30T11:00:00.1Z") {
		t.Errorf("Load-older control must point at prev_cursor: %s", body)
	}
}

func TestHandleDiscussionDetail_NoOlder(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200,
		`{"discussion_id":"d1","topic":"CSS","status":"open","messages":[{"message_id":"m1","author_username":"kai","body":"hi"}],"has_older":false}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionDetail(rec, ctxReq(http.MethodGet, "/discussions/d1", "", map[string]string{"id": "d1"}))
	body := rec.Body.String()
	if strings.Contains(body, "Load older messages") {
		t.Errorf("must not offer Load-older when has_older=false: %s", body)
	}
	if !strings.Contains(body, "Start of conversation") {
		t.Errorf("expected the end-of-history marker: %s", body)
	}
}

// #601 — the manual "Load older messages" endpoint: independent of the
// live-poll's forward cursor, forwards ?before= to the gateway, and renders
// older cards + a new control (or the end marker) to prepend above the thread.
func TestHandleDiscussionMessagesOlder(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200,
		`{"discussion_id":"d1","messages":[{"message_id":"m0","author_username":"kai","body":"ancient history"}],"has_older":true,"prev_cursor":"2026-06-30T10:00:00.1Z"}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionMessagesOlder(rec,
		ctxReq(http.MethodGet, "/discussions/d1/messages/older?before=2026-06-30T11:00:00Z", "", map[string]string{"id": "d1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "ancient history") {
		t.Errorf("older message not rendered: %s", body)
	}
	if !strings.Contains(body, "before=2026-06-30T10:00:00.1Z") {
		t.Errorf("new control must point at the advanced prev_cursor for the next click: %s", body)
	}
	if got := gw.lastTo(http.MethodGet, "/v1/discussions/d1"); got == nil || !strings.Contains(got.path, "before=2026-06-30T11") {
		t.Errorf("before cursor not forwarded to the gateway: %+v", got)
	}
}

func TestHandleDiscussionMessagesOlder_LastPage(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/discussions/d1", 200,
		`{"discussion_id":"d1","messages":[{"message_id":"m0","author_username":"kai","body":"the very first message"}],"has_older":false}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionMessagesOlder(rec,
		ctxReq(http.MethodGet, "/discussions/d1/messages/older?before=2026-06-30T11:00:00Z", "", map[string]string{"id": "d1"}))
	body := rec.Body.String()
	if !strings.Contains(body, "Start of conversation") {
		t.Errorf("expected the end-of-history marker, got: %s", body)
	}
	if strings.Contains(body, "Load older messages") {
		t.Errorf("must not offer another Load-older click once exhausted: %s", body)
	}
}

func TestHandleDiscussionMessagesOlder_GatewayError(t *testing.T) {
	gw := newFake().onErr(http.MethodGet, "/v1/discussions/d1", errMeterDown)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleDiscussionMessagesOlder(rec,
		ctxReq(http.MethodGet, "/discussions/d1/messages/older?before=x", "", map[string]string{"id": "d1"}))
	if rec.Code == http.StatusOK {
		t.Fatalf("status = 200, want a non-200 on gateway failure")
	}
}

func TestHandleNotificationBadge(t *testing.T) {
	// The bell fragment re-renders the live count and re-arms its own poll. The
	// notifications body is the bare array (ADR-0139); the cadence rides the
	// X-Live-Poll-Seconds header (ADR-0141), which the fake doesn't set here, so
	// the bell falls back to the 5s default — the header path is exercised live.
	gw := newFake().on(http.MethodGet, "/v1/notifications", 200, `[{"id":"n1"},{"id":"n2"}]`)
	srv := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleNotificationBadge(rec, ctxReq(http.MethodGet, "/notifications/badge", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="col-bell"`) || !strings.Contains(body, `hx-swap="outerHTML"`) {
		t.Errorf("badge must render the self-swapping bell: %s", body)
	}
	if !strings.Contains(body, ">2<") {
		t.Errorf("badge must show the live unseen count (2): %s", body)
	}
	if !strings.Contains(body, "every 5s") {
		t.Errorf("bell must re-arm at the default cadence (5s) when no header is set: %s", body)
	}
}

func TestHandlePostDiscussionMessage(t *testing.T) {
	t.Run("success redirects back to the discussion", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/discussions/d1/messages", 200, `{"status":"ok"}`)
		srv := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		srv.handlePostDiscussionMessage(rec, ctxReq(http.MethodPost, "/discussions/d1/messages", "text=hello", map[string]string{"id": "d1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/discussions/d1" {
			t.Errorf("Location = %q", loc)
		}
	})
	t.Run("gateway error → 502", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/discussions/d1/messages", 500, "boom")
		srv := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		srv.handlePostDiscussionMessage(rec, ctxReq(http.MethodPost, "/discussions/d1/messages", "text=hello", map[string]string{"id": "d1"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
	})
	t.Run("blank text redirects without calling gateway", func(t *testing.T) {
		gw := newFake()
		srv := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		srv.handlePostDiscussionMessage(rec, ctxReq(http.MethodPost, "/discussions/d1/messages", "text=", map[string]string{"id": "d1"}))
		if gw.lastTo(http.MethodPost, "/v1/discussions/d1/messages") != nil {
			t.Errorf("gateway should not be called for blank text")
		}
	})
}

func TestHandleForumArchive_RedirectsToListOnSuccess(t *testing.T) {
	reg := newFake().on(http.MethodPost, "/v1/forums/f1/archive", 200, `{"status":"ok"}`)
	srv := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	srv.handleForumArchive(rec, ctxReq(http.MethodPost, "/forums/f1/archive", "", map[string]string{"id": "f1"}))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/forums" {
		t.Fatalf("code=%d loc=%q, want 303 → /forums", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandleForumArchive_DeniedReturnsToForum(t *testing.T) {
	reg := newFake().on(http.MethodPost, "/v1/forums/f1/archive", 403, `{"status":"denied"}`)
	srv := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	srv.handleForumArchive(rec, ctxReq(http.MethodPost, "/forums/f1/archive", "", map[string]string{"id": "f1"}))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/forums/f1" {
		t.Fatalf("code=%d loc=%q, want 303 back to the forum", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandleForumDetail_CollectiveInstancesAdminOnlyInPicker(t *testing.T) {
	// ADR-0091: collective instances are bound by collective admins only — the
	// picker offers them (suffixed) to admins and hides them from plain owners.
	gw := newFake().
		on(http.MethodGet, "/v1/forums/f1", 200, `{"forum_id":"f1","name":"General","can_manage":true,"owns":true,"discussions":[]}`).
		on(http.MethodGet, "/v1/forums/f1/bindings", 200, `{"bindings":[]}`).
		on(http.MethodGet, "/v1/integrations", 200, `{"integrations":[{"id":"ci-1","owner_scope":"collective","adapter_type":"slack","display_name":"Eyelock Slack","enabled_spines":["discuss"]}]}`)
	srv := newTestServer(t, nil, gw, nil)

	// A plain owner: no collective instances offered.
	rec := httptest.NewRecorder()
	srv.handleForumDetail(rec, ctxReq(http.MethodGet, "/forums/f1", "", map[string]string{"id": "f1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "· collective") {
		t.Error("a non-admin owner must not be offered collective instances")
	}

	// A collective admin: sees them, suffixed.
	sess := testSession()
	sess.IsCollectiveAdmin = true
	r := ctxReqSession(http.MethodGet, "/forums/f1", "", sess)
	r.SetPathValue("id", "f1")
	rec = httptest.NewRecorder()
	srv.handleForumDetail(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Eyelock Slack · collective") {
		t.Error("collective instance should appear in the admin's binding picker, suffixed")
	}
}

func TestHandleAnnouncementsSeen(t *testing.T) {
	reg := newFake().on(http.MethodPut, "/v1/me/preferences", 200, `{"status":"ok"}`)
	srv := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/announcements/seen", "", nil)
	r.Header.Set("Referer", "https://"+r.Host+"/home")
	rec := httptest.NewRecorder()
	srv.handleAnnouncementsSeen(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/home" {
		t.Errorf("redirect to %q, want /home", loc)
	}
}

func TestHandleAnnouncementsSeen_NoReferer(t *testing.T) {
	reg := newFake().on(http.MethodPut, "/v1/me/preferences", 200, `{"status":"ok"}`)
	srv := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	srv.handleAnnouncementsSeen(rec, ctxReq(http.MethodPost, "/announcements/seen", "", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Errorf("redirect to %q, want /", loc)
	}
}

func TestHandleForumDetail_AnnouncementMarksSeen(t *testing.T) {
	gw := newFake().
		on(http.MethodGet, "/v1/forums/f1", 200,
			`{"forum_id":"f1","name":"Announcements","is_announcement":true,"discussions":[]}`).
		on(http.MethodGet, "/v1/forums/f1/bindings", 200, `{"bindings":[]}`)
	reg := newFake().on(http.MethodPut, "/v1/me/preferences", 200, `{"status":"ok"}`)
	srv := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleForumDetail(rec, ctxReq(http.MethodGet, "/forums/f1", "", map[string]string{"id": "f1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	// Visiting an announcement forum should fire a preferences PUT (mark-seen).
	if reg.lastTo(http.MethodPut, "/v1/me/preferences") == nil {
		t.Error("expected preferences PUT to mark announcements seen")
	}
	if !strings.Contains(rec.Body.String(), "announcements") {
		t.Errorf("expected announcements badge in body")
	}
}
