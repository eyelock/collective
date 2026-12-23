package bindings

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/eyelock/collective/libs/outbound"
)

func TestFanout_NeverReachesAnInternalAddress(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	deps := func(creds map[string]string) *Deps {
		return &Deps{Logger: discardLogger(), Store: &fakeBindingStore{}, Integrations: &fakeIntegrationStore{credsResult: creds}}
	}
	ctx := context.Background()
	slack := deps(map[string]string{"bot_token": "t", "api_base": srv.URL})
	gh := deps(map[string]string{"token": "t", "api_base": srv.URL})
	jira := deps(map[string]string{"token": "t", "email": "a@example.com", "site_url": srv.URL})
	disc := func(ref string) DiscussionBinding {
		return DiscussionBinding{ID: "b", ExternalRef: ref, PartnerIntegrationID: &testPID}
	}
	task := func(ref string) TaskBinding {
		return TaskBinding{ID: "b", ExternalRef: ref, PartnerIntegrationID: &testPID}
	}

	for name, call := range map[string]func(){
		"slack":              func() { slack.mirrorDiscussionToSlack(ctx, "c", disc("C1"), "d", "m", "hi", "", "") },
		"github discussions": func() { gh.mirrorDiscussionToGitHubDiscussions(ctx, "c", disc("o/r#cat"), "d", "m", "hi") },
		"github status":      func() { gh.mirrorTaskStatusToGitHub(ctx, "c", task("o/r/1"), "closed") },
		"github comment":     func() { gh.mirrorTaskCommentToGitHub(ctx, "c", task("o/r/1"), "t", "m", "hi") },
		"github close":       func() { gh.mirrorTaskCloseToGitHub(ctx, "c", task("o/r/1")) },
		"jira comment":       func() { jira.mirrorTaskCommentToJIRA(ctx, "c", task("PROJ-1"), "m", "hi") },
		"jira close":         func() { jira.mirrorTaskCloseToJIRA(ctx, "c", task("PROJ-1")) },
	} {
		t.Run(name, func(t *testing.T) {
			hits.Store(0)
			call()
			if n := hits.Load(); n != 0 {
				t.Errorf("the internal server got %d requests", n)
			}
		})
	}
}

func TestFanoutEmail_NeverReachesAnInternalAddress(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	for _, security := range []string{"none", "starttls", "tls"} {
		t.Run(security, func(t *testing.T) {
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
			_, port, _ := net.SplitHostPort(ln.Addr().String())
			d := &Deps{Logger: discardLogger(), Store: &fakeBindingStore{}, Integrations: &fakeIntegrationStore{credsResult: map[string]string{
				"smtp_host": "127.0.0.1", "smtp_port": port, "smtp_security": security, "from_address": "a@example.com",
			}}}
			d.mirrorDiscussionToEmail(context.Background(), "c",
				DiscussionBinding{ID: "b", ExternalRef: "b@example.com", PartnerIntegrationID: &testPID}, "d", "m", "hi")
			_ = ln.Close()
			<-done
			if n := hits.Load(); n != 0 {
				t.Errorf("the internal server got %d connections", n)
			}
		})
	}
}
