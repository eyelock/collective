package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// conciergeSettingsView mirrors the registry's GET /v1/me/concierge-settings
// response (ADR-0167) — only the fields the improve-prompt handler needs.
type conciergeSettingsView struct {
	SystemPrompt string `json:"system_prompt"`
	Bio          string `json:"bio"`
}

// conciergeSettingsReader is the ADR-0167 seam for reading the caller's own
// Concierge settings — a fake in tests, *conciergeSettingsClient in prod.
type conciergeSettingsReader interface {
	Get(ctx context.Context, token string) (*conciergeSettingsView, error)
}

// conciergeSettingsClient forwards the caller's JWT to the registry's
// self-scoped /v1/me/concierge-settings endpoint — registry derives the
// caller from the token, so no partner id/collective query is needed
// (ADR-0031), matching registryClient.ResolveAccess's forwarding pattern.
type conciergeSettingsClient struct {
	baseURL string
	http    *http.Client
}

func (c *conciergeSettingsClient) Get(ctx context.Context, token string) (*conciergeSettingsView, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(c.baseURL, "/")+"/v1/me/concierge-settings", nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry concierge-settings %d: %s", resp.StatusCode, string(body))
	}
	var v conciergeSettingsView
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("registry concierge-settings decode: %w", err)
	}
	return &v, nil
}
