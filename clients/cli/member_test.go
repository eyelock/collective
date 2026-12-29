package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestCmdMemberHandles(t *testing.T) {
	status, body := http.StatusOK, `{"held":[{"identity_id":"h1","username":"lee","adapter":"github","address":"octo-lee","integration_name":"c0 github"}],
		"released":[{"adapter":"slack","address":"U0OLD","end_reason":"released","released_by":"ada","released_at":"2026-06-02T09:00:00Z"}]}`
	var asked string
	bundleTestSetup(t, func(w http.ResponseWriter, r *http.Request) {
		asked = r.Method + " " + r.URL.Path
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})

	if err := cmdMember([]string{"handles"}); err != nil || asked != "GET /v1/admin/external-identities" {
		t.Fatalf("handles: %v, asked %q", err, asked)
	}
	status, body = http.StatusForbidden, `{}`
	if err := cmdMember([]string{"handles"}); err == nil || !strings.Contains(err.Error(), "admin required") {
		t.Errorf("not an admin: %v", err)
	}

	status, body = http.StatusOK, `{"status":"ok"}`
	if err := cmdMember([]string{"release-handle", "h1"}); err != nil || asked != "POST /v1/admin/external-identities/h1/release" {
		t.Errorf("release: %v, asked %q", err, asked)
	}
	status, body = http.StatusConflict, `{"status":"error","reason":"this member is active: they remove the link themselves"}`
	if err := cmdMember([]string{"release-handle", "h1"}); err == nil || !strings.Contains(err.Error(), "they remove the link themselves") {
		t.Errorf("active member: %v", err)
	}
	if err := cmdMember([]string{"release-handle"}); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Errorf("no id: %v", err)
	}
}

type memberRequest struct{ method, path, body string }

// memberCLITestServer fakes the registry and the gateway, and records every
// request the command sends.
func memberCLITestServer(t *testing.T) *[]memberRequest {
	t.Helper()
	var got []memberRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, memberRequest{r.Method, r.URL.Path, string(body)})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"partner_id":"p-sam"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("GATEWAY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{"partner_id": "p-1"})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
	return &got
}

func TestCmdMemberDeactivate_SendsReason(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want map[string]string
	}{
		{"reason only", []string{"-reason", "misconduct"},
			map[string]string{"reason_category": "misconduct", "reason_note": ""}},
		{"reason and note", []string{"-reason", "other", "-note", "moved on in May"},
			map[string]string{"reason_category": "other", "reason_note": "moved on in May"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := memberCLITestServer(t)
			if err := cmdMember(append([]string{"deactivate", "sam"}, tc.args...)); err != nil {
				t.Fatalf("cmdMember: %v", err)
			}
			if len(*got) != 2 {
				t.Fatalf("requests = %+v, want a lookup then a deactivate", *got)
			}
			req := (*got)[1]
			if req.method != http.MethodPost || req.path != "/v1/admin/members/p-sam/deactivate" {
				t.Errorf("request = %s %s", req.method, req.path)
			}
			var body map[string]string
			if err := json.Unmarshal([]byte(req.body), &body); err != nil {
				t.Fatalf("body %q: %v", req.body, err)
			}
			if !reflect.DeepEqual(body, tc.want) {
				t.Errorf("body = %v, want %v", body, tc.want)
			}
		})
	}
}

// The values the web UI's Deactivate form offers are all accepted.
func TestCmdMemberDeactivate_AcceptsEveryReason(t *testing.T) {
	for _, reason := range []string{"voluntary_departure", "misconduct", "inactivity", "gdpr_request", "other"} {
		memberCLITestServer(t)
		if err := cmdMember([]string{"deactivate", "sam", "-reason", reason}); err != nil {
			t.Errorf("-reason %s: %v", reason, err)
		}
	}
}

func TestCmdMemberDeactivate_RefusedBeforeAnyRequest(t *testing.T) {
	cases := map[string][]string{
		"no reason":          {"sam"},
		"note but no reason": {"sam", "-note", "gone"},
		"unknown reason":     {"sam", "-reason", "bored"},
		"reason no value":    {"sam", "-reason"},
		"flags first":        {"-reason", "other", "sam"},
		"unquoted note":      {"sam", "-reason", "other", "-note", "moved", "on"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			got := memberCLITestServer(t)
			err := cmdMember(append([]string{"deactivate"}, args...))
			if err == nil {
				t.Fatal("expected an error")
			}
			if name != "unquoted note" && !strings.Contains(err.Error(), "voluntary_departure, misconduct, inactivity, gdpr_request, other") {
				t.Errorf("error does not list the reasons: %v", err)
			}
			if len(*got) != 0 {
				t.Errorf("requests sent: %+v", *got)
			}
		})
	}
}

func TestCmdMember_ReactivateAndRemoveSendNoBody(t *testing.T) {
	for sub, want := range map[string]memberRequest{
		"reactivate": {http.MethodPost, "/v1/admin/members/p-sam/reactivate", ""},
		"remove":     {http.MethodDelete, "/v1/admin/members/p-sam", ""},
	} {
		got := memberCLITestServer(t)
		if err := cmdMember([]string{sub, "sam"}); err != nil {
			t.Fatalf("%s: %v", sub, err)
		}
		if len(*got) != 2 || (*got)[1] != want {
			t.Errorf("%s requests = %+v, want last %+v", sub, *got, want)
		}
	}
}
