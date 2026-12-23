package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestAnnouncementLastSeen(t *testing.T) {
	srv := newTestServer(t, nil, nil, nil)

	t.Run("unset → zero time", func(t *testing.T) {
		sess := testSession()
		sess.Prefs = map[string]json.RawMessage{}
		sess.PrefsLoaded = true
		got := srv.announcementLastSeen(context.Background(), sess)
		if !got.IsZero() {
			t.Errorf("expected zero time, got %v", got)
		}
	})

	t.Run("valid RFC3339 → parsed time", func(t *testing.T) {
		sess := testSession()
		sess.Prefs = map[string]json.RawMessage{
			prefReleaseAnnouncementLastSeen: json.RawMessage(`"2026-06-30T10:00:00Z"`),
		}
		sess.PrefsLoaded = true
		got := srv.announcementLastSeen(context.Background(), sess)
		want, _ := time.Parse(time.RFC3339, "2026-06-30T10:00:00Z")
		if !got.Equal(want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("malformed value → zero time", func(t *testing.T) {
		sess := testSession()
		sess.Prefs = map[string]json.RawMessage{
			prefReleaseAnnouncementLastSeen: json.RawMessage(`"not-a-date"`),
		}
		sess.PrefsLoaded = true
		got := srv.announcementLastSeen(context.Background(), sess)
		if !got.IsZero() {
			t.Errorf("expected zero time, got %v", got)
		}
	})
}

func TestMarkAnnouncementsSeen(t *testing.T) {
	reg := newFake().on(http.MethodPut, "/v1/me/preferences", 200, `{"status":"ok"}`)
	srv := newTestServer(t, reg, nil, nil)
	sess := testSession()
	sess.Prefs = map[string]json.RawMessage{}
	sess.PrefsLoaded = true
	sess.HasNewAnnouncements = true

	srv.markAnnouncementsSeen(context.Background(), sess)

	srv.mu.Lock()
	hasNew := sess.HasNewAnnouncements
	_, hasPref := sess.Prefs[prefReleaseAnnouncementLastSeen]
	srv.mu.Unlock()

	if hasNew {
		t.Error("HasNewAnnouncements should be false after markAnnouncementsSeen")
	}
	if !hasPref {
		t.Error("pref cache should hold release_announcement_last_seen after mark")
	}
}

func TestCheckAnnouncements(t *testing.T) {
	futureTS := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	pastTS := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	lastSeen := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)

	makeForumResp := func(isAnn bool, latestDiscussionAt string) string {
		ann := "false"
		if isAnn {
			ann = "true"
		}
		lat := ""
		if latestDiscussionAt != "" {
			lat = `,"latest_discussion_at":"` + latestDiscussionAt + `"`
		}
		return `{"forums":[{"forum_id":"f1","name":"News","is_announcement":` + ann + lat + `}]}`
	}

	run := func(t *testing.T, forumsBody string, lastSeenPref string) (hasNew bool) {
		t.Helper()
		gw := newFake().on(http.MethodGet, "/v1/forums", 200, forumsBody)
		srv := newTestServer(t, nil, gw, nil)
		sess := testSession()
		sess.Prefs = map[string]json.RawMessage{}
		sess.PrefsLoaded = true
		if lastSeenPref != "" {
			b, _ := json.Marshal(lastSeenPref)
			sess.Prefs[prefReleaseAnnouncementLastSeen] = b
		}
		srv.checkAnnouncements(context.Background(), sess)
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return sess.HasNewAnnouncements
	}

	t.Run("no announcement forums → false", func(t *testing.T) {
		if run(t, makeForumResp(false, futureTS), "") {
			t.Error("non-announcement forum should not trigger HasNewAnnouncements")
		}
	})

	t.Run("announcement forum, no last_seen, has discussion → true", func(t *testing.T) {
		if !run(t, makeForumResp(true, futureTS), "") {
			t.Error("new discussion with no last_seen should set HasNewAnnouncements")
		}
	})

	t.Run("announcement forum, discussion newer than last_seen → true", func(t *testing.T) {
		if !run(t, makeForumResp(true, futureTS), lastSeen) {
			t.Error("discussion newer than last_seen should set HasNewAnnouncements")
		}
	})

	t.Run("announcement forum, discussion older than last_seen → false", func(t *testing.T) {
		if run(t, makeForumResp(true, pastTS), lastSeen) {
			t.Error("discussion older than last_seen should not set HasNewAnnouncements")
		}
	})

	t.Run("announcement forum, no discussions → false", func(t *testing.T) {
		if run(t, makeForumResp(true, ""), "") {
			t.Error("forum with no discussions should not set HasNewAnnouncements")
		}
	})

	t.Run("checked twice, gateway only called once", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/forums", 200, makeForumResp(true, futureTS))
		srv := newTestServer(t, nil, gw, nil)
		sess := testSession()
		sess.Prefs = map[string]json.RawMessage{}
		sess.PrefsLoaded = true
		srv.checkAnnouncements(context.Background(), sess)
		srv.checkAnnouncements(context.Background(), sess)
		callCount := 0
		for _, s := range gw.seen {
			if s.method == http.MethodGet && s.path == "/v1/forums" {
				callCount++
			}
		}
		if callCount != 1 {
			t.Errorf("gateway called %d times, want 1 (AnnouncementsChecked gate)", callCount)
		}
	})
}
