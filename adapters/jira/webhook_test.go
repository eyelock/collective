package jira

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
)

// fakeTaskSpineWriter captures dispatched events.
type fakeTaskSpineWriter struct {
	appended []task.TaskStub
	amended  []contract.ExternalRef
	closed   []contract.ExternalRef
}

func (f *fakeTaskSpineWriter) AppendTaskStub(_ context.Context, s task.TaskStub) error {
	f.appended = append(f.appended, s)
	return nil
}
func (f *fakeTaskSpineWriter) AmendTaskStub(_ context.Context, ref contract.ExternalRef, _ task.UpdateTaskRequest) error {
	f.amended = append(f.amended, ref)
	return nil
}
func (f *fakeTaskSpineWriter) CloseTaskStub(_ context.Context, ref contract.ExternalRef, _ contract.PartnerRef) error {
	f.closed = append(f.closed, ref)
	return nil
}

const jiraTestSecret = "jira-webhook-secret"

func jiraSignedRequest(t *testing.T, payload any) *http.Request {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	mac := hmac.New(sha256.New, []byte(jiraTestSecret))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/jira/events", bytes.NewReader(body))
	r.Header.Set("X-Hub-Signature", sig)
	r.Header.Set("Content-Type", "application/json")
	return r
}

// --- Signature verification --------------------------------------------------

func TestJIRAWebhook_RejectsInvalidSignature(t *testing.T) {
	wh := NewWebhook(jiraTestSecret, &fakeTaskSpineWriter{})
	body := []byte(`{"webhookEvent":"jira:issue_created"}`)
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	r.Header.Set("X-Hub-Signature", "sha256=bad")
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

// --- Issue events ------------------------------------------------------------

func TestJIRAWebhook_IssueCreated_AppendsStub(t *testing.T) {
	sw := &fakeTaskSpineWriter{}
	wh := NewWebhook(jiraTestSecret, sw)

	payload := map[string]any{
		"webhookEvent": "jira:issue_created",
		"issue": map[string]any{
			"key": "PROJ-1",
			"fields": map[string]any{
				"summary":     "Test issue",
				"description": "Some body",
				"status":      map[string]any{"name": "To Do"},
			},
		},
		"user": map[string]any{"displayName": "Alice", "accountId": "abc"},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, jiraSignedRequest(t, payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.appended) != 1 {
		t.Fatalf("appended %d, want 1", len(sw.appended))
	}
	stub := sw.appended[0]
	if stub.ExternalRef.Adapter != "jira" {
		t.Errorf("adapter = %q, want jira", stub.ExternalRef.Adapter)
	}
	if stub.ExternalRef.ThreadRef != "PROJ-1" {
		t.Errorf("thread_ref = %q, want PROJ-1", stub.ExternalRef.ThreadRef)
	}
	if stub.Title != "Test issue" {
		t.Errorf("title = %q, want 'Test issue'", stub.Title)
	}
}

func TestJIRAWebhook_IssueUpdated_AmendsStub(t *testing.T) {
	sw := &fakeTaskSpineWriter{}
	wh := NewWebhook(jiraTestSecret, sw)

	payload := map[string]any{
		"webhookEvent": "jira:issue_updated",
		"issue": map[string]any{
			"key":    "PROJ-2",
			"fields": map[string]any{"summary": "Updated", "status": map[string]any{"name": "In Progress"}},
		},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, jiraSignedRequest(t, payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.amended) != 1 {
		t.Fatalf("amended %d, want 1", len(sw.amended))
	}
}

func TestJIRAWebhook_IssueDeleted_ClosesStub(t *testing.T) {
	sw := &fakeTaskSpineWriter{}
	wh := NewWebhook(jiraTestSecret, sw)

	payload := map[string]any{
		"webhookEvent": "jira:issue_deleted",
		"issue":        map[string]any{"key": "PROJ-3", "fields": map[string]any{"status": map[string]any{"name": "Done"}}},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, jiraSignedRequest(t, payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.closed) != 1 {
		t.Fatalf("closed %d, want 1", len(sw.closed))
	}
}

// --- Comment events ----------------------------------------------------------

func TestJIRAWebhook_CommentCreated_AppendsStub(t *testing.T) {
	sw := &fakeTaskSpineWriter{}
	wh := NewWebhook(jiraTestSecret, sw)

	payload := map[string]any{
		"webhookEvent": "comment_created",
		"issue":        map[string]any{"key": "PROJ-4", "fields": map[string]any{"status": map[string]any{"name": "Open"}}},
		"comment":      map[string]any{"id": "10001", "body": "Nice work!"},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, jiraSignedRequest(t, payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.appended) != 1 {
		t.Fatalf("appended %d, want 1", len(sw.appended))
	}
	if sw.appended[0].ExternalRef.MessageRef != "10001" {
		t.Errorf("message_ref = %q, want 10001", sw.appended[0].ExternalRef.MessageRef)
	}
}

func TestJIRAWebhook_UnknownEvent_IsNoOp(t *testing.T) {
	sw := &fakeTaskSpineWriter{}
	wh := NewWebhook(jiraTestSecret, sw)

	payload := map[string]any{"webhookEvent": "jira:sprint_started"}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, jiraSignedRequest(t, payload))

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if len(sw.appended)+len(sw.amended)+len(sw.closed) != 0 {
		t.Error("expected no spine writes for unknown event")
	}
}

// The fixtures follow Atlassian's documented shape of a comment event: the
// name has no "jira:" prefix, the author is on the comment and there is no
// top-level user. They are not captures from a live site.
func TestJIRAWebhook_CommentEventsAsJiraSendsThem(t *testing.T) {
	sw := &fakeTaskSpineWriter{}
	wh := NewWebhook(jiraTestSecret, sw)

	for _, name := range []string{"comment_created", "comment_updated", "comment_deleted"} {
		raw, err := os.ReadFile("testdata/" + name + ".json")
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		rec := httptest.NewRecorder()
		wh.ServeHTTP(rec, jiraSignedRequest(t, json.RawMessage(raw)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", name, rec.Code)
		}
	}

	if len(sw.appended) != 1 || len(sw.amended) != 1 || len(sw.closed) != 1 {
		t.Fatalf("appended/amended/closed = %d/%d/%d, want 1/1/1",
			len(sw.appended), len(sw.amended), len(sw.closed))
	}
	got := sw.appended[0]
	if got.AuthorExternal != "acct-author" || got.Body != "Looks good to me." {
		t.Errorf("appended author/body = %q/%q", got.AuthorExternal, got.Body)
	}
	for _, ref := range []contract.ExternalRef{got.ExternalRef, sw.amended[0], sw.closed[0]} {
		if ref.ThreadRef != "PROJ-4" || ref.MessageRef != "10042" {
			t.Errorf("ref = %s/%s, want PROJ-4/10042", ref.ThreadRef, ref.MessageRef)
		}
	}
}

// --- mapJIRAStatus -----------------------------------------------------------

func TestMapJIRAStatus(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Done", "closed"},
		{"Closed", "closed"},
		{"Resolved", "closed"},
		{"In Progress", "in_progress"},
		{"To Do", "open"},
		{"Open", "open"},
	}
	for _, c := range cases {
		got := mapJIRAStatus(c.in)
		if got != c.want {
			t.Errorf("mapJIRAStatus(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestJIRAWebhook_SenderIsAccountIDNeverDisplayName(t *testing.T) {
	sw := &fakeTaskSpineWriter{}
	rec := httptest.NewRecorder()
	NewWebhook(jiraTestSecret, sw).ServeHTTP(rec, jiraSignedRequest(t, map[string]any{
		"webhookEvent": "comment_created",
		"issue":        map[string]any{"key": "PROJ-1"},
		"comment": map[string]any{"id": "10", "body": "hi",
			"author": map[string]any{"displayName": "Sam", "accountId": "acct-9"}},
	}))
	if len(sw.appended) != 1 || sw.appended[0].AuthorExternal != "acct-9" {
		t.Errorf("appended = %+v, want author acct-9", sw.appended)
	}
}

func TestJIRAWebhook_EmptySecretRefused(t *testing.T) {
	sw := &fakeTaskSpineWriter{}
	rec := httptest.NewRecorder()
	body := []byte(`{"webhookEvent":"jira:issue_deleted","issue":{"key":"PROJ-1"}}`)
	NewWebhook("", sw).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)))
	if rec.Code != http.StatusUnauthorized || len(sw.closed) != 0 {
		t.Errorf("status = %d, closed = %d; want 401 and none", rec.Code, len(sw.closed))
	}
}
