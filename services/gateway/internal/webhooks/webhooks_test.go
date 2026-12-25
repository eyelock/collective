package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyelock/collective/services/gateway/internal/inbound"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeCollectives implements collective.Resolver for webhook tests.
type fakeCollectives struct {
	id  string
	err error
}

func (f fakeCollectives) Resolve(_ context.Context, _ string) (string, error) {
	return f.id, f.err
}

// fakeCredsLister implements IntegrationCredsLister.
type fakeCredsLister struct {
	creds []InstanceCreds
	err   error
}

func (f fakeCredsLister) ListCredentialsForKindSpine(_ context.Context, _, _, _ string) ([]InstanceCreds, error) {
	return f.creds, f.err
}

func adapterCreds(creds map[string]string) []InstanceCreds {
	return []InstanceCreds{{Creds: creds}}
}

// fakeEventLog implements InboundEventLogger.
type fakeEventLog struct {
	recorded []struct{ collectiveID, adapterType, deliveryID, payload string }
}

func (f *fakeEventLog) LogInboundEvent(_ context.Context, collectiveID, adapterType, deliveryID string, payload []byte) {
	f.recorded = append(f.recorded, struct{ collectiveID, adapterType, deliveryID, payload string }{
		collectiveID, adapterType, deliveryID, string(payload),
	})
}

// noopEventLog discards — used by tests that don't assert on the archive.
type noopEventLog struct{}

func (noopEventLog) LogInboundEvent(context.Context, string, string, string, []byte) {}

// fakeDiscussionWriter implements disc.SpineWriter.
type fakeDiscussionWriter struct {
	appended []disc.SpineStub
	err      error
}

func (f *fakeDiscussionWriter) AppendStub(_ context.Context, stub disc.SpineStub) error {
	if f.err != nil {
		return f.err
	}
	f.appended = append(f.appended, stub)
	return nil
}
func (f *fakeDiscussionWriter) AmendStub(context.Context, contract.ExternalRef, string, time.Time, *contract.Metadata) error {
	return nil
}
func (f *fakeDiscussionWriter) MarkStubDeleted(context.Context, contract.ExternalRef, time.Time, contract.PartnerRef) error {
	return nil
}
func (f *fakeDiscussionWriter) ArchiveSpineThread(context.Context, string, time.Time, contract.PartnerRef) error {
	return nil
}

// fakeTaskWriter implements task.SpineWriter (unused by these tests beyond
// satisfying the factory signature — dispatch tests assert on HTTP status,
// not on writer calls, since AppendTaskStub etc. belong to spine_writers).
type fakeTaskWriter struct{}

func (fakeTaskWriter) AppendTaskStub(context.Context, task.TaskStub) error { return nil }
func (fakeTaskWriter) AmendTaskStub(context.Context, contract.ExternalRef, task.UpdateTaskRequest) error {
	return nil
}
func (fakeTaskWriter) CloseTaskStub(context.Context, contract.ExternalRef, contract.PartnerRef) error {
	return nil
}

func testDeps(creds fakeCredsLister, coll fakeCollectives) *Deps {
	return &Deps{
		Logger:           discardLogger(),
		Collectives:      coll,
		IntegrationCreds: creds,
		EventLog:         noopEventLog{},
		NewDiscussionWriter: func(string, string, inbound.Via) disc.SpineWriter {
			return &fakeDiscussionWriter{}
		},
		NewTaskWriter: func(string, string, inbound.Via) task.SpineWriter {
			return fakeTaskWriter{}
		},
	}
}

func TestHandleInboundWebhook_MissingCollectiveID(t *testing.T) {
	d := testDeps(fakeCredsLister{}, fakeCollectives{id: "c-uuid"})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/slack/events", strings.NewReader(`{}`))
	r.SetPathValue("adapter", "slack")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleInboundWebhook_UnknownCollective(t *testing.T) {
	d := testDeps(fakeCredsLister{}, fakeCollectives{err: errors.New("not found")})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/slack/events?collective_id=c0", strings.NewReader(`{}`))
	r.SetPathValue("adapter", "slack")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestHandleInboundWebhook_NoIntegration(t *testing.T) {
	// no collective instances registered → 404
	d := testDeps(fakeCredsLister{}, fakeCollectives{id: "c-uuid"})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/slack/events?collective_id=c0", strings.NewReader(`{}`))
	r.SetPathValue("adapter", "slack")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestHandleInboundWebhook_CredsLoadError(t *testing.T) {
	d := testDeps(fakeCredsLister{err: errors.New("db down")}, fakeCollectives{id: "c-uuid"})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/slack/events?collective_id=c0", strings.NewReader(`{}`))
	r.SetPathValue("adapter", "slack")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleInboundWebhook_UnsupportedAdapter(t *testing.T) {
	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"foo": "bar"})}, fakeCollectives{id: "c-uuid"})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/email/events?collective_id=c0", strings.NewReader(`{}`))
	r.SetPathValue("adapter", "email")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleInboundWebhook_Slack_ValidSignature(t *testing.T) {
	const secret = "test-signing-secret"
	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"signing_secret": secret})}, fakeCollectives{id: "c-uuid"})

	body := `{"type":"event_callback","event":{"type":"message","text":"hi"}}`
	ts := "1700000000"
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + ts + ":" + body))
	sig := "v0=" + hex.EncodeToString(mac.Sum(nil))

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/slack/events?collective_id=c0", strings.NewReader(body))
	r.Header.Set("X-Slack-Request-Timestamp", ts)
	r.Header.Set("X-Slack-Signature", sig)
	r.SetPathValue("adapter", "slack")
	d.HandleInboundWebhook(rec, r)
	// Old timestamp → 401 from the signature verifier's replay check.
	// We've confirmed the request flowed through to Slack's webhook handler.
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 (replay)", rec.Code)
	}
}

// --- github-discussions webhook case ----------------------------------------

func TestHandleInboundWebhook_GitHubDiscussions_MissingSecret(t *testing.T) {
	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{})}, fakeCollectives{id: "c-uuid"}) // no webhook_secret
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/github-discussions/events?collective_id=c0", strings.NewReader(`{}`))
	r.SetPathValue("adapter", "github-discussions")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 (no instance verifies)", rec.Code)
	}
}

func TestHandleInboundWebhook_GitHubDiscussions_BadSignature(t *testing.T) {
	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"webhook_secret": "secret123"})}, fakeCollectives{id: "c-uuid"})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/github-discussions/events?collective_id=c0", strings.NewReader(`{}`))
	r.Header.Set("X-Hub-Signature-256", "sha256=bad")
	r.SetPathValue("adapter", "github-discussions")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

// --- jira webhook case -------------------------------------------------------

func TestHandleInboundWebhook_JIRA_BadSignatureRejected(t *testing.T) {
	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"webhook_secret": "real-secret"})}, fakeCollectives{id: "c-uuid"})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/jira/events?collective_id=c0", strings.NewReader(`{}`))
	r.Header.Set("X-Hub-Signature", "sha256=bad")
	r.SetPathValue("adapter", "jira")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

// --- inbound event archive ------------------------------------------------------

func TestHandleInboundWebhook_ArchivesVerifiedPayload(t *testing.T) {
	// Every VERIFIED inbound payload lands raw in the adapter-agnostic event
	// log — replay/backfill insurance. Unverified deliveries never do.
	const secret = "hook-secret"
	body := `{"action":"created","zen":"raw blob kept"}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	log := &fakeEventLog{}
	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"webhook_secret": secret})}, fakeCollectives{id: "c-uuid"})
	d.EventLog = log

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/github-discussions/events?collective_id=c0", strings.NewReader(body))
	r.Header.Set("X-Hub-Signature-256", sig)
	r.Header.Set("X-GitHub-Delivery", "guid-1")
	r.Header.Set("X-GitHub-Event", "ping")
	r.SetPathValue("adapter", "github-discussions")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(log.recorded) != 1 || log.recorded[0].payload != body || log.recorded[0].deliveryID != "guid-1" {
		t.Fatalf("archive = %+v, want the verified raw body under its delivery id", log.recorded)
	}

	// A delivery NO instance verifies must not be archived.
	rec2 := httptest.NewRecorder()
	r2 := httptest.NewRequest(http.MethodPost, "/v1/inbound/github-discussions/events?collective_id=c0", strings.NewReader(body))
	r2.Header.Set("X-Hub-Signature-256", "sha256=bad")
	r2.SetPathValue("adapter", "github-discussions")
	d.HandleInboundWebhook(rec2, r2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature status = %d, want 401", rec2.Code)
	}
	if len(log.recorded) != 1 {
		t.Fatal("unverified payloads must never be archived")
	}
}

func TestHandleInboundWebhook_Slack_VerifiedDispatch(t *testing.T) {
	// A signature that verifies within the 5-minute replay window reaches
	// the archive + slackDispatcher construction (unlike the other Slack
	// test, which deliberately uses a stale timestamp to prove the replay
	// check fires INSIDE the adapter).
	const secret = "test-signing-secret"
	log := &fakeEventLog{}
	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"signing_secret": secret})}, fakeCollectives{id: "c-uuid"})
	d.EventLog = log

	body := `{"type":"event_callback","event":{"type":"channel_left"}}`
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + ts + ":" + body))
	sig := "v0=" + hex.EncodeToString(mac.Sum(nil))

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/slack/events?collective_id=c0", strings.NewReader(body))
	r.Header.Set("X-Slack-Request-Timestamp", ts)
	r.Header.Set("X-Slack-Signature", sig)
	r.SetPathValue("adapter", "slack")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(log.recorded) != 1 || log.recorded[0].adapterType != "slack" {
		t.Errorf("archive = %+v, want one slack entry", log.recorded)
	}
}

// --- github-issues webhook case ---------------------------------------------

// fakeDedup implements Store (the dedup seam).
type fakeDedup struct {
	claimed bool
	err     error
}

func (f fakeDedup) ClaimDelivery(_ context.Context, _, _ string) (bool, error) {
	return f.claimed, f.err
}

func TestHandleInboundWebhook_GitHubIssues_VerifiedDispatch(t *testing.T) {
	const secret = "issues-secret"
	body := `{}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"webhook_secret": secret})}, fakeCollectives{id: "c-uuid"})
	d.Dedup = fakeDedup{claimed: true}

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/github-issues/events?collective_id=c0", strings.NewReader(body))
	r.Header.Set("X-Hub-Signature-256", sig)
	r.Header.Set("X-GitHub-Delivery", "guid-issues-1")
	r.SetPathValue("adapter", "github-issues")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleInboundWebhook_GitHubIssues_DedupClaimErrorFailsOpen(t *testing.T) {
	// A dedup store error must not block dispatch (fail-open) — it just logs
	// a warning and proceeds as if the delivery were fresh.
	const secret = "issues-secret"
	body := `{}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"webhook_secret": secret})}, fakeCollectives{id: "c-uuid"})
	d.Dedup = fakeDedup{err: errors.New("db unavailable")}

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/github-issues/events?collective_id=c0", strings.NewReader(body))
	r.Header.Set("X-Hub-Signature-256", sig)
	r.Header.Set("X-GitHub-Delivery", "guid-issues-2")
	r.SetPathValue("adapter", "github-issues")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (fail-open): %s", rec.Code, rec.Body.String())
	}
}

func TestHandleInboundWebhook_GitHubDiscussions_DedupClaimErrorFailsOpen(t *testing.T) {
	const secret = "discussions-secret"
	body := `{}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"webhook_secret": secret})}, fakeCollectives{id: "c-uuid"})
	d.Dedup = fakeDedup{err: errors.New("db unavailable")}

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/github-discussions/events?collective_id=c0", strings.NewReader(body))
	r.Header.Set("X-Hub-Signature-256", sig)
	r.Header.Set("X-GitHub-Delivery", "guid-disc-1")
	r.SetPathValue("adapter", "github-discussions")
	d.HandleInboundWebhook(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (fail-open): %s", rec.Code, rec.Body.String())
	}
}

// --- slackDispatcher: webhooks' own message-parsing/routing logic -----------

// fakeEchos implements echo.Store.
type fakeEchos struct {
	isEcho   bool
	recorded []string
}

func (f *fakeEchos) RecordOutbound(_ context.Context, _, _, externalRef, _ string) error {
	f.recorded = append(f.recorded, externalRef)
	return nil
}
func (f *fakeEchos) IsOutboundEcho(_ context.Context, _, _, _ string) (bool, error) {
	return f.isEcho, nil
}

func TestSlackDispatcher_HandleEvent_NonMessage_Noop(t *testing.T) {
	writer := &fakeDiscussionWriter{}
	d := &slackDispatcher{writer: writer, logger: discardLogger()}
	if err := d.HandleEvent(context.Background(), []byte(`{"event":{"type":"channel_left"}}`)); err != nil {
		t.Errorf("HandleEvent() = %v", err)
	}
	if len(writer.appended) != 0 {
		t.Errorf("appended = %d, want 0", len(writer.appended))
	}
}

func TestSlackDispatcher_HandleEvent_BotMessage_Ignored(t *testing.T) {
	writer := &fakeDiscussionWriter{}
	d := &slackDispatcher{writer: writer, logger: discardLogger()}
	body := `{"event":{"type":"message","bot_id":"B1","channel":"C1","ts":"1.2","text":"hi"}}`
	if err := d.HandleEvent(context.Background(), []byte(body)); err != nil {
		t.Errorf("HandleEvent() = %v", err)
	}
	if len(writer.appended) != 0 {
		t.Errorf("appended = %d, want 0", len(writer.appended))
	}
}

func TestSlackDispatcher_HandleEvent_MessageChanged_Ignored(t *testing.T) {
	writer := &fakeDiscussionWriter{}
	d := &slackDispatcher{writer: writer, logger: discardLogger()}
	body := `{"event":{"type":"message","subtype":"message_changed","channel":"C1","ts":"1.2"}}`
	if err := d.HandleEvent(context.Background(), []byte(body)); err != nil {
		t.Errorf("HandleEvent() = %v", err)
	}
	if len(writer.appended) != 0 {
		t.Errorf("appended = %d, want 0", len(writer.appended))
	}
}

func TestSlackDispatcher_HandleEvent_HumanMessage_AppendsStub(t *testing.T) {
	writer := &fakeDiscussionWriter{}
	d := &slackDispatcher{writer: writer, collectiveID: "c-uuid", logger: discardLogger()}
	body := `{"event":{"type":"message","channel":"C1","user":"U1","ts":"1700000000.000100","text":"hello"}}`
	if err := d.HandleEvent(context.Background(), []byte(body)); err != nil {
		t.Errorf("HandleEvent() = %v", err)
	}
	if len(writer.appended) != 1 {
		t.Fatalf("appended = %d, want 1", len(writer.appended))
	}
	if writer.appended[0].ExternalRef.ThreadRef != "C1:1700000000.000100" {
		t.Errorf("thread ref = %q, want C1:1700000000.000100", writer.appended[0].ExternalRef.ThreadRef)
	}
}

func TestSlackDispatcher_HandleEvent_ThreadReply_ResolvesByAnchor(t *testing.T) {
	// A threaded reply resolves by its thread_ts — the anchor the outbound
	// mirror materialised as channel:anchor_ts — never by its own ts (the
	// dogfood bug: replies verified, then dropped as 'no binding').
	writer := &fakeDiscussionWriter{}
	d := &slackDispatcher{writer: writer, collectiveID: "c-uuid", logger: discardLogger()}
	body := `{"event":{"type":"message","channel":"C1","user":"U1","ts":"1700000099.000500","thread_ts":"1700000000.000100","text":"a reply"}}`
	if err := d.HandleEvent(context.Background(), []byte(body)); err != nil {
		t.Errorf("HandleEvent() = %v", err)
	}
	if len(writer.appended) != 1 {
		t.Fatalf("appended = %d, want 1", len(writer.appended))
	}
	if writer.appended[0].ExternalRef.ThreadRef != "C1:1700000000.000100" {
		t.Errorf("thread ref = %q, want the ANCHOR ref C1:1700000000.000100", writer.appended[0].ExternalRef.ThreadRef)
	}
}

func TestSlackDispatcher_HandleEvent_MissingFields(t *testing.T) {
	writer := &fakeDiscussionWriter{}
	d := &slackDispatcher{writer: writer, logger: discardLogger()}
	// Missing user → no-op
	body := `{"event":{"type":"message","channel":"C1","ts":"1.2","text":"hi"}}`
	if err := d.HandleEvent(context.Background(), []byte(body)); err != nil {
		t.Errorf("HandleEvent() = %v", err)
	}
	if len(writer.appended) != 0 {
		t.Errorf("appended = %d, want 0", len(writer.appended))
	}
}

func TestSlackDispatcher_HandleEvent_EchoSuppressed(t *testing.T) {
	writer := &fakeDiscussionWriter{}
	echos := &fakeEchos{isEcho: true}
	d := &slackDispatcher{writer: writer, collectiveID: "c-uuid", echos: echos, logger: discardLogger()}
	body := `{"event":{"type":"message","channel":"C1","user":"U1","ts":"1700000000.000100","text":"our own mirror"}}`
	if err := d.HandleEvent(context.Background(), []byte(body)); err != nil {
		t.Errorf("HandleEvent() = %v", err)
	}
	if len(writer.appended) != 0 {
		t.Error("echoed inbound event must not append a stub")
	}
}

func TestSlackDispatcher_HandleEvent_AppendStubFails(t *testing.T) {
	// The writer's own error (e.g. a store failure) must propagate back to
	// the caller (and, in production, the 500 that tells Slack to retry) —
	// not be swallowed.
	writer := &fakeDiscussionWriter{err: errors.New("store unavailable")}
	d := &slackDispatcher{writer: writer, collectiveID: "c-uuid", logger: discardLogger()}
	body := `{"event":{"type":"message","channel":"C1","user":"U1","ts":"1700000000.000100","text":"hello"}}`
	if err := d.HandleEvent(context.Background(), []byte(body)); err == nil {
		t.Error("HandleEvent() = nil, want the writer's error propagated")
	}
}

func TestSlackDispatcher_HandleEvent_InvalidJSON(t *testing.T) {
	writer := &fakeDiscussionWriter{}
	d := &slackDispatcher{writer: writer, logger: discardLogger()}
	if err := d.HandleEvent(context.Background(), []byte(`not json`)); err == nil {
		t.Error("HandleEvent() = nil, want a JSON parse error")
	}
}

// --- jira verification -------------------------------------------------------

func jiraDelivery(d *Deps, body, secret string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/jira/events?collective_id=c0", strings.NewReader(body))
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		r.Header.Set("X-Hub-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	r.SetPathValue("adapter", "jira")
	rec := httptest.NewRecorder()
	d.HandleInboundWebhook(rec, r)
	return rec
}

func TestHandleInboundWebhook_JIRA_UnverifiedIsRefusedAndNotArchived(t *testing.T) {
	const body = `{"webhookEvent":"jira:issue_updated"}`
	cases := []struct {
		name         string
		stored, sent string
	}{
		{"unsigned, no secret set", "", ""},
		{"signed, no secret set", "", "anything"},
		{"unsigned, secret set", "real", ""},
		{"wrong signature", "real", "other"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log := &fakeEventLog{}
			d := testDeps(fakeCredsLister{creds: adapterCreds(map[string]string{"webhook_secret": tc.stored})}, fakeCollectives{id: "c-uuid"})
			d.EventLog = log
			if rec := jiraDelivery(d, body, tc.sent); rec.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401", rec.Code)
			}
			if len(log.recorded) != 0 {
				t.Errorf("archived %d payloads, want none", len(log.recorded))
			}
		})
	}
}

func TestHandleInboundWebhook_JIRA_SecondInstanceSecretVerifies(t *testing.T) {
	log := &fakeEventLog{}
	d := testDeps(fakeCredsLister{creds: []InstanceCreds{
		{Creds: map[string]string{"webhook_secret": "first"}},
		{Creds: map[string]string{"webhook_secret": "second"}},
	}}, fakeCollectives{id: "c-uuid"})
	d.EventLog = log
	if rec := jiraDelivery(d, `{"webhookEvent":"jira:issue_updated"}`, "second"); rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if len(log.recorded) != 1 {
		t.Errorf("archived %d payloads, want 1", len(log.recorded))
	}
}

// --- which integration a delivery arrived through ----------------------------

func TestHandleInboundWebhook_PassesVerifyingIntegrationToWriter(t *testing.T) {
	personal := InstanceCreds{
		Via:   inbound.Via{IntegrationID: "pi-personal", OwnerPartnerID: "p-sam"},
		Creds: map[string]string{"webhook_secret": "shared"},
	}
	coll := InstanceCreds{
		Via:   inbound.Via{IntegrationID: "pi-coll", CollectiveOwned: true},
		Creds: map[string]string{"webhook_secret": "shared"},
	}
	cases := []struct {
		name      string
		instances []InstanceCreds
		want      inbound.Via
	}{
		{"personal only", []InstanceCreds{personal}, personal.Via},
		{"both verify: the collective-owned one is used", []InstanceCreds{personal, coll}, coll.Via},
	}
	for _, adapter := range []string{"jira", "github-issues"} {
		for _, tc := range cases {
			t.Run(adapter+" "+tc.name, func(t *testing.T) {
				var got inbound.Via
				d := testDeps(fakeCredsLister{creds: tc.instances}, fakeCollectives{id: "c-uuid"})
				d.NewTaskWriter = func(_, _ string, via inbound.Via) task.SpineWriter {
					got = via
					return fakeTaskWriter{}
				}
				body := `{}`
				mac := hmac.New(sha256.New, []byte("shared"))
				mac.Write([]byte(body))
				sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
				r := httptest.NewRequest(http.MethodPost, "/v1/inbound/"+adapter+"/events?collective_id=c0", strings.NewReader(body))
				r.Header.Set("X-Hub-Signature", sig)
				r.Header.Set("X-Hub-Signature-256", sig)
				r.SetPathValue("adapter", adapter)
				d.HandleInboundWebhook(httptest.NewRecorder(), r)
				if got != tc.want {
					t.Errorf("via = %+v, want %+v", got, tc.want)
				}
			})
		}
	}
}

// --- one delivery, several personal connections ---------------------------------

// viaDiscussionWriter hands each append to onAppend.
type viaDiscussionWriter struct {
	fakeDiscussionWriter
	onAppend func() error
}

func (w *viaDiscussionWriter) AppendStub(context.Context, disc.SpineStub) error { return w.onAppend() }

func deliverDiscussionComment(t *testing.T, instances []InstanceCreds, fail string) (int, []string) {
	t.Helper()
	body := `{"action":"created","discussion":{"number":1},"comment":{"node_id":"C1","body":"hi"},"repository":{"full_name":"o/r"}}`
	mac := hmac.New(sha256.New, []byte("shared"))
	mac.Write([]byte(body))
	var reached []string
	d := testDeps(fakeCredsLister{creds: instances}, fakeCollectives{id: "c-uuid"})
	d.NewDiscussionWriter = func(_, _ string, via inbound.Via) disc.SpineWriter {
		return &viaDiscussionWriter{onAppend: func() error {
			reached = append(reached, via.IntegrationID)
			if via.IntegrationID == fail {
				return errors.New("write failed")
			}
			return nil
		}}
	}
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/github-discussions/events?collective_id=c0", strings.NewReader(body))
	r.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	r.Header.Set("X-GitHub-Event", "discussion_comment")
	r.SetPathValue("adapter", "github-discussions")
	d.HandleInboundWebhook(rec, r)
	return rec.Code, reached
}

func sharedSecretInstance(id string, collectiveOwned bool) InstanceCreds {
	return InstanceCreds{
		Via:   inbound.Via{IntegrationID: id, CollectiveOwned: collectiveOwned},
		Creds: map[string]string{"webhook_secret": "shared"},
	}
}

func TestHandleInboundWebhook_EveryVerifyingPersonalConnectionReceives(t *testing.T) {
	other := InstanceCreds{Via: inbound.Via{IntegrationID: "other"}, Creds: map[string]string{"webhook_secret": "different"}}
	code, reached := deliverDiscussionComment(t, []InstanceCreds{sharedSecretInstance("a", false), other, sharedSecretInstance("b", false)}, "")
	if code != http.StatusOK || strings.Join(reached, ",") != "a,b" {
		t.Errorf("status = %d, reached = %v; want 200 and a,b", code, reached)
	}
}

func TestHandleInboundWebhook_OneConnectionFailingDoesNotStopTheNext(t *testing.T) {
	code, reached := deliverDiscussionComment(t, []InstanceCreds{sharedSecretInstance("a", false), sharedSecretInstance("b", false)}, "a")
	if code != http.StatusInternalServerError || strings.Join(reached, ",") != "a,b" {
		t.Errorf("status = %d, reached = %v; want 500 and a,b", code, reached)
	}
}

func TestHandleInboundWebhook_CollectiveConnectionStillWinsAlone(t *testing.T) {
	code, reached := deliverDiscussionComment(t, []InstanceCreds{sharedSecretInstance("a", false), sharedSecretInstance("c", true), sharedSecretInstance("b", false)}, "")
	if code != http.StatusOK || strings.Join(reached, ",") != "c" {
		t.Errorf("status = %d, reached = %v; want 200 and c", code, reached)
	}
}

func TestServeEach_ReplyIsNeverRenderable(t *testing.T) {
	for name, tc := range map[string]struct{ set, want string }{
		"json":    {"application/json", "application/json"},
		"html":    {"text/html; charset=utf-8", "text/plain; charset=utf-8"},
		"untyped": {"", "text/plain; charset=utf-8"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			serveEach(rec, r, nil, []verified{{}}, func(verified) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if tc.set != "" {
						w.Header().Set("Content-Type", tc.set)
					}
					_, _ = io.WriteString(w, "<script>alert(1)</script>")
				})
			})
			if got := rec.Header().Get("Content-Type"); got != tc.want {
				t.Errorf("Content-Type = %q, want %q", got, tc.want)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
		})
	}
}
