package slack

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testSecret = "test-signing-secret"

func signedRequest(t *testing.T, ts, body string) *http.Request {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(testSecret))
	_, _ = fmt.Fprintf(mac, "v0:%s:%s", ts, body)
	sig := "v0=" + hex.EncodeToString(mac.Sum(nil))
	r := httptest.NewRequest(http.MethodPost, "/slack/events", strings.NewReader(body))
	r.Header.Set("X-Slack-Request-Timestamp", ts)
	r.Header.Set("X-Slack-Signature", sig)
	return r
}

func nowTS() string { return fmt.Sprintf("%d", time.Now().Unix()) }

type countHandler struct{ calls int }

func (h *countHandler) HandleEvent(_ context.Context, _ []byte) error {
	h.calls++
	return nil
}

func TestWebhook_URLVerification(t *testing.T) {
	h := &countHandler{}
	wh := NewWebhook(testSecret, h)
	body := `{"type":"url_verification","challenge":"abc123"}`
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, signedRequest(t, nowTS(), body))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "abc123") {
		t.Errorf("challenge not echoed: %s", rr.Body.String())
	}
	if h.calls != 0 {
		t.Error("url_verification must not reach event handler")
	}
}

func TestWebhook_ValidEvent(t *testing.T) {
	h := &countHandler{}
	wh := NewWebhook(testSecret, h)
	body := `{"type":"event_callback","event":{"type":"message","text":"hi"}}`
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, signedRequest(t, nowTS(), body))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if h.calls != 1 {
		t.Errorf("handler called %d times, want 1", h.calls)
	}
}

func TestWebhook_BadSignature(t *testing.T) {
	wh := NewWebhook(testSecret, &countHandler{})
	r := httptest.NewRequest(http.MethodPost, "/slack/events", strings.NewReader(`{}`))
	r.Header.Set("X-Slack-Request-Timestamp", nowTS())
	r.Header.Set("X-Slack-Signature", "v0=badhash")
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, r)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}

func TestWebhook_MissingHeaders(t *testing.T) {
	wh := NewWebhook(testSecret, &countHandler{})
	r := httptest.NewRequest(http.MethodPost, "/slack/events", strings.NewReader(`{}`))
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, r)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}

func TestWebhook_ReplayedRequest(t *testing.T) {
	wh := NewWebhook(testSecret, &countHandler{})
	// Timestamp 10 minutes in the past.
	old := fmt.Sprintf("%d", time.Now().Add(-10*time.Minute).Unix())
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, signedRequest(t, old, `{}`))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}
