package githubissues

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
)

const testSecret = "wh-secret"

func signedGitHubRequest(t *testing.T, event string, body []byte) *http.Request {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	r := httptest.NewRequest(http.MethodPost, "/github/events", strings.NewReader(string(body)))
	r.Header.Set("X-Hub-Signature-256", sig)
	r.Header.Set("X-GitHub-Event", event)
	return r
}

type spySpineWriter struct {
	appended []task.TaskStub
	amended  []task.UpdateTaskRequest
	closed   []contract.ExternalRef
}

func (s *spySpineWriter) AppendTaskStub(_ context.Context, stub task.TaskStub) error {
	s.appended = append(s.appended, stub)
	return nil
}
func (s *spySpineWriter) AmendTaskStub(_ context.Context, _ contract.ExternalRef, req task.UpdateTaskRequest) error {
	s.amended = append(s.amended, req)
	return nil
}
func (s *spySpineWriter) CloseTaskStub(_ context.Context, ref contract.ExternalRef, _ contract.PartnerRef) error {
	s.closed = append(s.closed, ref)
	return nil
}

func issuePayload(action, state string, number int) []byte {
	p := EventPayload{
		Action: action,
		Issue: &WebhookIssue{
			Number:  number,
			Title:   "fix the thing",
			Body:    "details",
			State:   state,
			HTMLURL: fmt.Sprintf("https://github.com/acme/platform/issues/%d", number),
		},
	}
	p.Repository.FullName = "acme/platform"
	p.Sender.Login = "alice"
	b, _ := json.Marshal(p)
	return b
}

func commentPayload(action string, issueNumber, commentID int) []byte {
	p := EventPayload{
		Action: action,
		Issue:  &WebhookIssue{Number: issueNumber, State: "open"},
		Comment: &WebhookComment{
			ID:   commentID,
			Body: "a comment",
		},
	}
	p.Repository.FullName = "acme/platform"
	p.Sender.Login = "bob"
	b, _ := json.Marshal(p)
	return b
}

// --- Signature verification ---

func TestWebhook_BadSignature(t *testing.T) {
	spy := &spySpineWriter{}
	wh := NewWebhook(testSecret, spy)
	r := httptest.NewRequest(http.MethodPost, "/github/events", strings.NewReader(`{}`))
	r.Header.Set("X-Hub-Signature-256", "sha256=badhash")
	r.Header.Set("X-GitHub-Event", "issues")
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, r)
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rr.Code)
	}
}

func TestWebhook_MissingSignature(t *testing.T) {
	spy := &spySpineWriter{}
	wh := NewWebhook(testSecret, spy)
	r := httptest.NewRequest(http.MethodPost, "/github/events", strings.NewReader(`{}`))
	r.Header.Set("X-GitHub-Event", "issues")
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, r)
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rr.Code)
	}
}

// --- Issue events ---

func TestWebhook_IssueOpened(t *testing.T) {
	spy := &spySpineWriter{}
	wh := NewWebhook(testSecret, spy)
	body := issuePayload("opened", "open", 42)
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, signedGitHubRequest(t, "issues", body))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if len(spy.appended) != 1 {
		t.Fatalf("expected 1 AppendTaskStub, got %d", len(spy.appended))
	}
	stub := spy.appended[0]
	if stub.ExternalRef.ThreadRef != "acme/platform/42" {
		t.Errorf("ThreadRef = %q", stub.ExternalRef.ThreadRef)
	}
	if stub.AuthorExternal != "alice" {
		t.Errorf("AuthorExternal = %q", stub.AuthorExternal)
	}
	if stub.Status != "open" {
		t.Errorf("Status = %q", stub.Status)
	}
}

func TestWebhook_IssueClosed(t *testing.T) {
	spy := &spySpineWriter{}
	wh := NewWebhook(testSecret, spy)
	body := issuePayload("closed", "closed", 42)
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, signedGitHubRequest(t, "issues", body))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if len(spy.amended) != 1 {
		t.Fatalf("expected 1 AmendTaskStub, got %d", len(spy.amended))
	}
	if spy.amended[0].Status == nil || *spy.amended[0].Status != "closed" {
		t.Errorf("Status = %v", spy.amended[0].Status)
	}
}

func TestWebhook_IssueReopened(t *testing.T) {
	spy := &spySpineWriter{}
	wh := NewWebhook(testSecret, spy)
	body := issuePayload("reopened", "open", 42)
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, signedGitHubRequest(t, "issues", body))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if len(spy.amended) != 1 || *spy.amended[0].Status != "open" {
		t.Errorf("amended = %+v", spy.amended)
	}
}

// --- Comment events ---

func TestWebhook_CommentCreated(t *testing.T) {
	spy := &spySpineWriter{}
	wh := NewWebhook(testSecret, spy)
	body := commentPayload("created", 42, 99)
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, signedGitHubRequest(t, "issue_comment", body))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if len(spy.appended) != 1 {
		t.Fatalf("expected 1 AppendTaskStub, got %d", len(spy.appended))
	}
	if spy.appended[0].ExternalRef.MessageRef != "comment:99" {
		t.Errorf("MessageRef = %q", spy.appended[0].ExternalRef.MessageRef)
	}
}

func TestWebhook_CommentDeleted(t *testing.T) {
	spy := &spySpineWriter{}
	wh := NewWebhook(testSecret, spy)
	body := commentPayload("deleted", 42, 99)
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, signedGitHubRequest(t, "issue_comment", body))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if len(spy.closed) != 1 || spy.closed[0].MessageRef != "comment:99" {
		t.Errorf("closed = %+v", spy.closed)
	}
}

// --- Unknown event (no-op) ---

func TestWebhook_UnknownEvent_Noop(t *testing.T) {
	spy := &spySpineWriter{}
	wh := NewWebhook(testSecret, spy)
	body := []byte(`{"action":"push"}`)
	rr := httptest.NewRecorder()
	wh.ServeHTTP(rr, signedGitHubRequest(t, "push", body))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if len(spy.appended)+len(spy.amended)+len(spy.closed) != 0 {
		t.Error("unknown event should be a no-op")
	}
}
