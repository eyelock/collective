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
	bodies   []string // amended bodies
	closed   []contract.ExternalRef
}

func (f *fakeTaskSpineWriter) AppendTaskStub(_ context.Context, s task.TaskStub) error {
	f.appended = append(f.appended, s)
	return nil
}
func (f *fakeTaskSpineWriter) AmendTaskStub(_ context.Context, ref contract.ExternalRef, req task.UpdateTaskRequest) error {
	f.amended = append(f.amended, ref)
	if req.Body != nil {
		f.bodies = append(f.bodies, *req.Body)
	}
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

// The fixtures are published Jira Cloud deliveries (testdata/README.md): the
// name has no "jira:" prefix, the author is on the comment and there is no
// top-level user. The deleted one is a different comment from the others.
func TestJIRAWebhook_CapturedCommentEvents(t *testing.T) {
	sw := &fakeTaskSpineWriter{}
	wh := NewWebhook(jiraTestSecret, sw)

	for _, name := range []string{
		"comment_created", "comment_updated",
		"comment_created_formatted", "comment_created_by_app",
		"comment_deleted",
	} {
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

	if len(sw.appended) != 3 || len(sw.amended) != 1 || len(sw.closed) != 1 {
		t.Fatalf("appended/amended/closed = %d/%d/%d, want 3/1/1",
			len(sw.appended), len(sw.amended), len(sw.closed))
	}
	for i, want := range []struct{ author, message, body string }{
		{"000000:account-1", "10206", "cmt"},
		{"000000:account-1", "10209", "bold\n\n- b1\n- b2\n\n`my code`  \n<https://example.atlassian.net/browse/KAN-10>"},
		{"000000:account-2", "10210", "reply from the bot"},
	} {
		got := sw.appended[i]
		if got.AuthorExternal != want.author || got.Body != want.body {
			t.Errorf("appended[%d] author/body = %q/%q, want %q/%q", i, got.AuthorExternal, got.Body, want.author, want.body)
		}
		if got.ExternalRef.ThreadRef != "KAN-10" || got.ExternalRef.MessageRef != want.message {
			t.Errorf("appended[%d] ref = %+v, want KAN-10/%s", i, got.ExternalRef, want.message)
		}
	}
	if got := sw.amended[0]; got.ThreadRef != "KAN-10" || got.MessageRef != "10206" {
		t.Errorf("amended ref = %+v, want KAN-10/10206", got)
	}
	// The delivery does not name the mentioned account.
	if want := "cmt @unknown Jira user"; len(sw.bodies) != 1 || sw.bodies[0] != want {
		t.Errorf("amended bodies = %q, want %q", sw.bodies, want)
	}
	if got := sw.closed[0]; got.ThreadRef != "EX-7" || got.MessageRef != "10757" {
		t.Errorf("closed ref = %+v, want EX-7/10757", got)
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

func TestJIRAWebhook_MentionShowsNameTheDeliveryCarries(t *testing.T) {
	raw, err := os.ReadFile("testdata/comment_updated.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	// The captured edit, changed to mention its own author, whom it names.
	raw = bytes.Replace(raw, []byte("[~accountid:000000:account-2]"), []byte("[~accountid:000000:account-1]"), 1)
	sw := &fakeTaskSpineWriter{}
	rec := httptest.NewRecorder()
	NewWebhook(jiraTestSecret, sw).ServeHTTP(rec, jiraSignedRequest(t, json.RawMessage(raw)))
	if rec.Code != http.StatusOK || len(sw.bodies) != 1 || sw.bodies[0] != "cmt @User 1" {
		t.Errorf("status = %d, bodies = %q, want cmt @User 1", rec.Code, sw.bodies)
	}
}
