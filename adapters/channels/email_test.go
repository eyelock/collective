package channels

import (
	"context"
	"errors"
	"net/mail"
	"net/smtp"
	"strings"
	"testing"

	emailadapter "github.com/eyelock/collective/adapters/email"
)

func testEmailCfg() emailadapter.Config {
	return emailadapter.Config{
		SMTPHost:    "localhost",
		SMTPPort:    "1025",
		Security:    emailadapter.SecurityNone,
		FromAddress: "noreply@test",
	}
}

func newTestEmailAdapter(sendMail func(string, smtp.Auth, string, []string, []byte) error) *EmailAdapter {
	return &EmailAdapter{cfg: testEmailCfg(), sendMail: sendMail}
}

func TestNewEmailAdapterFromCreds(t *testing.T) {
	a := NewEmailAdapterFromCreds(map[string]string{
		"smtp_host":     "localhost",
		"smtp_port":     "1025",
		"smtp_security": "none",
		"from_address":  "noreply@collective.local",
	}, nil)
	if a == nil {
		t.Fatal("NewEmailAdapterFromCreds returned nil")
	}
	if a.cfg.SMTPHost != "localhost" || a.cfg.SMTPPort != "1025" || a.cfg.FromAddress != "noreply@collective.local" {
		t.Errorf("cfg not set correctly: %+v", a.cfg)
	}
	if a.sendMail == nil {
		t.Error("sendMail should be set by constructor")
	}
}

func TestEmailAdapter_Type(t *testing.T) {
	a := newTestEmailAdapter(nil)
	if got := a.Type(); got != "email" {
		t.Errorf("Type() = %q, want email", got)
	}
}

func TestEmailAdapter_Deliver_Success(t *testing.T) {
	var capturedTo []string
	a := newTestEmailAdapter(func(_ string, _ smtp.Auth, _ string, to []string, _ []byte) error {
		capturedTo = to
		return nil
	})
	d := DeliveryRequest{
		Address:        "partner@example.com",
		RecipientName:  "Alice",
		Preview:        "You have a new message",
		DeepLink:       "http://localhost:7500/inbox",
		SubjectID:      "abc-123",
		CollectiveSlug: "c0",
		Type:           "question_received",
	}
	status, err := a.Deliver(context.Background(), d)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != StatusOK {
		t.Errorf("status = %q, want %q", status, StatusOK)
	}
	if len(capturedTo) != 1 || capturedTo[0] != "partner@example.com" {
		t.Errorf("to = %v, want [partner@example.com]", capturedTo)
	}
}

func TestEmailAdapter_Deliver_SMTPError(t *testing.T) {
	a := newTestEmailAdapter(func(_ string, _ smtp.Auth, _ string, _ []string, _ []byte) error {
		return errors.New("connection refused")
	})
	status, err := a.Deliver(context.Background(), DeliveryRequest{Address: "x@y.com"})
	if err == nil {
		t.Error("expected error, got nil")
	}
	if status != StatusRetry {
		t.Errorf("status = %q, want %q", status, StatusRetry)
	}
}

func TestEmailAdapter_Deliver_FromName(t *testing.T) {
	var capturedMsg []byte
	cfg := testEmailCfg()
	cfg.FromName = "Collective"
	a := &EmailAdapter{cfg: cfg, sendMail: func(_ string, _ smtp.Auth, _ string, _ []string, msg []byte) error {
		capturedMsg = msg
		return nil
	}}
	_, err := a.Deliver(context.Background(), DeliveryRequest{Address: "x@y.com", Type: "question_received"})
	if err != nil {
		t.Fatal(err)
	}
	if string(capturedMsg) == "" {
		t.Error("expected message to be captured")
	}
}

// A member's reply by email has to carry the token their notification brought.
func TestEmailAdapter_CarriesTheReplyToken(t *testing.T) {
	var sent string
	a := newTestEmailAdapter(func(_ string, _ smtp.Auth, _ string, _ []string, msg []byte) error {
		sent = string(msg)
		return nil
	})
	for _, c := range []struct {
		token string
		want  bool
	}{{"tok-123", true}, {"", false}} {
		if _, err := a.Deliver(context.Background(), DeliveryRequest{Address: "k@x.io", ReplyToken: c.token}); err != nil {
			t.Fatal(err)
		}
		headers, _, _ := strings.Cut(sent, "\r\n\r\n")
		if got := strings.Contains(headers, "X-Collective-Reply-Token: "+c.token); got != c.want {
			t.Errorf("token %q: header present = %v, want %v", c.token, got, c.want)
		}
	}
}

// The Reply-To address is what a mail app sends a reply to.
func TestEmailAdapter_SetsTheReplyAddress(t *testing.T) {
	var sent string
	a := newTestEmailAdapter(func(_ string, _ smtp.Auth, _ string, _ []string, msg []byte) error {
		sent = string(msg)
		return nil
	})
	const address = "noreply+abc@x.io"
	for _, replyTo := range []string{address, ""} {
		if _, err := a.Deliver(context.Background(), DeliveryRequest{Address: "k@x.io", ReplyTo: replyTo, ReplyToken: "tok"}); err != nil {
			t.Fatal(err)
		}
		m, err := mail.ReadMessage(strings.NewReader(sent))
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Header.Get("Reply-To"); got != replyTo {
			t.Errorf("Reply-To = %q, want %q", got, replyTo)
		}
		if got := m.Header.Get("X-Collective-Reply-Token"); got != "tok" {
			t.Errorf("token header = %q", got)
		}
	}
}

// A notification with a reply address names its thread in the subject too.
func TestEmailAdapter_MarksTheSubject(t *testing.T) {
	var sent string
	a := newTestEmailAdapter(func(_ string, _ smtp.Auth, _ string, _ []string, msg []byte) error {
		sent = string(msg)
		return nil
	})
	const thread = "7b0c9a52-3f1e-4d8a-9c64-2f5b1e0a7d33"
	for replyTo, want := range map[string]string{
		"noreply+abc@x.io": Subject("review_turn") + " [ref 2f5b1e0a7d33]",
		"":                 Subject("review_turn"),
	} {
		d := DeliveryRequest{Address: "k@x.io", Type: "review_turn", SubjectID: thread, ReplyTo: replyTo}
		if _, err := a.Deliver(context.Background(), d); err != nil {
			t.Fatal(err)
		}
		m, err := mail.ReadMessage(strings.NewReader(sent))
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Header.Get("Subject"); got != want {
			t.Errorf("Subject = %q, want %q", got, want)
		}
	}
}
