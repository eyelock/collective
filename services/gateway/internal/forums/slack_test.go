// slack_test.go — TestMirrorToSlack (moved here from package main's
// slack_mirror_test.go, ADR-0179 Tier 2 slice 8): it exercises mirrorToSlack,
// which is forums' own method, not the slackmirror package itself. The
// slackmirror package's own HTTP-level tests (TestNewSlackPoster_*,
// TestHTTPSlackPoster_Post) stay in package main's slack_mirror_test.go —
// they test the leaf adapter, not this domain.
package forums

import (
	"context"
	"errors"
	"testing"
)

func TestMirrorToSlack(t *testing.T) {
	t.Run("no-op when no poster configured", func(t *testing.T) {
		fs := &fakeStore{slackChannel: "C1"}
		d := depsFor(fs) // Slack nil
		d.mirrorToSlack(context.Background(), "c1", "d1", "hi", "")
		if fs.setThreadTS != "" {
			t.Fatal("should not persist a thread when no poster")
		}
	})
	t.Run("unbound forum is skipped", func(t *testing.T) {
		fk := &fakeSlack{}
		d := depsFor(&fakeStore{slackChannel: ""})
		d.Slack = fk
		d.mirrorToSlack(context.Background(), "c1", "d1", "hi", "")
		if fk.calls != 0 || fk.postAsCalls != 0 {
			t.Fatal("unbound forum must not post to Slack")
		}
	})
	t.Run("bound forum posts + persists thread anchor on first message", func(t *testing.T) {
		fk := &fakeSlack{ts: "1700000000.000200"}
		fs := &fakeStore{slackChannel: "C1", slackThread: ""}
		d := depsFor(fs)
		d.Slack = fk
		d.mirrorToSlack(context.Background(), "c1", "d1", "first post", "dana (Collective)")
		if fk.postAsCalls != 1 || fk.channel != "C1" || fk.text != "first post" {
			t.Fatalf("slack call wrong: %+v", fk)
		}
		if fk.username != "dana (Collective)" {
			t.Errorf("author label not passed to Slack as username, got %q", fk.username)
		}
		if fs.setThreadTS != "1700000000.000200" {
			t.Errorf("thread anchor not persisted, got %q", fs.setThreadTS)
		}
	})
	t.Run("existing thread replies in-thread, no re-persist", func(t *testing.T) {
		fk := &fakeSlack{ts: "x"}
		fs := &fakeStore{slackChannel: "C1", slackThread: "1700000000.000200"}
		d := depsFor(fs)
		d.Slack = fk
		d.mirrorToSlack(context.Background(), "c1", "d1", "reply", "")
		if fk.thread != "1700000000.000200" {
			t.Errorf("should reply in existing thread, got %q", fk.thread)
		}
		if fs.setThreadTS != "" {
			t.Errorf("should not re-persist thread anchor")
		}
	})
	t.Run("missing chat:write.customize falls back to a plain post", func(t *testing.T) {
		// A labelled post whose PostAs fails (workspace app lacks the scope) must
		// still mirror — retried as the app default — never dropped (ADR-0135).
		fk := &fakeSlack{ts: "1700000000.000300", postAsErr: errors.New("missing_scope")}
		fs := &fakeStore{slackChannel: "C1", slackThread: ""}
		d := depsFor(fs)
		d.Slack = fk
		d.mirrorToSlack(context.Background(), "c1", "d1", "hi", "dana (Collective)")
		if fk.postAsCalls != 1 || fk.calls != 1 {
			t.Fatalf("want PostAs attempted then Post fallback, got %+v", fk)
		}
		if fs.setThreadTS != "1700000000.000300" {
			t.Errorf("fallback post should still persist the thread anchor, got %q", fs.setThreadTS)
		}
	})
	t.Run("post failure is logged and swallowed", func(t *testing.T) {
		// No authorLabel → no PostAs retry path; PostAs itself fails outright.
		fk := &fakeSlack{postAsErr: errors.New("rate_limited")}
		fs := &fakeStore{slackChannel: "C1", slackThread: ""}
		d := depsFor(fs)
		d.Slack = fk
		d.mirrorToSlack(context.Background(), "c1", "d1", "hi", "")
		if fs.setThreadTS != "" {
			t.Errorf("a failed post must not persist a thread anchor")
		}
	})
	t.Run("thread anchor persist failure is logged and swallowed", func(t *testing.T) {
		fk := &fakeSlack{ts: "1700000000.000400"}
		fs := &fakeStore{slackChannel: "C1", slackThread: "", setThreadTSErr: errors.New("db down")}
		d := depsFor(fs)
		d.Slack = fk
		// Must not panic even though the persist call fails.
		d.mirrorToSlack(context.Background(), "c1", "d1", "hi", "")
		if fk.postAsCalls != 1 {
			t.Fatalf("expected the post itself to still succeed, got %d calls", fk.postAsCalls)
		}
	})
}
