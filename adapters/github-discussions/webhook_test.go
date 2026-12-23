package githubdiscussions

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
)

// fakeSpineWriter captures what the webhook dispatches.
type fakeSpineWriter struct {
	appended []disc.SpineStub
	amended  []contract.ExternalRef
	deleted  []contract.ExternalRef
	archived []string
}

func (f *fakeSpineWriter) AppendStub(_ context.Context, stub disc.SpineStub) error {
	f.appended = append(f.appended, stub)
	return nil
}
func (f *fakeSpineWriter) AmendStub(_ context.Context, ref contract.ExternalRef, _ string, _ time.Time, _ *contract.Metadata) error {
	f.amended = append(f.amended, ref)
	return nil
}
func (f *fakeSpineWriter) MarkStubDeleted(_ context.Context, ref contract.ExternalRef, _ time.Time, _ contract.PartnerRef) error {
	f.deleted = append(f.deleted, ref)
	return nil
}
func (f *fakeSpineWriter) ArchiveSpineThread(_ context.Context, id string, _ time.Time, _ contract.PartnerRef) error {
	f.archived = append(f.archived, id)
	return nil
}

const testSecret = "test-webhook-secret"

func signedRequest(t *testing.T, event string, payload any) *http.Request {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/github-discussions/events", bytes.NewReader(body))
	r.Header.Set("X-GitHub-Event", event)
	r.Header.Set("X-Hub-Signature-256", sig)
	r.Header.Set("Content-Type", "application/json")
	return r
}

// --- Signature verification --------------------------------------------------

func TestWebhook_RejectsInvalidSignature(t *testing.T) {
	sw := &fakeSpineWriter{}
	wh := NewWebhook(testSecret, sw)
	body := []byte(`{"action":"created"}`)
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	r.Header.Set("X-Hub-Signature-256", "sha256=bad")
	r.Header.Set("X-GitHub-Event", "discussion")
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestWebhook_RejectsMissingSignature(t *testing.T) {
	wh := NewWebhook(testSecret, &fakeSpineWriter{})
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{}`)))
	r.Header.Set("X-GitHub-Event", "discussion")
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

// --- Discussion events -------------------------------------------------------

func TestWebhook_DiscussionCreated_AppendsStub(t *testing.T) {
	sw := &fakeSpineWriter{}
	wh := NewWebhook(testSecret, sw)

	payload := map[string]any{
		"action": "created",
		"discussion": map[string]any{
			"node_id":  "D_kwABC",
			"number":   5,
			"title":    "Hello",
			"body":     "World",
			"state":    "open",
			"category": map[string]any{"node_id": "DIC_kwDOABC"},
		},
		"sender":     map[string]any{"login": "alice"},
		"repository": map[string]any{"full_name": "acme/platform"},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, signedRequest(t, "discussion", payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.appended) != 1 {
		t.Fatalf("appended %d stubs, want 1", len(sw.appended))
	}
	stub := sw.appended[0]
	if stub.ExternalRef.Adapter != "github-discussions" {
		t.Errorf("adapter = %q, want github-discussions", stub.ExternalRef.Adapter)
	}
	if stub.ExternalRef.ThreadRef != "acme/platform/5" {
		t.Errorf("thread_ref = %q, want acme/platform/5", stub.ExternalRef.ThreadRef)
	}
	if stub.ExternalRef.MessageRef != "discussion:D_kwABC" {
		t.Errorf("message_ref = %q, want discussion:D_kwABC", stub.ExternalRef.MessageRef)
	}
	if stub.AuthorExternal != "alice" {
		t.Errorf("author = %q, want alice", stub.AuthorExternal)
	}
	// The channel-ingest auto-open path (#488) keys its forum-binding lookup
	// on the category ref, which neither ThreadRef nor MessageRef carries —
	// it must ride in via Metadata.
	if stub.Metadata == nil || stub.Metadata.Attributes["category_ref"] != "acme/platform#DIC_kwDOABC" {
		t.Errorf("metadata category_ref = %+v, want acme/platform#DIC_kwDOABC", stub.Metadata)
	}
}

func TestWebhook_DiscussionCreated_NoCategoryOmitsMetadata(t *testing.T) {
	// Belt-and-braces: if GitHub ever omits the category (shouldn't happen for
	// a real `discussion created` event), the stub must not carry a bogus
	// half-built ref — Metadata stays nil so the writer's shape check drops
	// cleanly instead of matching an empty category.
	sw := &fakeSpineWriter{}
	wh := NewWebhook(testSecret, sw)

	payload := map[string]any{
		"action": "created",
		"discussion": map[string]any{
			"node_id": "D_kwXYZ",
			"number":  6,
			"body":    "World",
		},
		"sender":     map[string]any{"login": "alice"},
		"repository": map[string]any{"full_name": "acme/platform"},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, signedRequest(t, "discussion", payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.appended) != 1 {
		t.Fatalf("appended %d stubs, want 1", len(sw.appended))
	}
	if sw.appended[0].Metadata != nil {
		t.Errorf("metadata = %+v, want nil when no category in the payload", sw.appended[0].Metadata)
	}
}

func TestWebhook_DiscussionEdited_AmendsStub(t *testing.T) {
	sw := &fakeSpineWriter{}
	wh := NewWebhook(testSecret, sw)

	payload := map[string]any{
		"action":     "edited",
		"discussion": map[string]any{"node_id": "D_kwABC", "number": 5, "body": "Updated", "state": "open"},
		"sender":     map[string]any{"login": "alice"},
		"repository": map[string]any{"full_name": "acme/platform"},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, signedRequest(t, "discussion", payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.amended) != 1 {
		t.Fatalf("amended %d refs, want 1", len(sw.amended))
	}
}

func TestWebhook_DiscussionClosed_ArchivesThread(t *testing.T) {
	sw := &fakeSpineWriter{}
	wh := NewWebhook(testSecret, sw)

	payload := map[string]any{
		"action":     "closed",
		"discussion": map[string]any{"node_id": "D_kwABC", "number": 5, "state": "closed"},
		"sender":     map[string]any{"login": "alice"},
		"repository": map[string]any{"full_name": "acme/platform"},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, signedRequest(t, "discussion", payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.archived) != 1 {
		t.Fatalf("archived %d, want 1", len(sw.archived))
	}
}

// --- Comment events ----------------------------------------------------------

func TestWebhook_CommentCreated_AppendsStub(t *testing.T) {
	sw := &fakeSpineWriter{}
	wh := NewWebhook(testSecret, sw)

	payload := map[string]any{
		"action":     "created",
		"discussion": map[string]any{"node_id": "D_kwABC", "number": 5},
		"comment":    map[string]any{"node_id": "DC_kwXYZ", "body": "Nice!"},
		"sender":     map[string]any{"login": "bob"},
		"repository": map[string]any{"full_name": "acme/platform"},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, signedRequest(t, "discussion_comment", payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.appended) != 1 {
		t.Fatalf("appended %d stubs, want 1", len(sw.appended))
	}
	stub := sw.appended[0]
	if stub.ExternalRef.MessageRef != "comment:DC_kwXYZ" {
		t.Errorf("message_ref = %q, want comment:DC_kwXYZ", stub.ExternalRef.MessageRef)
	}
}

func TestWebhook_CommentDeleted_MarksDeleted(t *testing.T) {
	sw := &fakeSpineWriter{}
	wh := NewWebhook(testSecret, sw)

	payload := map[string]any{
		"action":     "deleted",
		"discussion": map[string]any{"node_id": "D_kwABC", "number": 5},
		"comment":    map[string]any{"node_id": "DC_kwXYZ", "body": ""},
		"sender":     map[string]any{"login": "bob"},
		"repository": map[string]any{"full_name": "acme/platform"},
	}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, signedRequest(t, "discussion_comment", payload))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(sw.deleted) != 1 {
		t.Fatalf("deleted %d, want 1", len(sw.deleted))
	}
}

func TestWebhook_UnknownEvent_IsNoOp(t *testing.T) {
	sw := &fakeSpineWriter{}
	wh := NewWebhook(testSecret, sw)

	payload := map[string]any{"action": "pinned"}
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, signedRequest(t, "discussion_pinned", payload))

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if len(sw.appended)+len(sw.amended)+len(sw.deleted)+len(sw.archived) != 0 {
		t.Error("expected no spine writes for unknown event")
	}
}
