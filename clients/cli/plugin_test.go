package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// captureOutErr runs fn with os.Stdout and os.Stderr redirected to pipes and
// returns what each stream received — the CLI's machine-output-to-stdout,
// human-warning-to-stderr contract (ADR-0152) is asserted on the split.
func captureOutErr(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	origOut, origErr := os.Stdout, os.Stderr
	outR, outW, _ := os.Pipe()
	errR, errW, _ := os.Pipe()
	os.Stdout, os.Stderr = outW, errW
	var wg sync.WaitGroup
	var outBuf, errBuf strings.Builder
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&outBuf, outR) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&errBuf, errR) }()
	func() {
		defer func() {
			_ = outW.Close()
			_ = errW.Close()
			os.Stdout, os.Stderr = origOut, origErr
		}()
		fn()
	}()
	wg.Wait()
	return outBuf.String(), errBuf.String()
}

// importTestServerCapturing wires a fake registry+gateway whose handler records
// every path it saw, so import/reimport can assert both hops fired. Returns the
// recorded paths slice (append-only under a mutex).
func importTestServerCapturing(t *testing.T, response string) *[]string {
	t.Helper()
	var mu sync.Mutex
	paths := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*paths = append(*paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("GATEWAY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{
		"partner_id":         "p-1",
		"collective_id":      "c0",
		"preferred_username": "alice",
	})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
	return paths
}

// pluginTestServer wires up a fake registry that answers every request with a
// canned JSON success body, sets REGISTRY_URL and COLLECTIVE_CONFIG_DIR, and
// saves a JWT so the cmdPlugin* functions can run end-to-end without a live stack.
func pluginTestServer(t *testing.T, response string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	// import/reimport are two-hop (registry then gateway) — point both at the
	// same fake so the security-scan follow-up lands somewhere too.
	t.Setenv("GATEWAY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{
		"partner_id":         "p-1",
		"collective_id":      "c0",
		"preferred_username": "alice",
	})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
}

// --- cmdPlugin dispatch -------------------------------------------------------

func TestCmdPluginDispatch_MissingSubcommand(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin(nil); err == nil {
		t.Error("expected error for missing subcommand")
	}
}

func TestCmdPluginDispatch_UnknownSubcommand(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"frobnicate"}); err == nil {
		t.Error("expected error for unknown subcommand")
	}
}

// --- cmdPluginCreate ----------------------------------------------------------

func TestCmdPluginCreate_HappyPath(t *testing.T) {
	pluginTestServer(t, `{"id":"pl-1","name":"my-plugin","description":"","version":"0.1.0"}`)
	if err := cmdPlugin([]string{"create", "-name", "my-plugin"}); err != nil {
		t.Errorf("cmdPlugin create: %v", err)
	}
}

func TestCmdPluginCreate_AllFlags(t *testing.T) {
	pluginTestServer(t, `{"id":"pl-1","name":"p","description":"d","version":"1.2.0"}`)
	if err := cmdPlugin([]string{
		"create", "-name", "p", "-description", "d", "-version", "1.2.0",
	}); err != nil {
		t.Errorf("cmdPlugin create: %v", err)
	}
}

func TestCmdPluginCreate_MissingName_ReturnsError(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"create"}); err == nil {
		t.Error("expected error when -name omitted")
	}
}

func TestCmdPluginCreate_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdPlugin([]string{"create", "-name", "p"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

// --- cmdPluginList ------------------------------------------------------------

func TestCmdPluginList_HappyPath(t *testing.T) {
	pluginTestServer(t, `{"plugins":[{"id":"pl-1","name":"my-plugin","description":"","version":"0.1.0"}]}`)
	if err := cmdPlugin([]string{"list"}); err != nil {
		t.Errorf("cmdPlugin list: %v", err)
	}
}

func TestCmdPluginList_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdPlugin([]string{"list"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

// --- cmdPluginSkill dispatch --------------------------------------------------

func TestCmdPluginSkillDispatch_MissingSubcommand(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"skill"}); err == nil {
		t.Error("expected error for missing skill subcommand")
	}
}

func TestCmdPluginSkillDispatch_UnknownSubcommand(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"skill", "frobnicate"}); err == nil {
		t.Error("expected error for unknown skill subcommand")
	}
}

// --- cmdPluginSkillCreate -----------------------------------------------------

func TestCmdPluginSkillCreate_HappyPath(t *testing.T) {
	pluginTestServer(t, `{"id":"sk-1","name":"my-skill","frontmatter":{}}`)

	// Write a temporary body file.
	dir := t.TempDir()
	bodyFile := filepath.Join(dir, "skill.md")
	if err := os.WriteFile(bodyFile, []byte("# skill body"), 0o600); err != nil {
		t.Fatalf("write body file: %v", err)
	}

	if err := cmdPlugin([]string{
		"skill", "create",
		"-plugin", "pl-1",
		"-name", "my-skill",
		"-body-file", bodyFile,
	}); err != nil {
		t.Errorf("cmdPlugin skill create: %v", err)
	}
}

func TestCmdPluginSkillCreate_WithFrontmatter(t *testing.T) {
	pluginTestServer(t, `{"id":"sk-1","name":"s","frontmatter":{"description":"d"}}`)

	dir := t.TempDir()
	bodyFile := filepath.Join(dir, "skill.md")
	os.WriteFile(bodyFile, []byte("body"), 0o600) //nolint

	if err := cmdPlugin([]string{
		"skill", "create",
		"-plugin", "pl-1",
		"-name", "s",
		"-body-file", bodyFile,
		"-frontmatter", `{"description":"d"}`,
	}); err != nil {
		t.Errorf("cmdPlugin skill create: %v", err)
	}
}

func TestCmdPluginSkillCreate_MissingPlugin(t *testing.T) {
	pluginTestServer(t, `{}`)
	dir := t.TempDir()
	bodyFile := filepath.Join(dir, "skill.md")
	os.WriteFile(bodyFile, []byte("body"), 0o600) //nolint
	if err := cmdPlugin([]string{"skill", "create", "-name", "s", "-body-file", bodyFile}); err == nil {
		t.Error("expected error when -plugin omitted")
	}
}

func TestCmdPluginSkillCreate_MissingName(t *testing.T) {
	pluginTestServer(t, `{}`)
	dir := t.TempDir()
	bodyFile := filepath.Join(dir, "skill.md")
	os.WriteFile(bodyFile, []byte("body"), 0o600) //nolint
	if err := cmdPlugin([]string{"skill", "create", "-plugin", "pl-1", "-body-file", bodyFile}); err == nil {
		t.Error("expected error when -name omitted")
	}
}

func TestCmdPluginSkillCreate_MissingBodyFile(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"skill", "create", "-plugin", "pl-1", "-name", "s"}); err == nil {
		t.Error("expected error when -body-file omitted")
	}
}

func TestCmdPluginSkillCreate_BodyFileNotFound(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{
		"skill", "create",
		"-plugin", "pl-1",
		"-name", "s",
		"-body-file", "/nonexistent/path/skill.md",
	}); err == nil {
		t.Error("expected error for missing body file")
	}
}

func TestCmdPluginSkillCreate_InvalidFrontmatterJSON(t *testing.T) {
	pluginTestServer(t, `{}`)
	dir := t.TempDir()
	bodyFile := filepath.Join(dir, "skill.md")
	os.WriteFile(bodyFile, []byte("body"), 0o600) //nolint
	if err := cmdPlugin([]string{
		"skill", "create",
		"-plugin", "pl-1", "-name", "s",
		"-body-file", bodyFile,
		"-frontmatter", `{bad`,
	}); err == nil {
		t.Error("expected error for invalid frontmatter JSON")
	}
}

func TestCmdPluginSkillCreate_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	dir := t.TempDir()
	bodyFile := filepath.Join(dir, "skill.md")
	os.WriteFile(bodyFile, []byte("body"), 0o600) //nolint
	if err := cmdPlugin([]string{
		"skill", "create",
		"-plugin", "pl-1", "-name", "s", "-body-file", bodyFile,
	}); err == nil {
		t.Error("expected error when not logged in")
	}
}

// --- cmdPluginSkillList -------------------------------------------------------

func TestCmdPluginSkillList_HappyPath(t *testing.T) {
	pluginTestServer(t, `{"skills":[{"id":"sk-1","name":"my-skill","frontmatter":{}}]}`)
	if err := cmdPlugin([]string{"skill", "list", "-plugin", "pl-1"}); err != nil {
		t.Errorf("cmdPlugin skill list: %v", err)
	}
}

func TestCmdPluginSkillList_MissingPlugin(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"skill", "list"}); err == nil {
		t.Error("expected error when -plugin omitted")
	}
}

func TestCmdPluginSkillList_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdPlugin([]string{"skill", "list", "-plugin", "pl-1"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

// --- cmdPluginSkillAttach -----------------------------------------------------

func TestCmdPluginSkillAttach_HappyPath(t *testing.T) {
	pluginTestServer(t, `{"status":"ok"}`)
	if err := cmdPlugin([]string{"skill", "attach", "-agent", "ag-1", "-skill", "sk-1"}); err != nil {
		t.Errorf("cmdPlugin skill attach: %v", err)
	}
}

func TestCmdPluginSkillAttach_MissingAgent(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"skill", "attach", "-skill", "sk-1"}); err == nil {
		t.Error("expected error when -agent omitted")
	}
}

func TestCmdPluginSkillAttach_MissingSkill(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"skill", "attach", "-agent", "ag-1"}); err == nil {
		t.Error("expected error when -skill omitted")
	}
}

func TestCmdPluginSkillAttach_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdPlugin([]string{"skill", "attach", "-agent", "ag-1", "-skill", "sk-1"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

// --- cmdPluginSkillDetach -----------------------------------------------------

func TestCmdPluginSkillDetach_HappyPath(t *testing.T) {
	pluginTestServer(t, `{"status":"ok"}`)
	if err := cmdPlugin([]string{"skill", "detach", "-agent", "ag-1", "-skill", "sk-1"}); err != nil {
		t.Errorf("cmdPlugin skill detach: %v", err)
	}
}

func TestCmdPluginSkillDetach_MissingAgent(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"skill", "detach", "-skill", "sk-1"}); err == nil {
		t.Error("expected error when -agent omitted")
	}
}

func TestCmdPluginSkillDetach_MissingSkill(t *testing.T) {
	pluginTestServer(t, `{}`)
	if err := cmdPlugin([]string{"skill", "detach", "-agent", "ag-1"}); err == nil {
		t.Error("expected error when -skill omitted")
	}
}

func TestCmdPluginSkillDetach_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdPlugin([]string{"skill", "detach", "-agent", "ag-1", "-skill", "sk-1"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

// --- cmdPluginSkillImport (ADR-0152) -----------------------------------------

func TestCmdPluginSkillImport_HappyPath_StdoutJSON_StderrWarning(t *testing.T) {
	paths := importTestServerCapturing(t, `{"id":"sk-1","name":"import-canary","import_status":"scanning","resolved_commit":"abc123"}`)
	var runErr error
	stdout, stderr := captureOutErr(t, func() {
		runErr = cmdPlugin([]string{"skill", "import", "-url", "https://example.com/skills.git", "-workspace", "kai"})
	})
	if runErr != nil {
		t.Fatalf("import: %v", runErr)
	}
	// Machine JSON on stdout — must be parseable (this is the CI-breaking bug
	// the stderr split fixes): stdout carries the id, not the warning.
	if !strings.Contains(stdout, `"id"`) || !strings.Contains(stdout, "sk-1") {
		t.Errorf("stdout should carry the JSON id, got: %q", stdout)
	}
	if strings.Contains(stdout, "NOT monitored") {
		t.Errorf("the human warning must NOT be on stdout (breaks JSON parsing): %q", stdout)
	}
	// Human warning on stderr.
	if !strings.Contains(stderr, "NOT monitored for upstream changes") {
		t.Errorf("stderr should carry the no-monitoring warning, got: %q", stderr)
	}
	// Both hops fired: the registry import + the gateway scan follow-up.
	joined := strings.Join(*paths, " | ")
	if !strings.Contains(joined, "POST /v1/workspaces/kai/skills/import") {
		t.Errorf("registry import hop missing: %v", *paths)
	}
	if !strings.Contains(joined, "POST /v1/skills/sk-1/security/runs") {
		t.Errorf("gateway security-scan hop missing: %v", *paths)
	}
}

func TestCmdPluginSkillImport_AllFlags(t *testing.T) {
	importTestServerCapturing(t, `{"id":"sk-9","import_status":"scanning"}`)
	_, _ = captureOutErr(t, func() {
		if err := cmdPlugin([]string{
			"skill", "import",
			"-url", "https://git.example.com/r.git",
			"-ref", "v1.2.0",
			"-path", "skills/nested",
			"-workspace", "kai",
		}); err != nil {
			t.Errorf("import all-flags: %v", err)
		}
	})
}

func TestCmdPluginSkillImport_MissingURL(t *testing.T) {
	importTestServerCapturing(t, `{}`)
	if err := cmdPlugin([]string{"skill", "import", "-workspace", "kai"}); err == nil {
		t.Error("expected error when -url omitted")
	}
}

func TestCmdPluginSkillImport_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdPlugin([]string{"skill", "import", "-url", "https://example.com/r.git", "-workspace", "kai"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

func TestCmdPluginSkillImport_RegistryError(t *testing.T) {
	// A 400 from the registry import → doAndPrintCapturingID returns an error.
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","reason":"no SKILL.md at path"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("GATEWAY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	_ = saveToken(makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0", "preferred_username": "alice"}))
	var runErr error
	_, _ = captureOutErr(t, func() {
		runErr = cmdPlugin([]string{"skill", "import", "-url", "https://example.com/r.git", "-workspace", "kai"})
	})
	if runErr == nil {
		t.Error("expected error on a 400 import response")
	}
}

// --- cmdPluginSkillReimport (ADR-0152 honesty amendment) ---------------------

func TestCmdPluginSkillReimport_HappyPath_StdoutJSON_StderrWarning(t *testing.T) {
	paths := importTestServerCapturing(t, `{"id":"sk-1","import_status":"scanning","resolved_commit":"def456"}`)
	var runErr error
	stdout, stderr := captureOutErr(t, func() {
		runErr = cmdPlugin([]string{"skill", "reimport", "-skill", "sk-1", "-workspace", "kai"})
	})
	if runErr != nil {
		t.Fatalf("reimport: %v", runErr)
	}
	if !strings.Contains(stdout, "scanning") || strings.Contains(stdout, "overwritten") {
		t.Errorf("stdout should be the JSON body only, got: %q", stdout)
	}
	if !strings.Contains(stderr, "overwritten with the new fetch") {
		t.Errorf("stderr should carry the re-import warning, got: %q", stderr)
	}
	joined := strings.Join(*paths, " | ")
	if !strings.Contains(joined, "POST /v1/workspaces/kai/skills/sk-1/reimport") {
		t.Errorf("registry reimport hop missing: %v", *paths)
	}
	if !strings.Contains(joined, "POST /v1/skills/sk-1/security/runs") {
		t.Errorf("gateway re-scan hop missing: %v", *paths)
	}
}

func TestCmdPluginSkillReimport_Promoted_SkipsSecurityScan(t *testing.T) {
	paths := importTestServerCapturing(t, `{"id":"sk-1","import_status":"active","promoted":true}`)
	var runErr error
	stdout, stderr := captureOutErr(t, func() {
		runErr = cmdPlugin([]string{"skill", "reimport", "-skill", "sk-1", "-workspace", "kai"})
	})
	if runErr != nil {
		t.Fatalf("reimport: %v", runErr)
	}
	if !strings.Contains(stdout, `"active"`) {
		t.Errorf("stdout should be the JSON body only, got: %q", stdout)
	}
	if !strings.Contains(stderr, "already scanned clean; it is now a draft") {
		t.Errorf("stderr should carry the promotion note, got: %q", stderr)
	}
	if strings.Contains(stderr, "overwritten with the new fetch") {
		t.Errorf("promoted reimport should not carry the overwrite warning, got: %q", stderr)
	}
	joined := strings.Join(*paths, " | ")
	if strings.Contains(joined, "POST /v1/skills/sk-1/security/runs") {
		t.Errorf("promoted reimport must not fire a redundant security scan: %v", *paths)
	}
}

func TestCmdPluginSkillReimport_WithRefOverride(t *testing.T) {
	importTestServerCapturing(t, `{"id":"sk-1","import_status":"scanning"}`)
	_, _ = captureOutErr(t, func() {
		if err := cmdPlugin([]string{"skill", "reimport", "-skill", "sk-1", "-ref", "main", "-workspace", "kai"}); err != nil {
			t.Errorf("reimport -ref: %v", err)
		}
	})
}

func TestCmdPluginSkillReimport_MissingSkill(t *testing.T) {
	importTestServerCapturing(t, `{}`)
	if err := cmdPlugin([]string{"skill", "reimport", "-workspace", "kai"}); err == nil {
		t.Error("expected error when -skill omitted")
	}
}

func TestCmdPluginSkillReimport_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdPlugin([]string{"skill", "reimport", "-skill", "sk-1", "-workspace", "kai"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

func TestCmdPluginSkillReimport_RegistryError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","reason":"not imported from git"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("GATEWAY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	_ = saveToken(makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0", "preferred_username": "alice"}))
	var runErr error
	_, _ = captureOutErr(t, func() {
		runErr = cmdPlugin([]string{"skill", "reimport", "-skill", "sk-1", "-workspace", "kai"})
	})
	if runErr == nil {
		t.Error("expected error on a 400 reimport response")
	}
}

// --- cmdPluginSkillCheckUpdate (ADR-0181 §Slice 1) ---------------------------

func TestCmdPluginSkillCheckUpdate_HappyPath(t *testing.T) {
	paths := importTestServerCapturing(t, `{"status":"checked","monitored":true,"drift_available":false}`)
	stdout, _ := captureOutErr(t, func() {
		if err := cmdPlugin([]string{"skill", "check-update", "-skill", "sk-1", "-workspace", "kai"}); err != nil {
			t.Errorf("check-update: %v", err)
		}
	})
	if !strings.Contains(stdout, `"checked"`) {
		t.Errorf("stdout should be the JSON body, got: %q", stdout)
	}
	joined := strings.Join(*paths, " | ")
	if !strings.Contains(joined, "POST /v1/workspaces/kai/skills/sk-1/check-update") {
		t.Errorf("check-update hop missing: %v", *paths)
	}
}

func TestCmdPluginSkillCheckUpdate_MissingSkill(t *testing.T) {
	importTestServerCapturing(t, `{}`)
	if err := cmdPlugin([]string{"skill", "check-update", "-workspace", "kai"}); err == nil {
		t.Error("expected error when -skill omitted")
	}
}

func TestCmdPluginSkillCheckUpdate_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdPlugin([]string{"skill", "check-update", "-skill", "sk-1", "-workspace", "kai"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

func TestCmdPluginSkillCheckUpdate_RegistryError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","reason":"this skill was not imported from git"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	_ = saveToken(makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0", "preferred_username": "alice"}))
	var runErr error
	_, _ = captureOutErr(t, func() {
		runErr = cmdPlugin([]string{"skill", "check-update", "-skill", "sk-1", "-workspace", "kai"})
	})
	if runErr == nil {
		t.Error("expected error on a 400 check-update response")
	}
}

// --- kickSecurityScan best-effort posture ------------------------------------

func TestKickSecurityScan_EmptySkillID_NoOp(t *testing.T) {
	// No server needed: an empty id short-circuits before any HTTP call.
	if err := kickSecurityScan("tok", ""); err != nil {
		t.Errorf("empty skill id should be a silent no-op, got: %v", err)
	}
}

func TestKickSecurityScan_UnreachableGateway_IsBestEffort(t *testing.T) {
	// A gateway that can't be reached must NOT fail the command — the import/
	// reimport already succeeded; the scan can be retried from the editor.
	t.Setenv("GATEWAY_URL", "http://127.0.0.1:0")
	_, stderr := captureOutErr(t, func() {
		if err := kickSecurityScan("tok", "sk-1"); err != nil {
			t.Errorf("unreachable gateway must be best-effort, got: %v", err)
		}
	})
	if !strings.Contains(stderr, "could not start security scan") {
		t.Errorf("expected a stderr warning on unreachable gateway, got: %q", stderr)
	}
}

func TestKickSecurityScan_GatewayError_IsBestEffort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GATEWAY_URL", srv.URL)
	_, stderr := captureOutErr(t, func() {
		if err := kickSecurityScan("tok", "sk-1"); err != nil {
			t.Errorf("a gateway 5xx must be best-effort, got: %v", err)
		}
	})
	if !strings.Contains(stderr, "security scan trigger returned HTTP 503") {
		t.Errorf("expected a stderr warning on gateway 5xx, got: %q", stderr)
	}
}

// --- doAndPrintCapturingID -----------------------------------------------------

func TestDoAndPrintCapturingID_NonJSONBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`not json at all`))
	}))
	t.Cleanup(srv.Close)
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	var id string
	var err error
	stdout, _ := captureOutErr(t, func() { id, _, err = doAndPrintCapturingID(req) })
	if err != nil {
		t.Fatalf("non-json 2xx should not error: %v", err)
	}
	if id != "" {
		t.Errorf("no id in a non-JSON body, got %q", id)
	}
	if !strings.Contains(stdout, "not json") {
		t.Errorf("raw body should still print, got: %q", stdout)
	}
}

// --- versions / make-live (ADR-0186) ------------------------------------------

func TestCmdPluginSkillVersions(t *testing.T) {
	paths := importTestServerCapturing(t, `[{"id":"v2","seq":2,"is_live":true}]`)
	stdout, _ := captureOutErr(t, func() {
		if err := cmdPlugin([]string{"skill", "versions", "-skill", "sk-1"}); err != nil {
			t.Errorf("versions: %v", err)
		}
	})
	if !strings.Contains(stdout, `"is_live"`) || !strings.Contains(strings.Join(*paths, " | "), "GET /v1/skills/sk-1/versions") {
		t.Errorf("stdout %q, calls %v", stdout, *paths)
	}
	if err := cmdPlugin([]string{"skill", "versions"}); err == nil {
		t.Error("expected error when -skill omitted")
	}
}

func TestCmdPluginSkillMakeLive(t *testing.T) {
	paths := importTestServerCapturing(t, `{"live_version_id":"v1","live_seq":1,"changed":true}`)
	_, _ = captureOutErr(t, func() {
		if err := cmdPlugin([]string{"skill", "make-live", "-skill", "sk-1", "-version", "v1", "-reason", "regressed"}); err != nil {
			t.Errorf("make-live: %v", err)
		}
	})
	if !strings.Contains(strings.Join(*paths, " | "), "POST /v1/skills/sk-1/live") {
		t.Errorf("make-live hop missing: %v", *paths)
	}
	if err := cmdPlugin([]string{"skill", "make-live"}); err == nil {
		t.Error("expected error when -skill omitted")
	}
}

// ADR-0186 §7: an active skill's re-import is a draft — the note says live
// keeps serving, and the draft is still sent for a scan.
func TestCmdPluginSkillReimport_Draft(t *testing.T) {
	paths := importTestServerCapturing(t, `{"id":"sk-1","import_status":"active","draft":true,"draft_seq":4}`)
	var runErr error
	_, stderr := captureOutErr(t, func() {
		runErr = cmdPlugin([]string{"skill", "reimport", "-skill", "sk-1", "-workspace", "kai", "-replace-draft"})
	})
	if runErr != nil {
		t.Fatalf("reimport: %v", runErr)
	}
	if !strings.Contains(stderr, "is a draft") || strings.Contains(stderr, "overwritten") {
		t.Errorf("stderr should carry the draft note, got: %q", stderr)
	}
	if !strings.Contains(strings.Join(*paths, " | "), "POST /v1/skills/sk-1/security/runs") {
		t.Errorf("the draft must still be scanned: %v", *paths)
	}
}
