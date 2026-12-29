package bindings

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Collective posts no proof line for anyone, under any integration's account.
func TestMirrors_DoNotPostAProofLine(t *testing.T) {
	const line = "Collective link: member ann, code ABCDEFGH"
	var posted []string
	comments := 0 // added to the discussion
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posted = append(posted, r.Method+" "+r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "addDiscussionComment") {
			comments++
		}
		w.Header().Set("Content-Type", "application/json")
		// GraphQL answers 200; the REST calls create with 201.
		if r.URL.Path != "/graphql" {
			w.WriteHeader(http.StatusCreated)
		}
		_, _ = w.Write([]byte(`{"id":1,"data":{"repository":{"discussion":{"id":"D_1"}},"addDiscussionComment":{"comment":{"id":"DC_1"}}}}`))
	}))
	defer srv.Close()
	d := &Deps{
		Logger: discardLogger(),
		Store: &fakeBindingStore{
			taskBindings: []TaskBinding{
				{ID: "tb1", AdapterType: "github-issues", ExternalRef: "o/r/7", PartnerIntegrationID: &testPID},
				{ID: "tb2", AdapterType: "jira", ExternalRef: "PROJ-7", PartnerIntegrationID: &testPID},
			},
			discBindings: []DiscussionBinding{{ID: "db1", AdapterType: "github-discussions", ExternalRef: "o/r/3", PartnerIntegrationID: &testPID}},
		},
		Integrations: &fakeIntegrationStore{credsResult: map[string]string{"token": "t", "api_base": srv.URL, "site_url": srv.URL}},
	}
	d.MirrorTaskCommentViaBindings(context.Background(), "c1", "t1", "cm1", line)
	if len(posted) != 0 {
		t.Errorf("task comment mirrors sent %v", posted)
	}
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m1", line, "", "")
	// The discussion is looked up; no comment is added to it.
	if len(posted) != 1 || comments != 0 {
		t.Errorf("discussion mirror sent %v, %d comments", posted, comments)
	}
	// An ordinary message gets that far and is added.
	d.MirrorDiscussionViaBindings(context.Background(), "c1", "d1", "m2", "Hello", "", "")
	if comments != 1 {
		t.Errorf("discussion mirror added %d comments, want the ordinary one", comments)
	}
}
