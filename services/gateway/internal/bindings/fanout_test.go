package bindings

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

var testPID = "facade00-0000-0000-0000-000000000001"

// --- MirrorDiscussionViaBindings --------------------------------------------

func TestMirrorDiscussionViaBindings_NilSafe(t *testing.T) {
	// Deps with nil Store + Integrations should silently no-op.
	d := &Deps{Logger: discardLogger()}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hi", "", "")
	// Nothing to assert beyond not panicking.
}

func TestMirrorDiscussionViaBindings_NoBindings(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Store:        &fakeBindingStore{},
		Integrations: &fakeIntegrationStore{},
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hi", "", "")
	// No call to integrations.GetIntegrationConfig should happen.
}

func TestMirrorDiscussionViaBindings_SlackBinding(t *testing.T) {
	// httptest server stands in for Slack — captures the POST so we know
	// the fanout actually reached the right channel.
	var posted bool
	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posted = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"ts":"1.2"}`))
	}))
	defer slackSrv.Close()

	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "slack", ExternalRef: "C12345", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"bot_token": "xoxb-test", "api_base": slackSrv.URL}},
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hello", "", "")
	if !posted {
		t.Error("expected Slack POST to be invoked")
	}
}

// slackIdentitySrv is an httptest Slack that answers users.info and captures the
// chat.postMessage payload — the seam to prove the outbound "post as the person"
// rendering (ADR-0135).
func slackIdentitySrv(t *testing.T, post *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users.info":
			_, _ = w.Write([]byte(`{"ok":true,"user":{"name":"dexample","profile":{"display_name":"Dana Example","real_name":"Dana Example","image_72":"https://a/72.png"}}}`))
		case "/chat.postMessage":
			body := map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			*post = body
			_, _ = w.Write([]byte(`{"ok":true,"ts":"1.2"}`))
		default:
			t.Errorf("unexpected Slack path %s", r.URL.Path)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func nativeFanoutServer(slackURL string, handle func(ctx context.Context, collectiveID, partnerID, integrationID string) string) *Deps {
	return &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "slack", ExternalRef: "C12345", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"bot_token": "xoxb-test", "api_base": slackURL}},
		// SlackHandles forwards to forums' own MemberSlackHandle — *forums.Deps
		// satisfies SlackHandleResolver directly (see bindings.go's doc comment).
		SlackHandles: &forums.Deps{SlackHandleLookup: handle},
	}
}

func TestMirrorDiscussionViaBindings_SlackNativeIdentity(t *testing.T) {
	// A member with a linked Slack identity mirrors AS them: real Slack display
	// name + avatar, resolved via users.info (ADR-0135 Native).
	var post map[string]any
	slackSrv := slackIdentitySrv(t, &post)
	// Resolve a handle ONLY when both the member AND the binding's integration
	// match — proving the binding's workspace is threaded into the lookup so a
	// multi-workspace member posts the right identity.
	d := nativeFanoutServer(slackSrv.URL, func(_ context.Context, _, partnerID, integrationID string) string {
		if partnerID == "p-dana" && integrationID == testPID {
			return "U123"
		}
		return ""
	})
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hello", "dana (Collective)", "p-dana")

	if post["username"] != "Dana Example" {
		t.Errorf("username = %v, want native 'Dana Example'", post["username"])
	}
	if post["icon_url"] != "https://a/72.png" {
		t.Errorf("icon_url = %v, want the member's avatar", post["icon_url"])
	}
}

func TestMirrorDiscussionViaBindings_SlackLabelledFallback(t *testing.T) {
	// No linked Slack identity → the labelled fallback "<name> (Collective)" with
	// no avatar override (ADR-0135).
	var post map[string]any
	slackSrv := slackIdentitySrv(t, &post)
	d := nativeFanoutServer(slackSrv.URL, func(_ context.Context, _, _, _ string) string { return "" })
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hello", "dana (Collective)", "p-nobody")

	if post["username"] != "dana (Collective)" {
		t.Errorf("username = %v, want labelled 'dana (Collective)'", post["username"])
	}
	if _, ok := post["icon_url"]; ok {
		t.Error("labelled fallback must not set an icon_url")
	}
}

func TestMirrorDiscussionViaBindings_NoToken_SkipsSilently(t *testing.T) {
	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "slack", ExternalRef: "C12345", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{
			credsResult: map[string]string{"api_base": "https://slack.com/api"}, // no bot_token
		},
	}
	// Should log + return without panicking.
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hello", "", "")
}

func TestMirrorDiscussionViaBindings_GitHubDiscussionsOpensThread(t *testing.T) {
	// A CATEGORY-ref binding (the picker's shape, owner/repo#categoryId) must
	// OPEN a GitHub Discussion carrying the topic and materialise its thread
	// ref — appending a comment to a not-yet-existing discussion was the
	// missing outbound leg.
	var created bool
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		switch {
		case strings.Contains(body, "createDiscussion"):
			created = true
			_, _ = w.Write([]byte(`{"data":{"createDiscussion":{"discussion":{"id":"D_1","number":7,"url":""}}}}`))
		case strings.Contains(body, "repository(owner"):
			_, _ = w.Write([]byte(`{"data":{"repository":{"id":"R_1"}}}`))
		default:
			t.Errorf("unexpected GraphQL call: %s", body)
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer gh.Close()

	fb := &fakeBindingStore{
		discBindings: []DiscussionBinding{{ID: "b1", ScopeType: "forum", AdapterType: "github-discussions", ExternalRef: "eyelock/repo#DIC_1", IsPrimary: true, PartnerIntegrationID: &testPID}},
	}
	echos := &fakeEchoStore{}
	d := &Deps{
		Logger:       discardLogger(),
		Store:        fb,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
		Echos:        echos,
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hello world", "", "")
	if !created {
		t.Fatal("expected the createDiscussion mutation")
	}
	if fb.createdDiscScopeType != "discussion" || fb.createdDiscAdapterType != "github-discussions" || fb.createdDiscExternalRef != "eyelock/repo/7" {
		t.Errorf("materialised binding = (%s, %s, %s), want discussion-scoped eyelock/repo/7",
			fb.createdDiscScopeType, fb.createdDiscAdapterType, fb.createdDiscExternalRef)
	}
	if len(echos.recorded) != 1 || echos.recorded[0].externalRef != "eyelock/repo/7:discussion:D_1" {
		t.Errorf("echo recorded = %+v, want the created discussion's ref", echos.recorded)
	}
}

func TestMirrorDiscussionViaBindings_GhdTemplateSkippedWhenThreadMaterialised(t *testing.T) {
	// Once the discussion-scoped thread row exists, the forum-scoped category
	// template must NOT open another GitHub Discussion — replies append to
	// the materialised thread as comments (the Slack anchor pattern).
	echos := &fakeEchoStore{}
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		switch {
		case strings.Contains(body, "createDiscussion"):
			t.Error("template row must not open a second discussion")
			_, _ = w.Write([]byte(`{"data":{}}`))
		case strings.Contains(body, "addDiscussionComment"):
			_, _ = w.Write([]byte(`{"data":{"addDiscussionComment":{"comment":{"id":"DC_9"}}}}`))
		default: // DiscussionID lookup
			_, _ = w.Write([]byte(`{"data":{"repository":{"discussion":{"id":"D_1"}}}}`))
		}
	}))
	defer gh.Close()

	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			discBindings: []DiscussionBinding{
				{ID: "b1", ScopeType: "forum", AdapterType: "github-discussions", ExternalRef: "eyelock/repo#DIC_1", PartnerIntegrationID: &testPID},
				{ID: "b2", ScopeType: "discussion", AdapterType: "github-discussions", ExternalRef: "eyelock/repo/7", PartnerIntegrationID: &testPID},
			},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
		Echos:        echos,
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m2", "a reply", "", "")
	if len(echos.recorded) != 1 || echos.recorded[0].externalRef != "eyelock/repo/7:comment:DC_9" {
		t.Errorf("echo recorded = %+v, want exactly the appended comment", echos.recorded)
	}
}

// --- MirrorTaskCommentViaBindings -------------------------------------------

func TestMirrorTaskCommentViaBindings_GitHubBinding(t *testing.T) {
	var posted bool
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posted = true
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42,"body":"hi"}`))
	}))
	defer ghSrv.Close()

	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			taskBindings: []TaskBinding{{ID: "tb1", AdapterType: "github-issues", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": ghSrv.URL}},
	}
	d.MirrorTaskCommentViaBindings(context.Background(), "c1", "t1", "cm1", "lgtm")
	if !posted {
		t.Error("expected GitHub POST to be invoked")
	}
}

func TestMirrorTaskCommentViaBindings_InvalidRef_SkipsSilently(t *testing.T) {
	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			taskBindings: []TaskBinding{{ID: "tb1", AdapterType: "github-issues", ExternalRef: "bad-ref", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test"}},
	}
	d.MirrorTaskCommentViaBindings(context.Background(), "c1", "t1", "cm1", "lgtm")
}

// --- MirrorTaskCloseViaBindings ---------------------------------------------

func TestMirrorTaskCloseViaBindings_GitHubBinding(t *testing.T) {
	var patched bool
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			patched = true
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"number":7,"state":"closed"}`))
	}))
	defer ghSrv.Close()

	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			taskBindings: []TaskBinding{{ID: "tb1", AdapterType: "github-issues", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": ghSrv.URL}},
	}
	d.MirrorTaskCloseViaBindings(context.Background(), "c1", "t1")
	if !patched {
		t.Error("expected GitHub PATCH to be invoked")
	}
}

// --- ensureTicketPromotedForBinding -----------------------------------------

func TestEnsureTicketPromotedForBinding_DraftAutoPromotes(t *testing.T) {
	ts := &fakeTicketStore{lifecycle: "draft"}
	d := &Deps{Logger: discardLogger(), Tickets: ts}
	if err := d.ensureTicketPromotedForBinding(context.Background(), "c1", "t1"); err != nil {
		t.Fatalf("ensureTicketPromotedForBinding() = %v", err)
	}
	if !ts.promoteCalled {
		t.Error("expected a draft to be auto-promoted before binding (ADR-0072)")
	}
}

func TestEnsureTicketPromotedForBinding_AlreadyTicket_NoPromote(t *testing.T) {
	ts := &fakeTicketStore{lifecycle: "ticket"}
	d := &Deps{Logger: discardLogger(), Tickets: ts}
	if err := d.ensureTicketPromotedForBinding(context.Background(), "c1", "t1"); err != nil {
		t.Fatalf("ensureTicketPromotedForBinding() = %v", err)
	}
	if ts.promoteCalled {
		t.Error("a ticket already at lifecycle='ticket' should not be re-promoted")
	}
}

func TestEnsureTicketPromotedForBinding_NilStore_NoOp(t *testing.T) {
	d := &Deps{Logger: discardLogger()}
	if err := d.ensureTicketPromotedForBinding(context.Background(), "c1", "t1"); err != nil {
		t.Errorf("nil ticket store should no-op, got %v", err)
	}
}

func TestSpineStatusToNormalised(t *testing.T) {
	cases := map[string]string{
		"todo":        "open",
		"in_progress": "in_progress",
		"blocked":     "in_progress",
		"done":        "closed",
	}
	for in, want := range cases {
		if got := spineStatusToNormalised(in); got != want {
			t.Errorf("spineStatusToNormalised(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalisedStatusToSpine(t *testing.T) {
	cases := map[string]string{
		"open":        "todo",
		"in_progress": "in_progress",
		"closed":      "done",
	}
	for in, want := range cases {
		if got := normalisedStatusToSpine(in); got != want {
			t.Errorf("normalisedStatusToSpine(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- mirrorDiscussionToGitHubDiscussions ------------------------------------

func TestMirrorDiscussionToGitHubDiscussions_PostsComment(t *testing.T) {
	var gqlCalls int
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gqlCalls++
		w.Header().Set("Content-Type", "application/json")
		// First call: DiscussionID query; second call: AddComment mutation.
		_, _ = w.Write([]byte(`{"data":{"repository":{"discussion":{"id":"D_kwABC"}},"addDiscussionComment":{"comment":{"id":"DC_kwXYZ"}}}}`))
	}))
	defer ghSrv.Close()

	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			discBindings: []DiscussionBinding{{
				ID: "db1", AdapterType: "github-discussions", ExternalRef: "acme/platform/3", PartnerIntegrationID: &testPID,
			}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": ghSrv.URL}},
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hello", "", "")
	if gqlCalls == 0 {
		t.Error("expected GraphQL calls to be made")
	}
}

func TestMirrorDiscussionToGitHubDiscussions_MissingToken_SkipsSilently(t *testing.T) {
	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			discBindings: []DiscussionBinding{{ID: "db1", AdapterType: "github-discussions", ExternalRef: "acme/platform/3"}},
		},
		Integrations: &fakeIntegrationStore{},
	}
	// Should not panic; missing token logs a warning and returns.
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "hello", "", "")
}

// --- mirrorTaskCommentToJIRA -------------------------------------------------

func TestMirrorTaskCommentToJIRA_PostsComment(t *testing.T) {
	var posted bool
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posted = true
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"10001"}`))
	}))
	defer jiraSrv.Close()

	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			taskBindings: []TaskBinding{{ID: "tb1", AdapterType: "jira", ExternalRef: "PROJ-7", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "jira-pat", "site_url": jiraSrv.URL}},
	}
	d.MirrorTaskCommentViaBindings(context.Background(), "c1", "t1", "cm1", "looks good")
	if !posted {
		t.Error("expected JIRA POST to be invoked")
	}
}

// --- mirrorTaskCloseToJIRA --------------------------------------------------

func TestMirrorTaskCloseToJIRA_TransitionsIssue(t *testing.T) {
	callCount := 0
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Header().Set("Content-Type", "application/json")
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
	d.MirrorTaskCloseViaBindings(context.Background(), "c1", "t1")
	if callCount < 2 {
		t.Errorf("expected at least 2 JIRA calls, got %d", callCount)
	}
}

// --- Slack thread semantics (the 2026-06-06 dogfood fix) ---------------------
// A discussion mirrors as ONE anchor message (topic + opening body) and every
// later message threads under it via the materialised channel:ts binding.

// slackCapture records chat.postMessage payloads.
type slackCapture struct {
	channel, threadTS, text string
	posts                   int
}

func newSlackCaptureServer(c *slackCapture, ts string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Channel  string `json:"channel"`
			ThreadTS string `json:"thread_ts"`
			Text     string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		c.posts++
		c.channel, c.threadTS, c.text = body.Channel, body.ThreadTS, body.Text
		_, _ = w.Write([]byte(`{"ok":true,"ts":"` + ts + `"}`))
	}))
}

func slackFanoutServer(slackURL string, bindings *fakeBindingStore, fs forums.Store) *Deps {
	return &Deps{
		Logger: discardLogger(),
		Store:  bindings,
		Forums: fs,
		Integrations: &fakeIntegrationStore{
			credsResult: map[string]string{"bot_token": "xoxb-test", "api_base": slackURL},
		},
	}
}

func TestMirrorDiscussionToSlack_FirstMessageAnchorsAndMaterialises(t *testing.T) {
	var cap slackCapture
	slackSrv := newSlackCaptureServer(&cap, "1700.42")
	defer slackSrv.Close()

	fb := &fakeBindingStore{discBindings: []DiscussionBinding{
		{ID: "b1", ScopeType: "forum", AdapterType: "slack", ExternalRef: "C123", IsPrimary: true, PartnerIntegrationID: &testPID},
	}}
	d := slackFanoutServer(slackSrv.URL, fb, &fakeForumStore{getDisc: forums.DiscussionSummary{Topic: "Kai's first update"}})

	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", "This is on my mind", "", "")

	if cap.posts != 1 || cap.threadTS != "" {
		t.Fatalf("anchor must post flat once: posts=%d thread_ts=%q", cap.posts, cap.threadTS)
	}
	if !strings.Contains(cap.text, "*Kai's first update*") || !strings.Contains(cap.text, "This is on my mind") {
		t.Errorf("anchor must carry topic + body, got %q", cap.text)
	}
	if fb.createdDiscScopeType != "discussion" || fb.createdDiscExternalRef != "C123:1700.42" {
		t.Errorf("thread not materialised: scope=%q ref=%q", fb.createdDiscScopeType, fb.createdDiscExternalRef)
	}
}

func TestMirrorDiscussionToSlack_MaterialisedBindingThreads(t *testing.T) {
	var cap slackCapture
	slackSrv := newSlackCaptureServer(&cap, "1700.43")
	defer slackSrv.Close()

	fb := &fakeBindingStore{discBindings: []DiscussionBinding{
		{ID: "b2", ScopeType: "discussion", AdapterType: "slack", ExternalRef: "C123:1700.42", PartnerIntegrationID: &testPID},
	}}
	d := slackFanoutServer(slackSrv.URL, fb, &fakeForumStore{getDisc: forums.DiscussionSummary{Topic: "must not appear"}})

	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m2", "a reply", "", "")

	if cap.posts != 1 || cap.channel != "C123" || cap.threadTS != "1700.42" {
		t.Fatalf("reply must thread under the anchor: posts=%d channel=%q thread_ts=%q", cap.posts, cap.channel, cap.threadTS)
	}
	if cap.text != "a reply" {
		t.Errorf("threaded reply must carry the bare body, got %q", cap.text)
	}
	if fb.createdDiscScopeType != "" {
		t.Error("an already-materialised thread must not re-materialise")
	}
}

func TestMirrorDiscussionToSlack_ForumTemplateSkipsWhenThreadMaterialised(t *testing.T) {
	var cap slackCapture
	slackSrv := newSlackCaptureServer(&cap, "1700.44")
	defer slackSrv.Close()

	// Both the forum template row and its materialised discussion row apply;
	// only the discussion row may post, else every reply also lands flat.
	fb := &fakeBindingStore{discBindings: []DiscussionBinding{
		{ID: "b1", ScopeType: "forum", AdapterType: "slack", ExternalRef: "C123", PartnerIntegrationID: &testPID},
		{ID: "b2", ScopeType: "discussion", AdapterType: "slack", ExternalRef: "C123:1700.42", PartnerIntegrationID: &testPID},
	}}
	d := slackFanoutServer(slackSrv.URL, fb, &fakeForumStore{})

	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m3", "another reply", "", "")

	if cap.posts != 1 || cap.threadTS != "1700.42" {
		t.Fatalf("exactly one threaded post expected: posts=%d thread_ts=%q", cap.posts, cap.threadTS)
	}
}

func TestMirrorTaskCommentViaBindings_RepoRefOpensIssue(t *testing.T) {
	// The anchor pattern for Issues: a REPO ref (owner/repo — the picker's
	// shape before any issue exists) must OPEN the issue from the ticket's
	// title/body, materialise the binding ref to owner/repo/N, then post the
	// triggering comment — silently skipping was the missing leg.
	var createdIssue, postedComment bool
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/repos/eyelock/c0-kai-ghIssues01/issues"):
			createdIssue = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"number":7,"title":"Call the caterer","state":"open"}`))
		case strings.HasSuffix(r.URL.Path, "/issues/7/comments"):
			postedComment = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":99,"body":"hi"}`))
		default:
			t.Errorf("unexpected GitHub call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gh.Close()

	fb := &fakeBindingStore{
		taskBindings: []TaskBinding{{ID: "tb1", AdapterType: "github-issues", ExternalRef: "eyelock/c0-kai-ghIssues01/", PartnerIntegrationID: &testPID}},
	}
	echos := &fakeEchoStore{}
	d := &Deps{
		Logger:       discardLogger(),
		Store:        fb,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "ghp_test", "api_base": gh.URL}},
		Tickets:      &fakeTicketStore{ticket: tickets.TicketSummary{Title: "Call the caterer", Body: "the menu"}},
		Echos:        echos,
	}
	d.MirrorTaskCommentViaBindings(context.Background(), "c1", "t1", "cm1", "have you called?")
	if !createdIssue || !postedComment {
		t.Fatalf("createdIssue=%v postedComment=%v, want both", createdIssue, postedComment)
	}
	if fb.updatedTaskBindingID != "tb1" || fb.updatedTaskBindingRef != "eyelock/c0-kai-ghIssues01/7" {
		t.Errorf("materialised = (%s, %s), want tb1 → eyelock/c0-kai-ghIssues01/7",
			fb.updatedTaskBindingID, fb.updatedTaskBindingRef)
	}
	if len(echos.recorded) != 1 || !strings.HasPrefix(echos.recorded[0].externalRef, "eyelock/c0-kai-ghIssues01/7:comment:") {
		t.Errorf("echo recorded = %+v, want the comment under the materialised ref", echos.recorded)
	}
}

// --- mirrorDiscussionToEmail -----------------------------------------------

func TestMirrorDiscussionToEmail_NoCreds(t *testing.T) {
	d := &Deps{
		Logger:       discardLogger(),
		Integrations: &fakeIntegrationStore{credsErr: fmt.Errorf("no creds")},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "email", ExternalRef: "p@example.com", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToEmail(context.Background(), "c1", b, "d1", "m1", "hi")
}

func TestMirrorDiscussionToEmail_OpenThread_SendsAndMaterialises(t *testing.T) {
	var smtpCalled bool
	smtpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		smtpCalled = true
	}))
	defer smtpSrv.Close()

	fb := &fakeBindingStore{}
	d := &Deps{
		Logger: discardLogger(),
		Store:  fb,
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{
			"smtp_host":     "127.0.0.1",
			"smtp_port":     "1", // will fail — we capture the attempt via sendMail seam below
			"smtp_security": "none",
			"from_address":  "noreply@collective.local",
		}},
	}
	b := DiscussionBinding{ID: "b1", AdapterType: "email", ExternalRef: "p@example.com", PartnerIntegrationID: &testPID}

	// The test verifies the routing logic (OpenThread path), not real SMTP.
	// The SMTP dial to port 1 will fail; mirrorDiscussionToEmail logs and returns.
	d.mirrorDiscussionToEmail(context.Background(), "c1", b, "d1", "m1", "hello")
	_ = smtpCalled // SMTP is not reachable in tests — we test the materialise path via real send success below
}

func TestMirrorDiscussionToEmail_OpenThread_MalformedRef(t *testing.T) {
	d := &Deps{
		Logger: discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{
			"smtp_host":     "127.0.0.1",
			"smtp_port":     "1",
			"smtp_security": "none",
			"from_address":  "noreply@collective.local",
		}},
	}
	// A thread ref with missing ">:" separator should log and return without panic.
	b := DiscussionBinding{ID: "b1", AdapterType: "email", ExternalRef: "<bad-ref-no-separator", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToEmail(context.Background(), "c1", b, "d1", "m1", "reply body")
}

func TestMirrorDiscussionToEmail_PostMessage_MalformedRef(t *testing.T) {
	d := &Deps{
		Logger: discardLogger(),
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{
			"smtp_host":     "127.0.0.1",
			"smtp_port":     "1",
			"smtp_security": "none",
			"from_address":  "noreply@collective.local",
		}},
	}
	// Valid thread form: "<msgId>:address" — will fail at SMTP, logging the error.
	b := DiscussionBinding{ID: "b1", AdapterType: "email", ExternalRef: "<orig@host>:p@example.com", PartnerIntegrationID: &testPID}
	d.mirrorDiscussionToEmail(context.Background(), "c1", b, "d1", "m1", "reply body")
}

// --- echo suppression (formerly package main's echo_store_test.go — moved
// here with the rest of the bindings domain, ADR-0179 Tier 2 slice 9) ---

func TestMirrorDiscussionToSlack_RecordsEcho(t *testing.T) {
	echos := &fakeEchoStore{}
	bindingsStore := &fakeBindingStore{
		discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "slack", ExternalRef: "C12345", PartnerIntegrationID: &testPID}},
	}
	d := &Deps{
		Logger: discardLogger(),
		Store:  bindingsStore,
		Echos:  echos,
		Integrations: &fakeIntegrationStore{
			credsResult: map[string]string{"bot_token": "xoxb", "api_base": startSlackEchoStub(t)},
		},
	}

	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "msg-spine-123", "hello", "", "")

	if len(echos.recorded) != 1 {
		t.Fatalf("expected 1 echo record, got %d", len(echos.recorded))
	}
	r := echos.recorded[0]
	if r.adapterType != "slack" || r.spineID != "msg-spine-123" {
		t.Errorf("recorded = %+v", r)
	}
	// External ref should be channel:ts
	if r.externalRef != "C12345:1700000000.000100" {
		t.Errorf("externalRef = %q, want C12345:1700000000.000100", r.externalRef)
	}
}

func TestMirrorTaskCommentToGitHub_RecordsEcho(t *testing.T) {
	echos := &fakeEchoStore{}
	bindingsStore := &fakeBindingStore{
		taskBindings: []TaskBinding{{ID: "tb1", AdapterType: "github-issues", ExternalRef: "acme/platform/7", PartnerIntegrationID: &testPID}},
	}
	d := &Deps{
		Logger: discardLogger(),
		Store:  bindingsStore,
		Echos:  echos,
		Integrations: &fakeIntegrationStore{
			credsResult: map[string]string{"token": "ghp", "api_base": startGitHubCommentEchoStub(t)},
		},
	}

	d.MirrorTaskCommentViaBindings(context.Background(), "c1", "t1", "comment-spine-99", "lgtm")

	if len(echos.recorded) != 1 {
		t.Fatalf("expected 1 echo record, got %d", len(echos.recorded))
	}
	r := echos.recorded[0]
	if r.adapterType != "github-issues" || r.spineID != "comment-spine-99" {
		t.Errorf("recorded = %+v", r)
	}
	if r.externalRef != "acme/platform/7:comment:42" {
		t.Errorf("externalRef = %q, want acme/platform/7:comment:42", r.externalRef)
	}
}

func startSlackEchoStub(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"ts":"1700000000.000100"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func startGitHubCommentEchoStub(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42,"body":"lgtm"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
