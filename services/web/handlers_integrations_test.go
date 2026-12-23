package main

import (
	"net/http"
	"testing"
)

// ---- add/edit form credential collection ---------------------------------------

func TestCredsFromForm_HiddenTwinDoesNotShadow(t *testing.T) {
	// The add form renders token/org inputs per kind; hidden divs still
	// submit empties AHEAD of the visible div the user typed into (the
	// github-repo / jira save bug). First NON-EMPTY value must win.
	r := ctxReq(http.MethodPost, "/workspace/spines/credentials",
		"kind=github&display_name=x&token=&org=&token=ghp_real&org=acme", nil)
	if err := r.ParseForm(); err != nil {
		t.Fatal(err)
	}
	creds := credsFromForm(r)
	if creds["token"] != "ghp_real" {
		t.Errorf("token = %q — the hidden empty twin shadowed the typed value", creds["token"])
	}
	if creds["org"] != "acme" {
		t.Errorf("org = %q, want acme", creds["org"])
	}
}

// ---- owner-scope filtering (each page shows its scope of the one list) --------

func TestFilterByOwnerScope(t *testing.T) {
	rows := []map[string]any{
		{"id": "p1", "owner_scope": "partner"},
		{"id": "c1", "owner_scope": "collective"},
	}
	if got := filterByOwnerScope(rows, "partner"); len(got) != 1 || got[0]["id"] != "p1" {
		t.Errorf("partner filter = %v", got)
	}
	if got := filterByOwnerScope(rows, "collective"); len(got) != 1 || got[0]["id"] != "c1" {
		t.Errorf("collective filter = %v", got)
	}
}
