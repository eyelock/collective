package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// usageCLITestServer points the CLI at a fake meter and an empty config
// directory. It returns the requests the meter received.
func usageCLITestServer(t *testing.T) *[]*http.Request {
	t.Helper()
	var got []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"rows":[{"calls":7}]}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("METER_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	return &got
}

func TestCmdUsage_SendsTokenAndPrintsResponse(t *testing.T) {
	got := usageCLITestServer(t)
	token := makeJWT(t, map[string]any{"preferred_username": "alice"})
	if err := saveToken(token); err != nil {
		t.Fatalf("saveToken: %v", err)
	}

	var err error
	stdout, _ := captureOutErr(t, func() { err = cmdUsage([]string{"-since", "2026-01-01"}) })
	if err != nil {
		t.Fatalf("cmdUsage: %v", err)
	}

	if len(*got) != 1 {
		t.Fatalf("meter received %d requests, want 1", len(*got))
	}
	req := (*got)[0]
	if auth := req.Header.Get("Authorization"); auth != "Bearer "+token {
		t.Errorf("Authorization = %q, want the saved token as a bearer", auth)
	}
	if req.URL.Path != "/v1/usage" || req.URL.RawQuery != "since=2026-01-01" {
		t.Errorf("request = %s?%s", req.URL.Path, req.URL.RawQuery)
	}
	if !strings.Contains(stdout, `"calls": 7`) {
		t.Errorf("stdout does not show the meter's usage: %q", stdout)
	}
}

func TestCmdUsage_RequiresToken(t *testing.T) {
	got := usageCLITestServer(t)
	err := cmdUsage(nil)
	if err == nil || !strings.Contains(err.Error(), "collective login") {
		t.Errorf("err = %v, want the sign-in message", err)
	}
	if len(*got) != 0 {
		t.Errorf("meter received %d requests, want none", len(*got))
	}
}
