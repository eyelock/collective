// slack_mirror_test.go — tests for the slackmirror leaf package itself
// (internal/slackmirror). TestMirrorToSlack, which exercises forums' own
// mirrorToSlack method, moved to internal/forums/slack_test.go alongside the
// rest of the forums domain (ADR-0179 Tier 2 slice 8).
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/slackmirror"
)

func TestNewSlackPoster_NilWithoutToken(t *testing.T) {
	if slackmirror.NewPoster("https://slack.com/api", "") != nil {
		t.Fatal("no token must yield a nil (no-op) poster")
	}
	if slackmirror.NewPoster("", "xoxb-123") == nil {
		t.Fatal("a token should yield a poster")
	}
}

func TestHTTPSlackPoster_Post(t *testing.T) {
	t.Run("ok returns ts; threads when given a thread_ts", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/chat.postMessage" {
				t.Errorf("path = %s", r.URL.Path)
			}
			_, _ = w.Write([]byte(`{"ok":true,"ts":"1700000000.000100"}`))
		}))
		defer srv.Close()
		p := slackmirror.NewPoster(srv.URL, "xoxb-test")
		ts, err := p.Post(context.Background(), "C1", "", "hello")
		if err != nil || ts != "1700000000.000100" {
			t.Fatalf("ts=%q err=%v", ts, err)
		}
	})
	t.Run("ok:false is an error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"ok":false,"error":"channel_not_found"}`))
		}))
		defer srv.Close()
		p := slackmirror.NewPoster(srv.URL, "xoxb-test")
		if _, err := p.Post(context.Background(), "C1", "", "hi"); err == nil {
			t.Fatal("expected error on ok:false")
		}
	})
	t.Run("non-200 is an error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		p := slackmirror.NewPoster(srv.URL, "xoxb-test")
		if _, err := p.Post(context.Background(), "C1", "", "hi"); err == nil {
			t.Fatal("expected error on non-200")
		}
	})
}
