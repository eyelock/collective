// conciergeSettingsClient against a stub registry: the happy decode path,
// token forwarding, and the non-200/decode-error shapes.
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func stubConciergeSettingsRegistry(t *testing.T, status int, body string) (*conciergeSettingsClient, *string) {
	t.Helper()
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &conciergeSettingsClient{baseURL: srv.URL, http: srv.Client()}, &gotAuth
}

func TestConciergeSettingsClient_Get(t *testing.T) {
	t.Run("decodes a successful response and forwards the bearer token", func(t *testing.T) {
		c, gotAuth := stubConciergeSettingsRegistry(t, http.StatusOK,
			`{"system_prompt":"Be terse.","bio":"I'm an operator."}`)
		v, err := c.Get(context.Background(), "the-token")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if v.SystemPrompt != "Be terse." || v.Bio != "I'm an operator." {
			t.Errorf("got %+v", v)
		}
		if *gotAuth != "Bearer the-token" {
			t.Errorf("Authorization = %q, want Bearer the-token", *gotAuth)
		}
	})

	t.Run("non-200 upstream returns an error", func(t *testing.T) {
		c, _ := stubConciergeSettingsRegistry(t, http.StatusNotFound, `{"error":"not found"}`)
		if _, err := c.Get(context.Background(), "tok"); err == nil {
			t.Fatal("want error for 404 upstream")
		}
	})

	t.Run("invalid JSON body returns a decode error", func(t *testing.T) {
		c, _ := stubConciergeSettingsRegistry(t, http.StatusOK, `not json`)
		if _, err := c.Get(context.Background(), "tok"); err == nil {
			t.Fatal("want decode error for invalid JSON")
		}
	})

	t.Run("no token still sends the request without an Authorization header", func(t *testing.T) {
		c, gotAuth := stubConciergeSettingsRegistry(t, http.StatusOK, `{}`)
		if _, err := c.Get(context.Background(), ""); err != nil {
			t.Fatalf("Get: %v", err)
		}
		if *gotAuth != "" {
			t.Errorf("Authorization = %q, want empty", *gotAuth)
		}
	})
}
