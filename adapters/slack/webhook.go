package slack

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const maxEventBodyBytes = 1 << 20 // 1 MiB

// EventHandler receives verified Slack event payloads. The raw JSON body is
// passed as-is; callers unmarshal what they need.
type EventHandler interface {
	HandleEvent(ctx context.Context, body []byte) error
}

// Webhook is an http.Handler that validates Slack's HMAC-SHA256 request
// signature before passing verified payloads to an EventHandler.
//
// It handles the Slack URL-verification challenge automatically. No HTTP route
// is wired to this handler by default; it is the caller's responsibility to
// mount it under an appropriate path once binding configuration is in place
// (ADR-0066 §2.10 slice 1 — inbound gated behind binding config).
type Webhook struct {
	signingSecret string
	handler       EventHandler
}

// NewWebhook returns a Webhook that validates requests with signingSecret and
// dispatches verified events to h.
func NewWebhook(signingSecret string, h EventHandler) *Webhook {
	return &Webhook{signingSecret: signingSecret, handler: h}
}

// ServeHTTP implements http.Handler.
func (w *Webhook) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxEventBodyBytes))
	if err != nil {
		http.Error(rw, "read error", http.StatusBadRequest)
		return
	}
	if err := w.verifySignature(r, body); err != nil {
		http.Error(rw, "signature invalid", http.StatusUnauthorized)
		return
	}

	// Slack sends a url_verification challenge when a webhook endpoint is
	// first registered; respond with the challenge value.
	var env struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
	}
	_ = json.Unmarshal(body, &env)
	if env.Type == "url_verification" {
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(map[string]string{"challenge": env.Challenge})
		return
	}

	if err := w.handler.HandleEvent(r.Context(), body); err != nil {
		http.Error(rw, "handler error", http.StatusInternalServerError)
		return
	}
	rw.WriteHeader(http.StatusOK)
}

// verifySignature validates the Slack request signature per
// https://api.slack.com/authentication/verifying-requests-from-slack.
func (w *Webhook) verifySignature(r *http.Request, body []byte) error {
	return VerifyRequest(w.signingSecret, r, body)
}

// VerifyRequest checks a Slack Events API signature against one signing
// secret — exported so a multi-instance gateway can pick which registered
// integration a delivery belongs to (ADR-0086) before dispatching.
func VerifyRequest(signingSecret string, r *http.Request, body []byte) error {
	ts := r.Header.Get("X-Slack-Request-Timestamp")
	sig := r.Header.Get("X-Slack-Signature")
	if ts == "" || sig == "" {
		return fmt.Errorf("missing signature headers")
	}
	t, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid timestamp: %w", err)
	}
	// Reject replayed requests older than 5 minutes.
	if time.Since(time.Unix(t, 0)) > 5*time.Minute {
		return fmt.Errorf("request timestamp too old")
	}
	mac := hmac.New(sha256.New, []byte(signingSecret))
	_, _ = fmt.Fprintf(mac, "v0:%s:%s", ts, body)
	expected := "v0=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return fmt.Errorf("signature mismatch")
	}
	return nil
}
