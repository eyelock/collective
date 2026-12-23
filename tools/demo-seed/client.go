package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

func loadScenario(path string) (*Scenario, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var sc Scenario
	if err := yaml.NewDecoder(f).Decode(&sc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &sc, nil
}

type httpClient struct {
	base  string
	token string
}

// bareListKey is where decodeBody stashes a bare-array response body (ADR-0139
// list endpoints, e.g. /v1/me/discussions, /v1/tickets) so callers can keep
// using asList(resp, "<naturalKey>") uniformly — it falls back to this key
// when the natural key isn't present. This is what makes get() work against
// both the old keyed-object list shape and the current bare-array standard
// without per-endpoint special-casing.
const bareListKey = "__bare_list__"

// get fetches path and, for ADR-0139 bare-array list responses, follows the
// rel="next" Link header to exhaustion (mirrors libs/svcclient.ListAll —
// duplicated here rather than imported, since tools/demo-seed is a standalone
// module outside go.work). Keyed-object responses (pre-ADR-0139 endpoints)
// are returned as-is; those don't paginate via Link headers.
func (c *httpClient) get(path string) (map[string]any, error) {
	var bareAcc []any
	merged := map[string]any{}
	next := path
	for next != "" {
		req, err := http.NewRequest(http.MethodGet, c.base+next, nil)
		if err != nil {
			return nil, err
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		link := resp.Header.Get("Link")
		m, err := decodeBody(resp)
		if err != nil {
			return nil, err
		}
		bare, isBare := m[bareListKey].([]any)
		if !isBare {
			// Keyed-object (pre-ADR-0139) response: no pagination-following.
			return m, nil
		}
		bareAcc = append(bareAcc, bare...)
		next = nextLinkPath(link)
	}
	merged[bareListKey] = bareAcc
	return merged, nil
}

// nextLinkPath extracts the rel="next" href from an RFC 8288 Link header
// (ADR-0139) and reduces it to a path+query suitable for another c.get() call.
func nextLinkPath(link string) string {
	for link != "" {
		lt := strings.IndexByte(link, '<')
		if lt < 0 {
			return ""
		}
		gt := strings.IndexByte(link[lt+1:], '>')
		if gt < 0 {
			return ""
		}
		href := link[lt+1 : lt+1+gt]
		rest := link[lt+1+gt+1:]
		params := rest
		if nx := strings.IndexByte(rest, '<'); nx >= 0 {
			params, link = rest[:nx], rest[nx:]
		} else {
			params, link = rest, ""
		}
		for _, p := range strings.Split(params, ";") {
			p = strings.TrimSpace(strings.Trim(strings.TrimSpace(p), ","))
			if p != `rel="next"` && p != "rel=next" {
				continue
			}
			if u, err := url.Parse(href); err == nil && u.Path != "" {
				if u.RawQuery != "" {
					return u.Path + "?" + u.RawQuery
				}
				return u.Path
			}
			return href
		}
	}
	return ""
}

func (c *httpClient) post(path string, body any) (map[string]any, int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequest(http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	m, decErr := decodeBody(resp)
	return m, resp.StatusCode, decErr
}

func (c *httpClient) put(path string, body any) (map[string]any, int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequest(http.MethodPut, c.base+path, bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	m, decErr := decodeBody(resp)
	return m, resp.StatusCode, decErr
}

func (c *httpClient) patch(path string, body any) (map[string]any, int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequest(http.MethodPatch, c.base+path, bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	m, decErr := decodeBody(resp)
	return m, resp.StatusCode, decErr
}

func (c *httpClient) delete(path string) (int, error) {
	req, err := http.NewRequest(http.MethodDelete, c.base+path, nil)
	if err != nil {
		return 0, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

func decodeBody(resp *http.Response) (map[string]any, error) {
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return map[string]any{}, nil
	}
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		// ADR-0139 bare-array list response — stash under bareListKey so
		// asList() can find it regardless of which "natural" key the caller
		// expects (e.g. "discussions", "tickets").
		var arr []any
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil, fmt.Errorf("decode array body (status %d): %w — body: %s", resp.StatusCode, err, b)
		}
		return map[string]any{bareListKey: arr}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("decode body (status %d): %w — body: %s", resp.StatusCode, err, b)
	}
	return m, nil
}

func acquireToken(keycloakURL, realm, username, password string) (string, error) {
	data := url.Values{
		"grant_type": {"password"},
		"client_id":  {"collective-platform"},
		"username":   {username},
		"password":   {password},
	}
	resp, err := http.PostForm(
		keycloakURL+"/realms/"+url.PathEscape(realm)+"/protocol/openid-connect/token",
		data,
	)
	if err != nil {
		return "", fmt.Errorf("keycloak token for %s: %w", username, err)
	}
	defer resp.Body.Close()
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return "", fmt.Errorf("keycloak decode for %s: %w", username, err)
	}
	tok, ok := m["access_token"].(string)
	if !ok || tok == "" {
		return "", fmt.Errorf("keycloak: no access_token for %s (error: %v)", username, m["error"])
	}
	return tok, nil
}

func strVal(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// intVal reads a JSON number field — decoded by encoding/json as float64.
func intVal(m map[string]any, key string) (int, bool) {
	v, ok := m[key].(float64)
	if !ok {
		return 0, false
	}
	return int(v), true
}

func parseAgentRef(ref string) (workspace, name string, err error) {
	parts := strings.SplitN(ref, "/", 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("agent ref %q: want workspace/name", ref)
	}
	return parts[0], parts[1], nil
}
