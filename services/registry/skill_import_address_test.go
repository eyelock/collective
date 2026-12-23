package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/eyelock/collective/libs/outbound"
)

// The registry must not connect to an internal address because a member typed
// one. The test server is on loopback, so any request it sees is a failure.
func loopbackServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	t.Setenv(outbound.AllowedHostsEnv, "")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &hits
}

func TestSkillImport_NeverReachesAnInternalAddress(t *testing.T) {
	url, hits := loopbackServer(t)
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleImportSkillFromGit(w, importRequest(t, `{"source_url":"`+url+`/repo.git"}`))
	if n := hits.Load(); n != 0 {
		t.Errorf("the registry sent %d request(s) to an internal address", n)
	}
	if w.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", w.Code)
	}
	t.Logf("answer to the member: %s", w.Body.String())
}

func TestSkillDriftCheck_NeverReachesAnInternalAddress(t *testing.T) {
	url, hits := loopbackServer(t)
	_, _ = gogitRefLister{}.ListRefs(context.Background(), url+"/repo.git")
	if n := hits.Load(); n != 0 {
		t.Errorf("the drift check sent %d request(s) to an internal address", n)
	}
}
