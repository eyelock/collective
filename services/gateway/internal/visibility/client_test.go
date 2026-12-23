// Client against a stub registry: the happy decode paths, the fail-closed
// shortcuts, and the non-200 error shape (ADR-0099 §4).
package visibility

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/auth"
)

func stubVisibilityRegistry(t *testing.T, status int, body string) (*Client, *string) {
	t.Helper()
	signer, err := auth.GenerateSigner("test-collective")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Header.Get("Authorization") == "" {
			t.Error("internal read sent without a call-token")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, Signer: signer, HTTP: srv.Client()}, &gotPath
}

func TestVisibilityClient_Standing(t *testing.T) {
	t.Run("decodes the standing", func(t *testing.T) {
		vc, gotPath := stubVisibilityRegistry(t, http.StatusOK, `{"standing":"associate"}`)
		st, err := vc.Standing(context.Background(), "c-uuid", "11111111-1111-1111-1111-111111111111")
		if err != nil || st != "associate" {
			t.Fatalf("standing = %q err = %v, want associate", st, err)
		}
		if !strings.HasSuffix(*gotPath, "/standing") {
			t.Errorf("path = %q, want …/standing", *gotPath)
		}
	})
	t.Run("empty id → error without a call", func(t *testing.T) {
		vc, gotPath := stubVisibilityRegistry(t, http.StatusOK, `{}`)
		if _, err := vc.Standing(context.Background(), "c-uuid", ""); err == nil {
			t.Fatal("want error for empty partner id")
		}
		if *gotPath != "" {
			t.Errorf("no request should have been made, got %q", *gotPath)
		}
	})
	t.Run("non-200 → error", func(t *testing.T) {
		vc, _ := stubVisibilityRegistry(t, http.StatusInternalServerError, `{"status":"error"}`)
		if _, err := vc.Standing(context.Background(), "c-uuid", "11111111-1111-1111-1111-111111111111"); err == nil {
			t.Fatal("want error on 500")
		}
	})
}

func TestVisibilityClient_VisibleTo(t *testing.T) {
	const a = "11111111-1111-1111-1111-111111111111"
	const b = "22222222-2222-2222-2222-222222222222"

	t.Run("decodes visible=false", func(t *testing.T) {
		vc, gotPath := stubVisibilityRegistry(t, http.StatusOK, `{"visible":false}`)
		visible, err := vc.VisibleTo(context.Background(), "c-uuid", a, b)
		if err != nil || visible {
			t.Fatalf("visible = %v err = %v, want false", visible, err)
		}
		if !strings.Contains(*gotPath, "/visible/") {
			t.Errorf("path = %q, want …/visible/…", *gotPath)
		}
	})
	t.Run("self is always visible, no call", func(t *testing.T) {
		vc, gotPath := stubVisibilityRegistry(t, http.StatusOK, `{"visible":false}`)
		visible, err := vc.VisibleTo(context.Background(), "c-uuid", a, a)
		if err != nil || !visible {
			t.Fatalf("visible = %v err = %v, want true", visible, err)
		}
		if *gotPath != "" {
			t.Errorf("no request should have been made, got %q", *gotPath)
		}
	})
	t.Run("missing ids → not visible, no call", func(t *testing.T) {
		vc, _ := stubVisibilityRegistry(t, http.StatusOK, `{"visible":true}`)
		if visible, err := vc.VisibleTo(context.Background(), "c-uuid", "", b); err != nil || visible {
			t.Fatalf("visible = %v err = %v, want false without error", visible, err)
		}
	})
	t.Run("non-200 → error (fail-closed at the caller)", func(t *testing.T) {
		vc, _ := stubVisibilityRegistry(t, http.StatusBadGateway, `oops`)
		if _, err := vc.VisibleTo(context.Background(), "c-uuid", a, b); err == nil {
			t.Fatal("want error on 502")
		}
	})
}
