package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentEvalArgs_Kind(t *testing.T) {
	if got := (AgentEvalArgs{}).Kind(); got != "agent_eval" {
		t.Fatalf("Kind() = %q, want agent_eval (the River job kind is persisted)", got)
	}
}

// validEvalsJSON is a real shipped fixture, so the loader tests track the
// actual schema rather than a hand-rolled approximation of it.
func validEvalsJSON(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", inRepoAgentEvalDir, "concierge.evals.json"))
	if err != nil {
		t.Fatalf("read shipped fixture: %v", err)
	}
	return raw
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiskAgentEvalFixtures_Load(t *testing.T) {
	valid := validEvalsJSON(t)

	t.Run("no repo root configured finds nothing", func(t *testing.T) {
		if _, _, ok := (diskAgentEvalFixtures{}).Load("concierge"); ok {
			t.Fatal("expected no fixture without a repo root")
		}
	})

	t.Run("plugin-seeded home wins", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, contentAgentEvalDir, "helper.evals.json"), valid)
		writeFile(t, filepath.Join(root, inRepoAgentEvalDir, "helper.evals.json"), valid)
		if _, home, ok := (diskAgentEvalFixtures{repoRoot: root}).Load("helper"); !ok || home != "plugin" {
			t.Fatalf("Load = (home %q, ok %v), want plugin, true", home, ok)
		}
	})

	t.Run("in-repo home is used when no plugin fixture exists", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, inRepoAgentEvalDir, "helper.evals.json"), valid)
		if _, home, ok := (diskAgentEvalFixtures{repoRoot: root}).Load("helper"); !ok || home != "in-repo" {
			t.Fatalf("Load = (home %q, ok %v), want in-repo, true", home, ok)
		}
	})

	t.Run("an invalid plugin fixture falls through to the in-repo one", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, contentAgentEvalDir, "helper.evals.json"), []byte(`{"not":"an evals doc"`))
		writeFile(t, filepath.Join(root, inRepoAgentEvalDir, "helper.evals.json"), valid)
		if _, home, ok := (diskAgentEvalFixtures{repoRoot: root}).Load("helper"); !ok || home != "in-repo" {
			t.Fatalf("Load = (home %q, ok %v), want in-repo, true", home, ok)
		}
	})

	t.Run("no fixture anywhere", func(t *testing.T) {
		if _, _, ok := (diskAgentEvalFixtures{repoRoot: t.TempDir()}).Load("helper"); ok {
			t.Fatal("expected no fixture")
		}
	})
}

func TestFindAgentEvalsRepoRoot(t *testing.T) {
	t.Run("the env override wins", func(t *testing.T) {
		t.Setenv("AGENT_EVALS_REPO_ROOT", "/explicit/root")
		if got := findAgentEvalsRepoRoot(); got != "/explicit/root" {
			t.Fatalf("got %q, want /explicit/root", got)
		}
	})

	t.Run("walks up to the directory holding go.work", func(t *testing.T) {
		t.Setenv("AGENT_EVALS_REPO_ROOT", "")
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(root, "go.work"), []byte("go 1.26.0\n"))
		deep := filepath.Join(root, "services", "gateway")
		if err := os.MkdirAll(deep, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(deep)
		if got := findAgentEvalsRepoRoot(); got != root {
			t.Fatalf("got %q, want %q", got, root)
		}
	})

	t.Run("no go.work anywhere above yields empty", func(t *testing.T) {
		t.Setenv("AGENT_EVALS_REPO_ROOT", "")
		t.Chdir(t.TempDir())
		if got := findAgentEvalsRepoRoot(); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
}

// The eval-run handlers reject malformed ids before any registry or store work.
func TestAgentEvalHandlers_RejectInvalidIDs(t *testing.T) {
	newServer := func() *server {
		return submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, &fakeAgentEvalStore{}, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
	}
	cases := []struct {
		name    string
		handler func(s *server) http.HandlerFunc
		method  string
		path    map[string]string
	}{
		{"submit: invalid agent id", func(s *server) http.HandlerFunc { return s.handleSubmitAgentEvalRun }, http.MethodPost, map[string]string{"id": "not-a-uuid"}},
		{"list: invalid agent id", func(s *server) http.HandlerFunc { return s.handleListAgentEvalRuns }, http.MethodGet, map[string]string{"id": "not-a-uuid"}},
		{"get: invalid run id", func(s *server) http.HandlerFunc { return s.handleGetAgentEvalRun }, http.MethodGet, map[string]string{"id": vUUID, "run_id": "not-a-uuid"}},
		{"get: invalid agent id", func(s *server) http.HandlerFunc { return s.handleGetAgentEvalRun }, http.MethodGet, map[string]string{"id": "not-a-uuid", "run_id": vUUID}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := ctxReq(c.method, "/v1/agents/x/evals/runs", "", vCaller, vSlug, c.path)
			c.handler(newServer())(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

// TestCheckAgentEvalsRepoRoot pins #530: a root that cannot serve fixtures is
// reported as a misconfiguration, not as a per-agent "no fixture".
func TestCheckAgentEvalsRepoRoot(t *testing.T) {
	if err := checkAgentEvalsRepoRoot(""); err == nil || !strings.Contains(err.Error(), "AGENT_EVALS_REPO_ROOT") {
		t.Errorf("empty root: got %v, want an error naming AGENT_EVALS_REPO_ROOT", err)
	}
	if err := checkAgentEvalsRepoRoot(t.TempDir()); err == nil || !strings.Contains(err.Error(), "has neither") {
		t.Errorf("root with no fixture home: got %v, want a 'has neither' error", err)
	}
	inRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(inRepo, inRepoAgentEvalDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkAgentEvalsRepoRoot(inRepo); err != nil {
		t.Errorf("in-repo home present: got %v, want nil", err)
	}
	noFixtures := t.TempDir()
	writeFile(t, filepath.Join(noFixtures, contentAgentEvalDir, "helper.md"), []byte("an agent with no evals"))
	if err := checkAgentEvalsRepoRoot(noFixtures); err == nil {
		t.Error("agents but no fixtures: got nil, want an error")
	}
	plugin := t.TempDir()
	writeFile(t, filepath.Join(plugin, contentAgentEvalDir, "helper.evals.json"), []byte(`{}`))
	if err := checkAgentEvalsRepoRoot(plugin); err != nil {
		t.Errorf("plugin home present: got %v, want nil", err)
	}
}

func TestHandleSubmitAgentEvalRun_MisconfiguredRootIs503(t *testing.T) {
	store := &fakeAgentEvalStore{evalMemberID: "member-1", memberFound: true}
	broken := diskAgentEvalFixtures{rootErr: errors.New(`agent-eval fixture root "/nope" has neither`)}
	s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, store, &fakeAgentEvalJobs{}, broken)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID})
	s.handleSubmitAgentEvalRun(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "has neither") || strings.Contains(rec.Body.String(), "author one") {
		t.Errorf("body should carry the root error, not the per-agent hint: %s", rec.Body.String())
	}
}
