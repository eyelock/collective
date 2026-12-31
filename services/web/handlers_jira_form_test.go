package main

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The first half of the path from the web form to the Jira client: what the
// form posts to the gateway is testdata/jira_credential.json. The gateway's
// jira_form_test.go takes the same file on to the client.
func TestJiraForm_SendsTheSharedCredential(t *testing.T) {
	raw, err := os.ReadFile("testdata/jira_credential.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}

	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[
		{"id":"j-1","owner_scope":"partner","kind":"jira","enabled_spines":["tasks"],"display_name":"Acme Jira","config":{"site_url":"https://old.atlassian.invalid","account_email":"old@acme.example"},"creds_present":["account_email","site_url","token"]},
		{"id":"j-3","owner_scope":"partner","kind":"jira","enabled_spines":["tasks"],"display_name":"No email","creds_present":["site_url","token"]}
	]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, `{"kinds":[{"kind":"jira","label":"Jira","spines":["tasks"]}]}`)
	gw.on(http.MethodPost, "/v1/integrations", http.StatusCreated, `{"status":"ok","id":"j-2"}`)
	gw.on(http.MethodPatch, "/v1/integrations/j-1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, reg, gw, nil)

	page := httptest.NewRecorder()
	s.handleSpinesWorkspace(page, ctxReq(http.MethodGet, "/workspace/spines", "", map[string]string{"slug": "alice"}))
	inputs := regexp.MustCompile(`name="([a-z_]+)" autocomplete="off" placeholder="https://yoursite\.atlassian\.net" value="([^"]*)"`).
		FindAllStringSubmatch(page.Body.String(), -1)
	saved := map[string]bool{}
	for _, in := range inputs {
		saved[in[2]] = true
	}
	// One empty create input, and an edit input for each of the two credentials.
	if len(inputs) != 3 || !saved[""] || !saved["https://old.atlassian.invalid"] {
		t.Fatalf("want an empty create input and an edit input showing the saved site URL, got %q", inputs)
	}

	if !strings.Contains(page.Body.String(), `name="account_email" autocomplete="off" placeholder="you@example.com" value="old@acme.example"`) {
		t.Error("the edit form does not show the saved account email")
	}
	if got := strings.Count(page.Body.String(), "No account email: open Manage"); got != 1 {
		t.Errorf("%d credentials are told to add an email, want the one without", got)
	}

	for name, send := range map[string]struct {
		method, path string
		handler      http.HandlerFunc
		paths        map[string]string
	}{
		"add":  {http.MethodPost, "/v1/integrations", s.handleCredentialCreatePartner, map[string]string{"slug": "alice"}},
		"edit": {http.MethodPatch, "/v1/integrations/j-1", s.handleCredentialEditPartner, map[string]string{"id": "j-1"}},
	} {
		form := url.Values{"kind": {"jira"}, "display_name": {"Acme Jira"}, "token": {want["token"]}}
		form.Set(inputs[0][1], want["site_url"])
		form.Set("account_email", want["account_email"])
		send.handler(httptest.NewRecorder(), ctxReq(http.MethodPost, "/workspace/spines/credentials", form.Encode(), send.paths))

		c := gw.lastTo(send.method, send.path)
		if c == nil {
			t.Fatalf("%s: nothing sent to the gateway", name)
		}
		var sent struct {
			Credentials map[string]string `json:"credentials"`
		}
		if err := json.Unmarshal(c.body, &sent); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(sent.Credentials, want) {
			t.Errorf("%s: credentials = %v, want %v", name, sent.Credentials, want)
		}
	}
}
