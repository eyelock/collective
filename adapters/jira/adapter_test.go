package jira

import (
	"context"
	"testing"
)

// --- ParseThreadRef ----------------------------------------------------------

func TestParseThreadRef_OK(t *testing.T) {
	key, err := ParseThreadRef("PROJ-42")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if key != "PROJ-42" {
		t.Errorf("got %q, want PROJ-42", key)
	}
}

func TestParseThreadRef_Empty(t *testing.T) {
	_, err := ParseThreadRef("")
	if err == nil {
		t.Error("expected error for empty ref")
	}
}

func TestParseThreadRef_NoDash(t *testing.T) {
	_, err := ParseThreadRef("PROJ42")
	if err == nil {
		t.Error("expected error for ref without dash")
	}
}

// --- CommentMessageRef -------------------------------------------------------

func TestCommentMessageRef(t *testing.T) {
	ref := CommentMessageRef("99999")
	if ref != "99999" {
		t.Errorf("CommentMessageRef = %q, want 99999", ref)
	}
}

// --- token cache (unit-level, no HTTP) ---------------------------------------

func TestTokenCache_PATUsedDirectly(t *testing.T) {
	c := NewClient(map[string]string{
		"token":    "my-pat",
		"site_url": "https://test.atlassian.net",
	}, nil)

	tok, err := c.bearerToken(context.TODO()) // ctx unused on PAT path
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tok != "my-pat" {
		t.Errorf("token = %q, want my-pat", tok)
	}
}

func TestClientAvailable_WithPAT(t *testing.T) {
	c := NewClient(map[string]string{"token": "x", "site_url": "https://a.atlassian.net"}, nil)
	if !c.Available() {
		t.Error("expected Available() = true with PAT")
	}
}

func TestClientAvailable_MissingSiteURL(t *testing.T) {
	c := NewClient(map[string]string{"token": "x"}, nil)
	if c.Available() {
		t.Error("expected Available() = false without site_url")
	}
}

func TestClientAvailable_NoCredentials(t *testing.T) {
	c := NewClient(map[string]string{"site_url": "https://a.atlassian.net"}, nil)
	if c.Available() {
		t.Error("expected Available() = false without token or refresh_token")
	}
}

// --- adf helper --------------------------------------------------------------

func TestADF_StructureIsValid(t *testing.T) {
	doc := adf("hello")
	if doc["type"] != "doc" {
		t.Errorf("type = %v, want doc", doc["type"])
	}
	if doc["version"] != 1 {
		t.Errorf("version = %v, want 1", doc["version"])
	}
	content, ok := doc["content"].([]map[string]any)
	if !ok || len(content) == 0 {
		t.Error("expected non-empty content array")
	}
}
