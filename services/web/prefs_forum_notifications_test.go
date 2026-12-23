package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestForumNotificationsEnabled covers the #365 read path — default true
// (opt-out), and honouring an explicit stored value either way.
func TestForumNotificationsEnabled(t *testing.T) {
	srv := newTestServer(t, nil, nil, nil)

	t.Run("unset → true (default notify)", func(t *testing.T) {
		sess := testSession()
		sess.Prefs = map[string]json.RawMessage{}
		sess.PrefsLoaded = true
		if !srv.forumNotificationsEnabled(context.Background(), sess, "f1") {
			t.Error("expected default true when unset")
		}
	})

	t.Run("explicit false → false", func(t *testing.T) {
		sess := testSession()
		sess.Prefs = map[string]json.RawMessage{
			"forum.f1.notifications": json.RawMessage(`false`),
		}
		sess.PrefsLoaded = true
		if srv.forumNotificationsEnabled(context.Background(), sess, "f1") {
			t.Error("expected false when explicitly turned off")
		}
	})

	t.Run("explicit true → true", func(t *testing.T) {
		sess := testSession()
		sess.Prefs = map[string]json.RawMessage{
			"forum.f1.notifications": json.RawMessage(`true`),
		}
		sess.PrefsLoaded = true
		if !srv.forumNotificationsEnabled(context.Background(), sess, "f1") {
			t.Error("expected true when explicitly on")
		}
	})

	t.Run("keys are per-forum — a toggle on f2 doesn't affect f1", func(t *testing.T) {
		sess := testSession()
		sess.Prefs = map[string]json.RawMessage{
			"forum.f2.notifications": json.RawMessage(`false`),
		}
		sess.PrefsLoaded = true
		if !srv.forumNotificationsEnabled(context.Background(), sess, "f1") {
			t.Error("f1 should still default true when only f2 is toggled off")
		}
	})
}

func TestSetForumNotifications(t *testing.T) {
	reg := newFake().on(http.MethodPut, "/v1/me/preferences", 200, `{"status":"ok"}`)
	srv := newTestServer(t, reg, nil, nil)
	sess := testSession()
	sess.Prefs = map[string]json.RawMessage{}
	sess.PrefsLoaded = true

	srv.setForumNotifications(context.Background(), sess, "f1", false)

	got := reg.lastTo(http.MethodPut, "/v1/me/preferences")
	if got == nil {
		t.Fatal("expected a preferences PUT")
	}
	if !srv.forumNotificationsEnabled(context.Background(), sess, "f2") {
		t.Error("toggling f1 off must not affect f2's default")
	}
	if srv.forumNotificationsEnabled(context.Background(), sess, "f1") {
		t.Error("cache should reflect the just-written false value for f1")
	}
}

func TestHandleForumNotificationsPref(t *testing.T) {
	t.Run("enabled=false → writes through and redirects to the Settings tab", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/me/preferences", 200, `{"status":"ok"}`)
		srv := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		srv.handleForumNotificationsPref(rec, ctxReq(http.MethodPost, "/forums/f1/notifications", "enabled=false", map[string]string{"id": "f1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if loc != "/forums/f1?flash=Notification+preference+saved.&tab=settings" {
			t.Errorf("Location = %q", loc)
		}
		put := reg.lastTo(http.MethodPut, "/v1/me/preferences")
		if put == nil {
			t.Fatal("expected a preferences PUT")
		}
	})
}
