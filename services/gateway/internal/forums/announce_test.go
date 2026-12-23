package forums

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func announceDeps(token string, targets []MotdTarget, openErr error) *Deps {
	fs := &fakeStore{
		motdTargets:    targets,
		motdTargetsErr: openErr,
	}
	d := depsFor(fs)
	d.ReleaseAnnounceToken = token
	return d
}

// announceDepsStartErr is announceDeps with the underlying Store's
// StartDiscussion failing — the Discussion.OpenThread call inside the
// per-target loop returns an error, exercising the skipped++/continue branch.
func announceDepsStartErr(token string, targets []MotdTarget, startErr error) *Deps {
	fs := &fakeStore{
		motdTargets: targets,
		startErr:    startErr,
	}
	d := depsFor(fs)
	d.ReleaseAnnounceToken = token
	return d
}

func announceReq(token, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/v1/internal/release-announce", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func TestHandleReleaseAnnounce_TokenDisabled(t *testing.T) {
	d := announceDeps("", nil, nil)
	rec := httptest.NewRecorder()
	d.HandleReleaseAnnounce(rec, announceReq("anything", `{"tag":"v1.0","body":"notes"}`))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (disabled)", rec.Code)
	}
}

func TestHandleReleaseAnnounce_WrongToken(t *testing.T) {
	d := announceDeps("secret", nil, nil)
	rec := httptest.NewRecorder()
	d.HandleReleaseAnnounce(rec, announceReq("wrong", `{"tag":"v1.0","body":"notes"}`))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (wrong token)", rec.Code)
	}
}

func TestHandleReleaseAnnounce_InvalidJSON(t *testing.T) {
	d := announceDeps("secret", nil, nil)
	rec := httptest.NewRecorder()
	d.HandleReleaseAnnounce(rec, announceReq("secret", `{bad`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleReleaseAnnounce_MissingFields(t *testing.T) {
	d := announceDeps("secret", nil, nil)
	rec := httptest.NewRecorder()
	d.HandleReleaseAnnounce(rec, announceReq("secret", `{"tag":"v1.0"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleReleaseAnnounce_NoTargets(t *testing.T) {
	d := announceDeps("secret", nil, nil)
	rec := httptest.NewRecorder()
	d.HandleReleaseAnnounce(rec, announceReq("secret", `{"tag":"v1.0","body":"notes"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestHandleReleaseAnnounce_PostsToTargets(t *testing.T) {
	targets := []MotdTarget{
		{CollectiveID: vUUID, ForumID: vUUID, AdminID: vUUID},
	}
	d := announceDeps("secret", targets, nil)
	rec := httptest.NewRecorder()
	d.HandleReleaseAnnounce(rec, announceReq("secret", `{"tag":"v1.0","body":"## What's New\n- stuff"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"posted":1`) {
		t.Errorf("expected posted=1 in response, got %s", rec.Body.String())
	}
}

func TestHandleReleaseAnnounce_TargetsQueryFails(t *testing.T) {
	d := announceDeps("secret", nil, errors.New("db down"))
	rec := httptest.NewRecorder()
	d.HandleReleaseAnnounce(rec, announceReq("secret", `{"tag":"v1.0","body":"notes"}`))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (MOTDTargets error)", rec.Code)
	}
}

func TestHandleReleaseAnnounce_OpenThreadFailsForOneTarget(t *testing.T) {
	targets := []MotdTarget{
		{CollectiveID: vUUID, ForumID: vUUID, AdminID: vUUID},
	}
	d := announceDepsStartErr("secret", targets, errors.New("post failed"))
	rec := httptest.NewRecorder()
	d.HandleReleaseAnnounce(rec, announceReq("secret", `{"tag":"v1.0","body":"notes"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"skipped":1`) {
		t.Errorf("expected skipped=1 in response, got %s", rec.Body.String())
	}
}

// TestHandleReleaseAnnounce_ChannelScoped proves the gateway's own channel
// (ADR-0163/0169) is threaded into MOTDTargets, so the store — not the
// handler — is what excludes a stale cross-channel collective row.
func TestHandleReleaseAnnounce_ChannelScoped(t *testing.T) {
	d := announceDeps("secret", nil, nil)
	d.Channel = "prod"
	rec := httptest.NewRecorder()
	d.HandleReleaseAnnounce(rec, announceReq("secret", `{"tag":"v1.0","body":"notes"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	fs := d.Store.(*fakeStore)
	if fs.motdTargetsChannel != "prod" {
		t.Errorf("MOTDTargets channel = %q, want %q", fs.motdTargetsChannel, "prod")
	}
}
