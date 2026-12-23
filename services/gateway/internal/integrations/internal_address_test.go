package integrations

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/eyelock/collective/libs/outbound"
)

// countingListener accepts and drops connections, counting them.
func countingListener(t *testing.T) (port string, stop func() int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			_ = c.Close()
		}
	}()
	_, port, _ = net.SplitHostPort(ln.Addr().String())
	return port, func() int32 {
		_ = ln.Close()
		<-done
		return hits.Load()
	}
}

func TestTestIntegration_InternalAddressGetsTheFixedMessage(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	for name, tc := range map[string]struct {
		kind  string
		creds func(port string) map[string]string
	}{
		"slack": {"slack", func(p string) map[string]string {
			return map[string]string{"bot_token": "t", "api_base": "http://127.0.0.1:" + p}
		}},
		"github": {"github-issues", func(p string) map[string]string {
			return map[string]string{"token": "t", "org": "o", "api_base": "http://127.0.0.1:" + p}
		}},
		"jira": {"jira", func(p string) map[string]string {
			return map[string]string{"token": "t", "email": "a@example.com", "site_url": "http://127.0.0.1:" + p}
		}},
		"email starttls": {"email", func(p string) map[string]string {
			return map[string]string{"smtp_host": "127.0.0.1", "smtp_port": p, "smtp_security": "starttls"}
		}},
		"email tls": {"email", func(p string) map[string]string {
			return map[string]string{"smtp_host": "127.0.0.1", "smtp_port": p, "smtp_security": "tls"}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			port, stop := countingListener(t)
			store := &fakeStore{ownerAdapter: tc.kind, ownerPartner: vCaller, ownerFound: true, credsResult: tc.creds(port)}
			rec := httptest.NewRecorder()
			integrationDeps(store, false).HandleTestIntegration(rec, ctxReq(http.MethodPost, "/v1/integrations/{id}/test", "", vCaller, vSlug, map[string]string{"id": vUUID}))
			if n := stop(); n != 0 {
				t.Errorf("the internal server got %d connections", n)
			}
			var out struct {
				Status string `json:"status"`
				Detail string `json:"detail"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
			if out.Status != "error" || out.Detail != outbound.ErrRefused.Error() {
				t.Errorf("got %+v, want the fixed message", out)
			}
		})
	}
}

func TestSlackEnrich_NeverReachesAnInternalAddress(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	port, stop := countingListener(t)
	integrationDeps(&fakeStore{}, false).slackEnrich(context.Background(),
		map[string]string{"bot_token": "t", "api_base": "http://127.0.0.1:" + port})
	if n := stop(); n != 0 {
		t.Errorf("the internal server got %d connections", n)
	}
}
