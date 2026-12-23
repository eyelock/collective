package bindings

// fanout_errors_test.go — error-branch coverage for fanout.go's per-adapter
// mirror functions (Slack/GitHub Issues/GitHub Discussions/JIRA/email). Every
// mirror function is best-effort (ADR-0050 §3): a failure at any step logs a
// warning and returns without propagating an error, so these tests assert
// "did not panic, and the observable side effect (materialise / echo record)
// did or did not happen as expected" rather than a returned error value.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

// --- MirrorDiscussionViaBindings top-level branches -------------------------

func TestMirrorDiscussionViaBindings_ListBindingsError(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Store:        &fakeBindingStore{discListErr: fmt.Errorf("db down")},
		Integrations: &fakeIntegrationStore{},
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hi", "", "")
}

func TestMirrorDiscussionViaBindings_EmailBindingDispatches(t *testing.T) {
	// Exercises the "email" case of MirrorDiscussionViaBindings' own switch
	// (as opposed to calling mirrorDiscussionToEmail directly) — no creds
	// configured, so it logs and returns, but the switch case itself runs.
	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "email", ExternalRef: "p@example.com", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsErr: fmt.Errorf("no creds")},
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hi", "", "")
}

// --- mirrorDiscussionToSlack error branches ----------------------------------

func TestMirrorDiscussionToSlack_NoIntegrationConfig(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsErr: fmt.Errorf("no creds")},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "slack", ExternalRef: "C123", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToSlack(context.Background(), "c1", b, "d1", "m1", "hi", "", "")
}

func TestMirrorDiscussionToSlack_PostFails(t *testing.T) {
	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":false,"error":"channel_not_found"}`))
	}))
	defer slackSrv.Close()

	fb := &fakeBindingStore{
		discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "slack", ExternalRef: "C123", PartnerIntegrationID: &testPID}},
	}
	d := &Deps{
		Logger:       discardLogger(),
		Store:        fb,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"bot_token": "xoxb-test", "api_base": slackSrv.URL}},
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hi", "", "")
	if fb.createdDiscScopeType != "" {
		t.Error("a failed post must not materialise a thread")
	}
}

func TestMirrorDiscussionToSlack_MaterialiseFails(t *testing.T) {
	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"ts":"1700.99"}`))
	}))
	defer slackSrv.Close()

	fb := &fakeBindingStore{
		discBindings:  []DiscussionBinding{{ID: "b1", AdapterType: "slack", ExternalRef: "C123", PartnerIntegrationID: &testPID}},
		discCreateErr: fmt.Errorf("unique violation"),
	}
	d := &Deps{
		Logger:       discardLogger(),
		Store:        fb,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"bot_token": "xoxb-test", "api_base": slackSrv.URL}},
	}
	// Should not panic even though CreateDiscussionBinding fails after a
	// successful post — the mirror is still best-effort.
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hi", "", "")
}

func TestMirrorDiscussionToSlack_EchoRecordFails(t *testing.T) {
	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"ts":"1700.99"}`))
	}))
	defer slackSrv.Close()

	echos := &fakeEchoStore{recordErr: fmt.Errorf("db down")}
	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "slack", ExternalRef: "C123", PartnerIntegrationID: &testPID}},
		},
		Echos:        echos,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"bot_token": "xoxb-test", "api_base": slackSrv.URL}},
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hi", "", "")
	if len(echos.recorded) != 1 {
		t.Fatalf("expected the (failing) record attempt, got %d", len(echos.recorded))
	}
}

// --- mirrorDiscussionToGitHubDiscussions: category/open-thread branches -----

func TestMirrorDiscussionToGitHubDiscussions_MissingToken(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{}}, // no token
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "eyelock/repo#DIC_1", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hi")
}

func TestMirrorDiscussionToGitHubDiscussions_OpenWithTopicFromForums(t *testing.T) {
	// With Forums wired, the opened discussion's title must come from
	// GetDiscussion's Topic (lines 206-209) instead of the "Discussion" default.
	var createBody string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := readBody(t, r)
		switch {
		case strings.Contains(b, "createDiscussion"):
			createBody = b
			_, _ = w.Write([]byte(`{"data":{"createDiscussion":{"discussion":{"id":"D_2","number":9,"url":""}}}}`))
		case strings.Contains(b, "repository(owner"):
			_, _ = w.Write([]byte(`{"data":{"repository":{"id":"R_1"}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer gh.Close()

	fb := &fakeBindingStore{}
	d := &Deps{
		Logger:       discardLogger(),
		Store:        fb,
		Forums:       &fakeForumStore{getDisc: forums.DiscussionSummary{Topic: "A topic from the spine"}},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "eyelock/repo#DIC_1", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hello")
	if !strings.Contains(createBody, "A topic from the spine") {
		t.Errorf("createDiscussion mutation must carry the spine topic, got %s", createBody)
	}
}

func TestMirrorDiscussionToGitHubDiscussions_RepositoryLookupFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer gh.Close()

	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "eyelock/repo#DIC_1", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hi")
}

func TestMirrorDiscussionToGitHubDiscussions_CreateDiscussionFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		if strings.Contains(body, "createDiscussion") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"repository":{"id":"R_1"}}}`))
	}))
	defer gh.Close()

	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "eyelock/repo#DIC_1", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hi")
}

func TestMirrorDiscussionToGitHubDiscussions_OpenMaterialiseFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		switch {
		case strings.Contains(body, "createDiscussion"):
			_, _ = w.Write([]byte(`{"data":{"createDiscussion":{"discussion":{"id":"D_3","number":11,"url":""}}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"repository":{"id":"R_1"}}}`))
		}
	}))
	defer gh.Close()

	fb := &fakeBindingStore{discCreateErr: fmt.Errorf("unique violation")}
	echos := &fakeEchoStore{}
	d := &Deps{
		Logger:       discardLogger(),
		Store:        fb,
		Echos:        echos,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "eyelock/repo#DIC_1", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hi")
	// The echo is still recorded even though materialise failed — a separate
	// best-effort step.
	if len(echos.recorded) != 1 {
		t.Fatalf("expected the echo to still be recorded, got %d", len(echos.recorded))
	}
}

func TestMirrorDiscussionToGitHubDiscussions_OpenEchoRecordFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		switch {
		case strings.Contains(body, "createDiscussion"):
			_, _ = w.Write([]byte(`{"data":{"createDiscussion":{"discussion":{"id":"D_4","number":12,"url":""}}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"repository":{"id":"R_1"}}}`))
		}
	}))
	defer gh.Close()

	echos := &fakeEchoStore{recordErr: fmt.Errorf("db down")}
	d := &Deps{
		Logger:       discardLogger(),
		Store:        &fakeBindingStore{},
		Echos:        echos,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "eyelock/repo#DIC_1", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hi")
}

// --- mirrorDiscussionToGitHubDiscussions: comment (existing-thread) branches -

func TestMirrorDiscussionToGitHubDiscussions_InvalidThreadRef(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test"}},
	}
	// No "#" (not a category ref) and not "owner/repo/number" either.
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "bad-ref", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hi")
}

func TestMirrorDiscussionToGitHubDiscussions_DiscussionIDLookupFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer gh.Close()

	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "acme/platform/3", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hi")
}

func TestMirrorDiscussionToGitHubDiscussions_AddCommentFails(t *testing.T) {
	var calls int
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			// DiscussionID lookup succeeds.
			_, _ = w.Write([]byte(`{"data":{"repository":{"discussion":{"id":"D_1"}}}}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer gh.Close()

	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "acme/platform/3", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hi")
}

func TestMirrorDiscussionToGitHubDiscussions_CommentEchoRecordFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"repository":{"discussion":{"id":"D_kwABC"}},"addDiscussionComment":{"comment":{"id":"DC_kwXYZ"}}}}`))
	}))
	defer gh.Close()

	echos := &fakeEchoStore{recordErr: fmt.Errorf("db down")}
	d := &Deps{
		Logger:       discardLogger(),
		Echos:        echos,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "github-discussions", ExternalRef: "acme/platform/3", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToGitHubDiscussions(context.Background(), "c1", b, "d1", "m1", "hi")
	if len(echos.recorded) != 1 {
		t.Fatalf("expected the (failing) record attempt, got %d", len(echos.recorded))
	}
}

// --- mirrorDiscussionToEmail: Forums topic + materialise-after-success -------

func TestMirrorDiscussionToEmail_OpenThread_TopicFromForums(t *testing.T) {
	// Forums wired with a topic; SMTP dial fails fast (unreachable port), but
	// the topic lookup (lines 304-307) still runs before the send attempt.
	d := &Deps{
		Logger: discardLogger(),
		Forums: &fakeForumStore{getDisc: forums.DiscussionSummary{Topic: "Ignored on failure, but exercised"}},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{
			"smtp_host": "127.0.0.1", "smtp_port": "1", "smtp_security": "none", "from_address": "noreply@collective.local",
		}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "email", ExternalRef: "p@example.com", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToEmail(context.Background(), "c1", b, "d1", "m1", "hello")
}

func TestMirrorDiscussionToEmail_OpenThread_SucceedsThenMaterialiseFails(t *testing.T) {
	host, port := startFakeSMTP(t)
	fb := &fakeBindingStore{discCreateErr: fmt.Errorf("unique violation")}
	d := &Deps{
		Logger: discardLogger(),
		Store:  fb,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{
			"smtp_host": host, "smtp_port": port, "smtp_security": "none", "from_address": "noreply@collective.local",
		}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "email", ExternalRef: "p@example.com", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToEmail(context.Background(), "c1", b, "d1", "m1", "hello")
}

func TestMirrorDiscussionToEmail_OpenThread_SucceedsAndMaterialises(t *testing.T) {
	host, port := startFakeSMTP(t)
	fb := &fakeBindingStore{discCreateID: "new-id"}
	d := &Deps{
		Logger: discardLogger(),
		Store:  fb,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{
			"smtp_host": host, "smtp_port": port, "smtp_security": "none", "from_address": "noreply@collective.local",
		}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "email", ExternalRef: "p@example.com", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToEmail(context.Background(), "c1", b, "d1", "m1", "hello")
	if fb.createdDiscAdapterType != "email" {
		t.Errorf("expected the thread to materialise, got adapter_type=%q", fb.createdDiscAdapterType)
	}
	if !strings.HasSuffix(fb.createdDiscExternalRef, ":p@example.com") {
		t.Errorf("materialised ref = %q, want a msgId:address form", fb.createdDiscExternalRef)
	}
}

// --- MirrorTaskCommentViaBindings / MirrorTaskCloseViaBindings list errors --

func TestMirrorTaskCommentViaBindings_ListError(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Store:        &fakeBindingStore{taskListErr: fmt.Errorf("db down")},
		Integrations: &fakeIntegrationStore{},
	}
	d.MirrorTaskCommentViaBindings(context.Background(), "c1", "t1", "cm1", "hi")
}

func TestMirrorTaskCloseViaBindings_ListError(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Store:        &fakeBindingStore{taskListErr: fmt.Errorf("db down")},
		Integrations: &fakeIntegrationStore{},
	}
	d.MirrorTaskCloseViaBindings(context.Background(), "c1", "t1")
}

// --- MirrorTaskStatusViaBindings (previously entirely untested) -------------

func TestMirrorTaskStatusViaBindings_NilSafe(t *testing.T) {
	d := &Deps{Logger: discardLogger()}
	d.MirrorTaskStatusViaBindings(context.Background(), "c1", "t1", "done")
}

func TestMirrorTaskStatusViaBindings_ListError(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Store:        &fakeBindingStore{taskListErr: fmt.Errorf("db down")},
		Integrations: &fakeIntegrationStore{},
	}
	d.MirrorTaskStatusViaBindings(context.Background(), "c1", "t1", "done")
}

func TestMirrorTaskStatusViaBindings_GitHubBinding(t *testing.T) {
	var patched bool
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			patched = true
		}
		_, _ = w.Write([]byte(`{"number":7,"state":"open"}`))
	}))
	defer gh.Close()

	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			taskBindings: []TaskBinding{{ID: "tb1", AdapterType: "github-issues", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	d.MirrorTaskStatusViaBindings(context.Background(), "c1", "t1", "in_progress")
	if !patched {
		t.Error("expected GitHub PATCH to be invoked")
	}
}

func TestMirrorTaskStatusViaBindings_JiraClosedDelegatesToClose(t *testing.T) {
	var calls int
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"transitions":[{"id":"31","name":"Done"}]}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer jiraSrv.Close()

	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			taskBindings: []TaskBinding{{ID: "tb1", AdapterType: "jira", ExternalRef: "PROJ-3", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "jira-pat", "site_url": jiraSrv.URL}},
	}
	d.MirrorTaskStatusViaBindings(context.Background(), "c1", "t1", "done")
	if calls < 2 {
		t.Errorf("expected the close path (transitions lookup + transition), got %d calls", calls)
	}
}

// --- mirrorTaskStatusToGitHub error branches ---------------------------------

func TestMirrorTaskStatusToGitHub_InvalidRef(t *testing.T) {
	d := &Deps{Logger: discardLogger()}
	d.mirrorTaskStatusToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "bad-ref"}, "open")
}

func TestMirrorTaskStatusToGitHub_NoCreds(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsErr: fmt.Errorf("no creds")},
	}
	d.mirrorTaskStatusToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}, "open")
}

func TestMirrorTaskStatusToGitHub_MissingToken(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{}},
	}
	d.mirrorTaskStatusToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}, "open")
}

func TestMirrorTaskStatusToGitHub_UpdateFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer gh.Close()

	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	d.mirrorTaskStatusToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}, "closed")
}

// --- mirrorTaskCommentToJIRA error branches ----------------------------------

func TestMirrorTaskCommentToJIRA_NoCreds(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsErr: fmt.Errorf("no creds")},
	}
	d.mirrorTaskCommentToJIRA(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "PROJ-7", PartnerIntegrationID: &testPID}, "cm1", "hi")
}

func TestMirrorTaskCommentToJIRA_InvalidRef(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "jira-pat"}},
	}
	d.mirrorTaskCommentToJIRA(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "notanissuekey", PartnerIntegrationID: &testPID}, "cm1", "hi")
}

func TestMirrorTaskCommentToJIRA_AddCommentFails(t *testing.T) {
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer jiraSrv.Close()

	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "jira-pat", "site_url": jiraSrv.URL}},
	}
	d.mirrorTaskCommentToJIRA(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "PROJ-7", PartnerIntegrationID: &testPID}, "cm1", "hi")
}

func TestMirrorTaskCommentToJIRA_EchoRecordFails(t *testing.T) {
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"10001"}`))
	}))
	defer jiraSrv.Close()

	echos := &fakeEchoStore{recordErr: fmt.Errorf("db down")}
	d := &Deps{
		Logger:       discardLogger(),
		Echos:        echos,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "jira-pat", "site_url": jiraSrv.URL}},
	}
	d.mirrorTaskCommentToJIRA(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "PROJ-7", PartnerIntegrationID: &testPID}, "cm1", "hi")
	if len(echos.recorded) != 1 {
		t.Fatalf("expected the (failing) record attempt, got %d", len(echos.recorded))
	}
}

// --- mirrorTaskCloseToJIRA error branches ------------------------------------

func TestMirrorTaskCloseToJIRA_NoCreds(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsErr: fmt.Errorf("no creds")},
	}
	d.mirrorTaskCloseToJIRA(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "PROJ-3", PartnerIntegrationID: &testPID})
}

func TestMirrorTaskCloseToJIRA_InvalidRef(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "jira-pat"}},
	}
	d.mirrorTaskCloseToJIRA(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "notanissuekey", PartnerIntegrationID: &testPID})
}

func TestMirrorTaskCloseToJIRA_NoDoneTransition(t *testing.T) {
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"transitions":[{"id":"1","name":"Reopen"}]}`))
	}))
	defer jiraSrv.Close()

	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "jira-pat", "site_url": jiraSrv.URL}},
	}
	d.mirrorTaskCloseToJIRA(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "PROJ-3", PartnerIntegrationID: &testPID})
}

// --- mirrorTaskCommentToGitHub error branches --------------------------------

func TestMirrorTaskCommentToGitHub_NoCreds(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsErr: fmt.Errorf("no creds")},
	}
	d.mirrorTaskCommentToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}, "t1", "cm1", "hi")
}

func TestMirrorTaskCommentToGitHub_MissingToken(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{}},
	}
	d.mirrorTaskCommentToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}, "t1", "cm1", "hi")
}

func TestMirrorTaskCommentToGitHub_CreateIssueFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer gh.Close()

	fb := &fakeBindingStore{}
	d := &Deps{
		Logger:       discardLogger(),
		Store:        fb,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	// A repo-only ref (trailing slash, no issue number yet) — the "open the
	// issue" leg.
	d.mirrorTaskCommentToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/", PartnerIntegrationID: &testPID}, "t1", "cm1", "hi")
	if fb.updatedTaskBindingID != "" {
		t.Error("a failed issue open must not materialise the binding")
	}
}

func TestMirrorTaskCommentToGitHub_MaterialiseFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/issues"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"number":9,"title":"t","state":"open"}`))
		case strings.HasSuffix(r.URL.Path, "/comments"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":1,"body":"hi"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gh.Close()

	fb := &fakeBindingStore{taskUpdateRefErr: fmt.Errorf("db down")}
	d := &Deps{
		Logger:       discardLogger(),
		Store:        fb,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	d.mirrorTaskCommentToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/", PartnerIntegrationID: &testPID}, "t1", "cm1", "hi")
}

func TestMirrorTaskCommentToGitHub_CreateCommentFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer gh.Close()

	echos := &fakeEchoStore{}
	d := &Deps{
		Logger:       discardLogger(),
		Echos:        echos,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	// Already-materialised ref (owner/repo/number) — straight to comment.
	d.mirrorTaskCommentToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}, "t1", "cm1", "hi")
	if len(echos.recorded) != 0 {
		t.Error("a failed comment post must not record an echo")
	}
}

func TestMirrorTaskCommentToGitHub_EchoRecordFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42,"body":"hi"}`))
	}))
	defer gh.Close()

	echos := &fakeEchoStore{recordErr: fmt.Errorf("db down")}
	d := &Deps{
		Logger:       discardLogger(),
		Echos:        echos,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	d.mirrorTaskCommentToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}, "t1", "cm1", "hi")
	if len(echos.recorded) != 1 {
		t.Fatalf("expected the (failing) record attempt, got %d", len(echos.recorded))
	}
}

// --- mirrorTaskCloseToGitHub error branches ----------------------------------

func TestMirrorTaskCloseToGitHub_InvalidRef(t *testing.T) {
	d := &Deps{Logger: discardLogger()}
	d.mirrorTaskCloseToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "bad-ref"})
}

func TestMirrorTaskCloseToGitHub_NoCreds(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsErr: fmt.Errorf("no creds")},
	}
	d.mirrorTaskCloseToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID})
}

func TestMirrorTaskCloseToGitHub_MissingToken(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{}},
	}
	d.mirrorTaskCloseToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID})
}

func TestMirrorTaskCloseToGitHub_UpdateFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer gh.Close()

	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
	}
	d.mirrorTaskCloseToGitHub(context.Background(), "c1", TaskBinding{ID: "tb1", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID})
}

// --- test helpers -------------------------------------------------------------

func readBody(t *testing.T, r *http.Request) string {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(b)
}

// startFakeSMTP runs a minimal SMTP server good enough for net/smtp.SendMail's
// unauthenticated plain-SMTP path ("smtp_security":"none"): it always accepts
// EHLO/HELO/MAIL/RCPT/DATA/QUIT so mirrorDiscussionToEmail's OpenThread call
// succeeds — the only way to reach its post-send materialise branch, since
// production hardcodes a nil SendMailFunc (real SMTP), not a mockable seam.
func startFakeSMTP(t *testing.T) (host, port string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFakeSMTP(conn)
		}
	}()
	h, p, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split addr: %v", err)
	}
	return h, p
}

func serveFakeSMTP(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	write := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
	write("220 fake.local ESMTP")
	inData := false
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				write("250 OK")
			}
			continue
		}
		upper := strings.ToUpper(line)
		switch upper {
		case "DATA":
			write("354 Send data")
			inData = true
		case "QUIT":
			write("221 Bye")
			return
		default:
			// EHLO/HELO/MAIL FROM/RCPT TO all accept unconditionally — this
			// stub only needs to prove the send succeeded, not enforce SMTP
			// semantics.
			write("250 OK")
		}
	}
}

// A personal connection whose owner is deactivated is skipped: nothing is sent
// and nothing is materialised (ADR-0144).
func TestMirrorDiscussionViaBindings_OwnerDeactivatedSendsNothing(t *testing.T) {
	sent := 0
	slackSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent++ }))
	defer slackSrv.Close()

	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "slack", ExternalRef: "C123", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{
			credsResult: map[string]string{"bot_token": "xoxb-test", "api_base": slackSrv.URL},
			credsErr:    integrations.ErrOwnerDeactivated,
		},
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hi", "", "")
	if sent != 0 {
		t.Errorf("sent %d requests through a deactivated owner's connection, want 0", sent)
	}
}
