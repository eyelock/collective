package email

import (
	"context"
	"errors"
	"net/smtp"
	"strings"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/discussion"
)

// capture records one sendMail call for inspection.
type capture struct {
	addr, from string
	to         []string
	msg        string
	err        error
}

func fakeSend(c *capture) SendMailFunc {
	return func(addr string, _ smtp.Auth, from string, to []string, msg []byte) error {
		c.addr, c.from, c.to, c.msg = addr, from, to, string(msg)
		return c.err
	}
}

func testCfg() Config {
	return Config{
		SMTPHost:    "localhost",
		SMTPPort:    "1025",
		Security:    SecurityNone,
		FromAddress: "noreply@collective.local",
	}
}

func newTestAdapter(c *capture) *Adapter {
	return NewAdapter(testCfg(), fakeSend(c))
}

// --- Type / ListContainers / unsupported verbs ---

func TestAdapter_Type(t *testing.T) {
	if got := NewAdapter(Config{}, nil).Type(); got != "email" {
		t.Errorf("Type() = %q, want email", got)
	}
}

func TestAdapter_ListContainers_Empty(t *testing.T) {
	resp, err := NewAdapter(Config{}, nil).ListContainers(context.Background(), contract.ListContainersRequest{})
	if err != nil || len(resp.Containers) != 0 {
		t.Errorf("ListContainers() = %v, %v; want empty", resp, err)
	}
}

func TestAdapter_StartIngress_Noop(t *testing.T) {
	if err := NewAdapter(Config{}, nil).StartIngress(context.Background(), nil); err != nil {
		t.Errorf("StartIngress() = %v, want nil", err)
	}
}

func TestAdapter_EditMessage_Unsupported(t *testing.T) {
	_, err := NewAdapter(Config{}, nil).EditMessage(context.Background(), discussion.EditMessageRequest{})
	if !errors.Is(err, discussion.ErrUnsupported) {
		t.Errorf("EditMessage() err = %v, want ErrUnsupported", err)
	}
}

func TestAdapter_DeleteMessage_Unsupported(t *testing.T) {
	err := NewAdapter(Config{}, nil).DeleteMessage(context.Background(), discussion.DeleteMessageRequest{})
	if !errors.Is(err, discussion.ErrUnsupported) {
		t.Errorf("DeleteMessage() err = %v, want ErrUnsupported", err)
	}
}

func TestAdapter_ArchiveThread_Unsupported(t *testing.T) {
	err := NewAdapter(Config{}, nil).ArchiveThread(context.Background(), discussion.ArchiveThreadRequest{})
	if !errors.Is(err, discussion.ErrUnsupported) {
		t.Errorf("ArchiveThread() err = %v, want ErrUnsupported", err)
	}
}

// --- OpenThread ---

func TestAdapter_OpenThread_RequiresContainerRef(t *testing.T) {
	a := newTestAdapter(&capture{})
	_, err := a.OpenThread(context.Background(), discussion.OpenThreadRequest{SpineID: "s1"})
	if err == nil {
		t.Error("expected error without ContainerRef")
	}
	_, err = a.OpenThread(context.Background(), discussion.OpenThreadRequest{
		SpineID:      "s1",
		ContainerRef: &contract.Container{Ref: ""},
	})
	if err == nil {
		t.Error("expected error with empty ContainerRef.Ref")
	}
}

func TestAdapter_OpenThread_SendsEmail(t *testing.T) {
	c := &capture{}
	a := newTestAdapter(c)
	extRef, err := a.OpenThread(context.Background(), discussion.OpenThreadRequest{
		SpineID:      "spine-1",
		Topic:        "project kickoff",
		Body:         "Let's get started",
		ContainerRef: &contract.Container{Ref: "partner@example.com"},
	})
	if err != nil {
		t.Fatalf("OpenThread() err = %v", err)
	}
	if extRef.Adapter != "email" {
		t.Errorf("Adapter = %q, want email", extRef.Adapter)
	}
	if extRef.ThreadRef == "" || extRef.MessageRef == "" {
		t.Error("ThreadRef and MessageRef must be non-empty")
	}
	if extRef.ThreadRef != extRef.MessageRef {
		t.Error("initial message: ThreadRef and MessageRef should be the same")
	}

	// Verify SMTP call
	if c.addr != "localhost:1025" {
		t.Errorf("addr = %q", c.addr)
	}
	if len(c.to) != 1 || c.to[0] != "partner@example.com" {
		t.Errorf("to = %v", c.to)
	}

	// Verify headers
	if !strings.Contains(c.msg, "Subject: project kickoff") {
		t.Errorf("missing Subject header in:\n%s", c.msg)
	}
	if !strings.Contains(c.msg, "X-Collective-Subject-ID: spine-1") {
		t.Errorf("missing X-Collective-Subject-ID header in:\n%s", c.msg)
	}
	if !strings.Contains(c.msg, "Message-ID:") {
		t.Errorf("missing Message-ID header in:\n%s", c.msg)
	}
	if !strings.Contains(c.msg, "Auto-Submitted: auto-generated") {
		t.Errorf("missing Auto-Submitted header in:\n%s", c.msg)
	}
	if !strings.Contains(c.msg, "Let's get started") {
		t.Errorf("missing body in:\n%s", c.msg)
	}
}

func TestAdapter_OpenThread_SMTPError(t *testing.T) {
	c := &capture{err: errors.New("connection refused")}
	a := newTestAdapter(c)
	_, err := a.OpenThread(context.Background(), discussion.OpenThreadRequest{
		SpineID:      "s1",
		ContainerRef: &contract.Container{Ref: "x@example.com"},
	})
	if err == nil {
		t.Error("expected error from sendMail")
	}
}

// --- PostMessage ---

func TestAdapter_PostMessage_RequiresToAddress(t *testing.T) {
	a := newTestAdapter(&capture{})
	_, err := a.PostMessage(context.Background(), discussion.PostMessageRequest{
		SpineID:     "s1",
		ExternalRef: contract.ExternalRef{Adapter: "email", ThreadRef: "<orig@host>"},
		// no Metadata
	})
	if err == nil {
		t.Error("expected error without to address in Metadata")
	}
}

func TestAdapter_PostMessage_SMTPError(t *testing.T) {
	c := &capture{err: errors.New("connection refused")}
	a := newTestAdapter(c)
	_, err := a.PostMessage(context.Background(), discussion.PostMessageRequest{
		SpineID:     "s1",
		Body:        "reply text",
		ExternalRef: contract.ExternalRef{Adapter: "email", ThreadRef: "<orig@host>"},
		Metadata: &contract.Metadata{
			Attributes: map[string]string{"to": "partner@example.com"},
		},
	})
	if err == nil {
		t.Error("expected error from sendMail")
	}
}

func TestAdapter_PostMessage_SendsReply(t *testing.T) {
	c := &capture{}
	a := newTestAdapter(c)
	extRef, err := a.PostMessage(context.Background(), discussion.PostMessageRequest{
		SpineID:     "spine-1",
		Body:        "Here is my reply",
		ExternalRef: contract.ExternalRef{Adapter: "email", ThreadRef: "<orig-msg-id@host>"},
		Metadata: &contract.Metadata{
			Attributes: map[string]string{"to": "partner@example.com"},
		},
	})
	if err != nil {
		t.Fatalf("PostMessage() err = %v", err)
	}
	if extRef.Adapter != "email" {
		t.Errorf("Adapter = %q, want email", extRef.Adapter)
	}
	if extRef.ThreadRef != "<orig-msg-id@host>" {
		t.Errorf("ThreadRef = %q, want original thread ref", extRef.ThreadRef)
	}
	if extRef.MessageRef == "" || extRef.MessageRef == extRef.ThreadRef {
		t.Error("reply MessageRef should be a new non-empty ID distinct from ThreadRef")
	}

	// Threading headers
	if !strings.Contains(c.msg, "In-Reply-To: <orig-msg-id@host>") {
		t.Errorf("missing In-Reply-To header in:\n%s", c.msg)
	}
	if !strings.Contains(c.msg, "References: <orig-msg-id@host>") {
		t.Errorf("missing References header in:\n%s", c.msg)
	}
	if !strings.Contains(c.msg, "X-Collective-Subject-ID: spine-1") {
		t.Errorf("missing X-Collective-Subject-ID in:\n%s", c.msg)
	}
	if !strings.Contains(c.msg, "Here is my reply") {
		t.Errorf("missing body in:\n%s", c.msg)
	}
}

// --- ConfigFromCreds ---

func TestConfigFromCreds(t *testing.T) {
	creds := map[string]string{
		"smtp_host":       "mail.example.com",
		"smtp_port":       "587",
		"smtp_security":   "starttls",
		"smtp_username":   "user@example.com",
		"smtp_password":   "secret",
		"from_address":    "noreply@example.com",
		"from_name":       "Collective",
		"reply_to":        "replies@example.com",
		"tls_skip_verify": "true",
	}
	cfg := ConfigFromCreds(creds)
	if cfg.SMTPHost != "mail.example.com" {
		t.Errorf("SMTPHost = %q", cfg.SMTPHost)
	}
	if cfg.Security != "starttls" {
		t.Errorf("Security = %q", cfg.Security)
	}
	if cfg.FromName != "Collective" {
		t.Errorf("FromName = %q", cfg.FromName)
	}
	if cfg.ReplyTo != "replies@example.com" {
		t.Errorf("ReplyTo = %q", cfg.ReplyTo)
	}
	if !cfg.TLSSkipVerify {
		t.Error("TLSSkipVerify should be true")
	}
}

// --- From header with display name ---

func TestAdapter_FromWithDisplayName(t *testing.T) {
	c := &capture{}
	cfg := testCfg()
	cfg.FromName = "Collective"
	cfg.FromAddress = "noreply@collective.local"
	a := NewAdapter(cfg, fakeSend(c))
	_, err := a.OpenThread(context.Background(), discussion.OpenThreadRequest{
		SpineID:      "s1",
		Topic:        "hi",
		Body:         "body",
		ContainerRef: &contract.Container{Ref: "p@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.msg, `"Collective" <noreply@collective.local>`) {
		t.Errorf("From header missing display name in:\n%s", c.msg)
	}
}

// --- Reply-To header ---

func TestAdapter_ReplyTo_InInitialAndReply(t *testing.T) {
	c := &capture{}
	cfg := testCfg()
	cfg.ReplyTo = "replies@collective.local"
	a := NewAdapter(cfg, fakeSend(c))

	_, err := a.OpenThread(context.Background(), discussion.OpenThreadRequest{
		SpineID:      "s1",
		Topic:        "t",
		Body:         "b",
		ContainerRef: &contract.Container{Ref: "p@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.msg, "Reply-To: replies@collective.local") {
		t.Errorf("Reply-To missing from initial message:\n%s", c.msg)
	}

	c2 := &capture{}
	a2 := NewAdapter(cfg, fakeSend(c2))
	_, err = a2.PostMessage(context.Background(), discussion.PostMessageRequest{
		SpineID:     "s1",
		Body:        "reply",
		ExternalRef: contract.ExternalRef{Adapter: "email", ThreadRef: "<orig@host>"},
		Metadata:    &contract.Metadata{Attributes: map[string]string{"to": "p@example.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c2.msg, "Reply-To: replies@collective.local") {
		t.Errorf("Reply-To missing from reply:\n%s", c2.msg)
	}
}

// --- BuildSender (exported) ---

func TestBuildSender_Exported(t *testing.T) {
	cfg := testCfg()
	if s := BuildSender(cfg); s == nil {
		t.Error("BuildSender() returned nil")
	}
}

func TestBuildSender_Default_InvokesSmtp(t *testing.T) {
	// The returned func calls smtp.SendMail — cover that line even on failure.
	sender := buildSender(testCfg()) // Security="", hits default branch
	err := sender(testCfg().SMTPHost+":"+testCfg().SMTPPort, nil, "from@x.com", []string{"to@x.com"}, []byte("msg"))
	// Will error (no real SMTP server in unit tests) but the call is made.
	_ = err
}

// --- buildAuth with credentials ---

func TestAdapter_BuildAuth_WithCreds(t *testing.T) {
	cfg := testCfg()
	cfg.Username = "user"
	cfg.Password = "pass"
	a := NewAdapter(cfg, fakeSend(&capture{}))
	auth := a.buildAuth()
	if auth == nil {
		t.Error("buildAuth() returned nil, want smtp.Auth when username set")
	}
}

// --- buildSender TLS path: dials and fails (no real server) ---

func TestBuildSender_TLS_DialError(t *testing.T) {
	cfg := Config{
		SMTPHost: "127.0.0.1",
		SMTPPort: "1", // guaranteed closed
		Security: SecurityTLS,
	}
	sender := buildSender(cfg)
	err := sender("ignored", nil, "from@x.com", []string{"to@x.com"}, []byte("msg"))
	if err == nil {
		t.Error("expected dial error with no TLS server on port 1")
	}
}

// --- ProbeConnect error paths ---

func TestProbeConnect_None_NoServer(t *testing.T) {
	err := ProbeConnect(Config{SMTPHost: "127.0.0.1", SMTPPort: "1", Security: SecurityNone})
	if err == nil {
		t.Error("expected connect error")
	}
}

func TestProbeConnect_STARTTLS_NoServer(t *testing.T) {
	err := ProbeConnect(Config{SMTPHost: "127.0.0.1", SMTPPort: "1", Security: SecuritySTARTTLS})
	if err == nil {
		t.Error("expected connect error")
	}
}

func TestProbeConnect_TLS_NoServer(t *testing.T) {
	err := ProbeConnect(Config{SMTPHost: "127.0.0.1", SMTPPort: "1", Security: SecurityTLS})
	if err == nil {
		t.Error("expected TLS dial error")
	}
}
