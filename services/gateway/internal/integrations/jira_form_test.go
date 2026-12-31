package integrations

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	jiraadapter "github.com/eyelock/collective/adapters/jira"
)

// webJiraCredential is what the web form posts, as its own test holds it.
func webJiraCredential(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("../../../web/testdata/jira_credential.json")
	if err != nil {
		t.Fatal(err)
	}
	var creds map[string]string
	if err := json.Unmarshal(raw, &creds); err != nil {
		t.Fatal(err)
	}
	return creds
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// jiraCalls reports where the Jira client built from creds sends a request.
func jiraCalls(t *testing.T, creds map[string]string) string {
	t.Helper()
	called := ""
	client := jiraadapter.NewClient(creds, &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		called = r.URL.Scheme + "://" + r.URL.Host
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"values":[],"isLast":true}`))}, nil
	})})
	if !client.Available() {
		return ""
	}
	if _, _, err := client.ListProjects(context.Background(), 0, 1); err != nil {
		t.Fatal(err)
	}
	return called
}

func TestJiraWebForm_CreateReachesTheClient(t *testing.T) {
	sent := webJiraCredential(t)
	for name, creds := range map[string]map[string]string{
		"web form":       sent,
		"old field name": {"api_base": sent["site_url"], "token": sent["token"]},
	} {
		store := &fakeStore{createdID: uuid.NewString()}
		body, err := json.Marshal(map[string]any{
			"kind": "jira", "display_name": "Acme Jira", "workspace_id": uuid.NewString(), "credentials": creds,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		integrationDeps(store, false).HandleCreateIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations", string(body), vCaller, vSlug, nil))
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s: status = %d: %s", name, rec.Code, rec.Body.String())
		}
		saved := store.createdParams.Credentials
		if _, old := saved["api_base"]; old || saved["site_url"] != sent["site_url"] {
			t.Errorf("%s: saved %v, want the address as site_url only", name, saved)
		}
		if got := jiraCalls(t, saved); got != sent["site_url"] {
			t.Errorf("%s: the client calls %q, want %q", name, got, sent["site_url"])
		}
	}
}

func TestJiraWebForm_EditReachesTheClient(t *testing.T) {
	sent := webJiraCredential(t)
	for name, stored := range map[string]map[string]string{
		"no address yet":     {"token": "old"},
		"another site":       {"token": "old", "site_url": "https://old.atlassian.invalid"},
		"under the old name": {"token": "old", "api_base": "https://old.atlassian.invalid"},
	} {
		store, rec := patchCreds(t, "jira", stored, sent)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d: %s", name, rec.Code, rec.Body.String())
		}
		if got := jiraCalls(t, store.lastUpdateCreds); got != sent["site_url"] {
			t.Errorf("%s: the client calls %q, want %q", name, got, sent["site_url"])
		}
	}
}

// The account email is saved, shown to the edit form, changed by an edit, and
// signs the request; it names no server, so changing it needs no secret.
func TestJiraAccountEmail(t *testing.T) {
	sent := webJiraCredential(t)
	if got := nonSecretConfig(sent)["account_email"]; got != sent["account_email"] {
		t.Errorf("edit form shows %q, want %q", got, sent["account_email"])
	}
	signsAs := func(creds map[string]string) (user string) {
		client := jiraadapter.NewClient(creds, &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			user, _, _ = r.BasicAuth()
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		})})
		if _, _, err := client.ListProjects(context.Background(), 0, 1); err != nil {
			t.Fatal(err)
		}
		return user
	}
	store, rec := patchCreds(t, "jira", sent, map[string]string{"account_email": "new@acme.example"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := signsAs(store.lastUpdateCreds); got != "new@acme.example" {
		t.Errorf("after the edit the client signs as %q", got)
	}

	// A new address still needs the token, whether or not an email comes with it.
	store, rec = patchCreds(t, "jira", sent, map[string]string{
		"site_url": "https://other.atlassian.invalid", "account_email": "new@acme.example",
	})
	if rec.Code != http.StatusBadRequest || store.lastUpdateID != "" {
		t.Errorf("new address, no token: status = %d: %s", rec.Code, rec.Body.String())
	}
}

// A credential saved under the old name keeps working, and its address sent
// back as site_url by the edit form is not a new one.
func TestJiraOldFieldName(t *testing.T) {
	stored := map[string]string{"token": "t", "api_base": "https://acme.atlassian.invalid"}
	if got := jiraCalls(t, stored); got != stored["api_base"] {
		t.Errorf("the client calls %q, want %q", got, stored["api_base"])
	}
	if got := nonSecretConfig(withSiteURL("jira", stored))["site_url"]; got != stored["api_base"] {
		t.Errorf("edit form shows %q, want %q", got, stored["api_base"])
	}

	store, rec := patchCreds(t, "jira", stored, map[string]string{"site_url": stored["api_base"]})
	if rec.Code != http.StatusOK {
		t.Fatalf("same address, no token: status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := jiraCalls(t, store.lastUpdateCreds); got != stored["api_base"] {
		t.Errorf("after the edit the client calls %q, want %q", got, stored["api_base"])
	}

	store, rec = patchCreds(t, "jira", stored, map[string]string{"site_url": "https://other.atlassian.invalid"})
	if rec.Code != http.StatusBadRequest || store.lastUpdateID != "" ||
		!strings.Contains(rec.Body.String(), "changing site_url needs token entered again") {
		t.Errorf("new address, no token: status = %d: %s", rec.Code, rec.Body.String())
	}
}

// The old name is an alias for Jira only.
func TestCanonicalCreds_OtherKinds(t *testing.T) {
	for _, kind := range []string{"slack", "github"} {
		got := canonicalCreds(kind, map[string]string{"api_base": "https://a.invalid"})
		if len(got) != 1 || got["api_base"] == "" {
			t.Errorf("%s: %v, want it unchanged", kind, got)
		}
	}
}
