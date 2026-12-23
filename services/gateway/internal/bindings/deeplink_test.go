package bindings

import (
	"context"
	"testing"
)

func TestBindingDeepLink(t *testing.T) {
	cases := []struct {
		name, adapter, ref, wsURL, want string
	}{
		{"slack channel with workspace", "slack", "C12345", "https://acme.slack.com", "https://acme.slack.com/archives/C12345"},
		{"slack message with workspace", "slack", "C12345:1700000000.000100", "https://acme.slack.com/", "https://acme.slack.com/archives/C12345/p1700000000000100"},
		{"slack no workspace falls back", "slack", "C12345", "", "https://slack.com/app_redirect?channel=C12345"},
		{"github valid", "github-issues", "acme/platform/42", "", "https://github.com/acme/platform/issues/42"},
		{"github malformed", "github-issues", "acme/platform", "", ""},
		{"email", "email", "list@example.com", "", "mailto:list@example.com"},
		{"unknown adapter", "jira", "PROJ-1", "", ""},
		{"empty ref", "slack", "", "https://acme.slack.com", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := bindingDeepLink(c.adapter, c.ref, c.wsURL); got != c.want {
				t.Errorf("bindingDeepLink(%q,%q,%q) = %q, want %q", c.adapter, c.ref, c.wsURL, got, c.want)
			}
		})
	}
}

func TestSlackWorkspaceURL(t *testing.T) {
	// Nil store / nil instance id (handler unit-test shape) → empty, no panic.
	if got := (&Deps{}).slackWorkspaceURL(context.Background(), nil); got != "" {
		t.Errorf("nil store: got %q, want empty", got)
	}
	pid := "facade00-0000-0000-0000-000000000001"
	// The binding's own instance carries the workspace identity (ADR-0086).
	d := &Deps{Integrations: &fakeIntegrationStore{
		credsResult: map[string]string{"workspace_url": "https://acme.slack.com"},
	}}
	if got := d.slackWorkspaceURL(context.Background(), &pid); got != "https://acme.slack.com" {
		t.Errorf("configured: got %q", got)
	}
	// Instance without a captured identity → empty (app_redirect fallback).
	d2 := &Deps{Integrations: &fakeIntegrationStore{credsResult: map[string]string{}}}
	if got := d2.slackWorkspaceURL(context.Background(), &pid); got != "" {
		t.Errorf("no identity: got %q, want empty", got)
	}
}

func TestEnrichDiscussionDeepLinks(t *testing.T) {
	pid := "facade00-0000-0000-0000-000000000001"
	d := &Deps{Integrations: &fakeIntegrationStore{
		credsResult: map[string]string{"workspace_url": "https://acme.slack.com"},
	}}
	binds := []DiscussionBinding{
		{AdapterType: "slack", ExternalRef: "C1", PartnerIntegrationID: &pid},
		{AdapterType: "email", ExternalRef: "list@example.com"},
	}
	d.enrichDiscussionDeepLinks(context.Background(), "c1", binds)
	if binds[0].DeepLink != "https://acme.slack.com/archives/C1" {
		t.Errorf("slack deep link = %q", binds[0].DeepLink)
	}
	if binds[1].DeepLink != "mailto:list@example.com" {
		t.Errorf("email deep link = %q", binds[1].DeepLink)
	}
}

func TestEnrichTaskDeepLinks(t *testing.T) {
	d := &Deps{Integrations: &fakeIntegrationStore{}}
	binds := []TaskBinding{{AdapterType: "github-issues", ExternalRef: "acme/platform/7"}}
	d.enrichTaskDeepLinks(context.Background(), "c1", binds)
	if binds[0].DeepLink != "https://github.com/acme/platform/issues/7" {
		t.Errorf("github deep link = %q", binds[0].DeepLink)
	}
}
