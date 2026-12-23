package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/libs/svcclient"
)

// markSubjectSeen fires the gateway's subject-seen endpoint on thread-page
// views; the page must render regardless of the call's fate (best-effort).
func TestMarkSubjectSeen(t *testing.T) {
	t.Run("posts to the subject-seen endpoint", func(t *testing.T) {
		var gotMethod, gotPath string
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod, gotPath = r.Method, r.URL.Path
			w.WriteHeader(http.StatusOK)
		}))
		defer gw.Close()

		s := &server{gateway: svcclient.New(gw.URL)}
		s.markSubjectSeen(context.Background(), &session{AccessToken: "t"}, "conv-1")

		if gotMethod != http.MethodPost {
			t.Fatalf("method = %s, want POST", gotMethod)
		}
		if gotPath != "/v1/notifications/subject/conv-1/seen" {
			t.Fatalf("path = %s", gotPath)
		}
	})
	t.Run("empty subject is a no-op", func(t *testing.T) {
		called := false
		gw := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
		defer gw.Close()
		s := &server{gateway: svcclient.New(gw.URL)}
		s.markSubjectSeen(context.Background(), &session{AccessToken: "t"}, "")
		if called {
			t.Fatal("gateway should not be called for empty subject")
		}
	})
}
