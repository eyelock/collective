package channels

import (
	"context"
	"fmt"
	"net/smtp"
	"testing"

	emailadapter "github.com/eyelock/collective/adapters/email"
)

// TestRegistry_Dispatch covers factory routing: an unconfigured slack route
// (no bot_token in creds) → permanent_failure, and an unregistered adapter →
// permanent_failure. (The email branch does a real send, exercised separately.)
func TestRegistry_Dispatch(t *testing.T) {
	reg := NewRegistry()
	reg.Register("slack", func(creds map[string]string) ChannelAdapter { return NewSlackAdapterFromCreds(creds, nil) })
	tests := []struct {
		adapter    string
		creds      map[string]string
		wantStatus string
		wantErr    bool
	}{
		{"slack", map[string]string{}, StatusPermanentFailure, true}, // no bot_token → not configured
		{"telegram", nil, StatusPermanentFailure, true},              // no factory registered
		{"", nil, StatusPermanentFailure, true},
	}
	for _, tt := range tests {
		t.Run(tt.adapter, func(t *testing.T) {
			status, err := reg.Dispatch(context.Background(), tt.adapter, tt.creds, DeliveryRequest{})
			if status != tt.wantStatus {
				t.Errorf("status = %q, want %q", status, tt.wantStatus)
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

// TestRegistry_DispatchBindsCreds proves the factory receives the route's creds
// (each delivery binds to its own integration, not a global token).
func TestRegistry_DispatchBindsCreds(t *testing.T) {
	var gotToken string
	reg := NewRegistry()
	reg.Register("probe", func(creds map[string]string) ChannelAdapter {
		gotToken = creds["bot_token"]
		return stubAdapter{}
	})
	if _, err := reg.Dispatch(context.Background(), "probe", map[string]string{"bot_token": "xoxb-route-1"}, DeliveryRequest{}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if gotToken != "xoxb-route-1" {
		t.Errorf("factory got token %q, want xoxb-route-1", gotToken)
	}
}

type stubAdapter struct{}

func (stubAdapter) Type() string { return "probe" }
func (stubAdapter) Deliver(context.Context, DeliveryRequest) (string, error) {
	return StatusOK, nil
}

func TestEmailAdapter_DeliversComposedMessage(t *testing.T) {
	var gotFrom, gotAddr string
	var gotTo []string
	var gotMsg []byte
	a := &EmailAdapter{
		cfg: emailadapter.Config{SMTPHost: "mail", SMTPPort: "1025", FromAddress: "noreply@collective.local"},
		sendMail: func(addr string, _ smtp.Auth, from string, to []string, msg []byte) error {
			gotAddr, gotFrom, gotTo, gotMsg = addr, from, to, msg
			return nil
		},
	}

	status, err := a.Deliver(context.Background(), DeliveryRequest{
		Address: "kai@example.com", Type: "review_turn", Preview: "Sam replied",
		DeepLink: "http://web/reviews/t-1", CollectiveSlug: "c0", SubjectID: "t-1", RecipientName: "Kai",
	})
	if status != StatusOK || err != nil {
		t.Fatalf("got (%q,%v), want ok", status, err)
	}
	if gotAddr != "mail:1025" || gotFrom != "noreply@collective.local" || len(gotTo) != 1 || gotTo[0] != "kai@example.com" {
		t.Errorf("envelope wrong: addr=%q from=%q to=%v", gotAddr, gotFrom, gotTo)
	}
	body := string(gotMsg)
	for _, want := range []string{"Subject: [Collective] New reply on your review thread",
		"Auto-Submitted: auto-generated", "X-Collective-Subject-ID: t-1", "http://web/reviews/t-1"} {
		if !contains(body, want) {
			t.Errorf("message missing %q\n--- got ---\n%s", want, body)
		}
	}
}

func TestEmailAdapter_SendFailureRetries(t *testing.T) {
	a := &EmailAdapter{
		cfg:      emailadapter.Config{SMTPHost: "mail", SMTPPort: "1025", FromAddress: "x@y"},
		sendMail: func(string, smtp.Auth, string, []string, []byte) error { return fmt.Errorf("connection refused") },
	}
	status, err := a.Deliver(context.Background(), DeliveryRequest{Address: "k@e.com", Type: "question_received"})
	if status != StatusRetry || err == nil {
		t.Fatalf("got (%q,%v), want retry", status, err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
