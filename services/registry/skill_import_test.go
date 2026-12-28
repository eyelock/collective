package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/eyelock/collective/libs/outbound"
)

// --- isFullSHA ----------------------------------------------------------------

func TestIsFullSHA(t *testing.T) {
	tests := []struct {
		name string
		ref  string
		want bool
	}{
		{"full 40-hex sha", strings.Repeat("a", 40), true},
		{"full 40-hex sha mixed digits", "0123456789abcdef0123456789abcdef01234567"[:40], true},
		{"branch name", "main", false},
		{"tag name", "v1.0.0", false},
		{"empty", "", false},
		{"39 chars", strings.Repeat("a", 39), false},
		{"41 chars", strings.Repeat("a", 41), false},
		{"40 chars but non-hex", strings.Repeat("g", 40), false},
		{"40 chars with uppercase hex", strings.Repeat("A", 40), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isFullSHA(tt.ref); got != tt.want {
				t.Errorf("isFullSHA(%q) = %v, want %v", tt.ref, got, tt.want)
			}
		})
	}
}

// --- local git repo fixture (loopback only — ADR-0152 test contract) ------------

// newLocalGitRepo creates a real git repo on disk with the given files
// committed on its default branch, returning an http URL served by
// serveGitRepo. When extraBranch is non-empty, a second branch is
// created at the same commit so branch-vs-default-ref paths can be exercised.
func newLocalGitRepo(t *testing.T, files map[string]string, extraBranch string) (url string, commit string) {
	t.Helper()
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatalf("PlainInit: %v", err)
	}
	w, err := repo.Worktree()
	if err != nil {
		t.Fatalf("Worktree: %v", err)
	}
	for path, content := range files {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if _, err := w.Add(path); err != nil {
			t.Fatalf("Add(%s): %v", path, err)
		}
	}
	sig := &object.Signature{Name: "test", Email: "test@example.com", When: time.Now()}
	hash, err := w.Commit("initial import fixture", &git.CommitOptions{Author: sig})
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if extraBranch != "" {
		ref := plumbing.NewHashReference(plumbing.NewBranchReferenceName(extraBranch), hash)
		if err := repo.Storer.SetReference(ref); err != nil {
			t.Fatalf("SetReference(%s): %v", extraBranch, err)
		}
	}
	return serveGitRepo(t, dir), hash.String()
}

// --- cloneRepo ------------------------------------------------------------

func TestCloneRepo_DefaultBranch(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{"SKILL.md": "---\nname: x\n---\nbody\n"}, "")
	repo, err := cloneRepo(context.Background(), url, "")
	if err != nil {
		t.Fatalf("cloneRepo: %v", err)
	}
	if _, err := repo.Head(); err != nil {
		t.Fatalf("Head: %v", err)
	}
}

func TestCloneRepo_NamedBranch(t *testing.T) {
	url, commit := newLocalGitRepo(t, map[string]string{"SKILL.md": "---\nname: x\n---\nbody\n"}, "feature")
	repo, err := cloneRepo(context.Background(), url, "feature")
	if err != nil {
		t.Fatalf("cloneRepo(feature): %v", err)
	}
	head, err := repo.Head()
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	if head.Hash().String() != commit {
		t.Fatalf("cloned branch HEAD = %s, want %s", head.Hash().String(), commit)
	}
}

func TestCloneRepo_FullSHA(t *testing.T) {
	url, commit := newLocalGitRepo(t, map[string]string{"SKILL.md": "---\nname: x\n---\nbody\n"}, "")
	repo, err := cloneRepo(context.Background(), url, commit)
	if err != nil {
		t.Fatalf("cloneRepo(sha): %v", err)
	}
	head, err := repo.Head()
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	if head.Hash().String() != commit {
		t.Fatalf("cloned sha HEAD = %s, want %s", head.Hash().String(), commit)
	}
}

func TestCloneRepo_BadURL(t *testing.T) {
	if _, err := cloneRepo(context.Background(), missingRepo(t), ""); err == nil {
		t.Fatal("expected error cloning nonexistent repo")
	}
}

// --- fetchExternalSkill -----------------------------------------------------

func TestFetchExternalSkill_Success(t *testing.T) {
	url, commit := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: property-law\ndescription: Property expertise\n---\n\nBody text.\n",
	}, "")
	got, err := fetchExternalSkill(context.Background(), url, "", "")
	if err != nil {
		t.Fatalf("fetchExternalSkill: %v", err)
	}
	if got.Name != "property-law" {
		t.Errorf("Name = %q, want property-law", got.Name)
	}
	if !strings.Contains(string(got.Body), "Body text.") {
		t.Errorf("Body = %q", got.Body)
	}
	var fm map[string]any
	if err := json.Unmarshal(got.Frontmatter, &fm); err != nil {
		t.Fatalf("Frontmatter not valid JSON: %v", err)
	}
	if fm["description"] != "Property expertise" {
		t.Errorf("Frontmatter description = %v", fm["description"])
	}
	if got.ResolvedCommit != commit {
		t.Errorf("ResolvedCommit = %q, want %q", got.ResolvedCommit, commit)
	}
}

func TestFetchExternalSkill_ReadsEvalsJSONWhenPresent(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{
		"SKILL.md":         "---\nname: property-law\n---\n\nBody.\n",
		"evals/evals.json": `{"evals":[{"id":1,"prompt":"x","assertions":["y"]}]}`,
	}, "")
	got, err := fetchExternalSkill(context.Background(), url, "", "")
	if err != nil {
		t.Fatalf("fetchExternalSkill: %v", err)
	}
	if len(got.EvalsJSON) == 0 {
		t.Fatal("want EvalsJSON populated when evals/evals.json exists in the repo")
	}
}

func TestFetchExternalSkill_EvalsJSONNilWhenAbsent(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: property-law\n---\n\nBody.\n",
	}, "")
	got, err := fetchExternalSkill(context.Background(), url, "", "")
	if err != nil {
		t.Fatalf("fetchExternalSkill: %v", err)
	}
	if got.EvalsJSON != nil {
		t.Errorf("want nil EvalsJSON when the repo ships none, got %q", got.EvalsJSON)
	}
}

func TestFetchExternalSkill_EvalsJSONRespectsSkillPath(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{
		"sub/SKILL.md":         "---\nname: property-law\n---\n\nBody.\n",
		"sub/evals/evals.json": `{"evals":[{"id":1,"prompt":"x","assertions":["y"]}]}`,
		"evals/evals.json":     `{"evals":[{"id":99,"prompt":"wrong one","assertions":["z"]}]}`,
	}, "")
	got, err := fetchExternalSkill(context.Background(), url, "", "sub")
	if err != nil {
		t.Fatalf("fetchExternalSkill: %v", err)
	}
	if !strings.Contains(string(got.EvalsJSON), `"id":1`) {
		t.Errorf("want the sub/ evals.json, got %s", got.EvalsJSON)
	}
}

func TestFetchExternalSkill_MissingSkillMDAtRoot(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{"README.md": "no skill here\n"}, "")
	if _, err := fetchExternalSkill(context.Background(), url, "", ""); err == nil {
		t.Fatal("expected error when SKILL.md is absent")
	}
}

func TestFetchExternalSkill_MissingSkillMDAtSkillPath(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: x\n---\nbody\n", // exists at root, not at skillPath
	}, "")
	if _, err := fetchExternalSkill(context.Background(), url, "", "sub/dir"); err == nil {
		t.Fatal("expected error when SKILL.md is absent at skillPath")
	}
}

func TestFetchExternalSkill_MissingFrontmatterFence(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{"SKILL.md": "just a body, no frontmatter\n"}, "")
	_, err := fetchExternalSkill(context.Background(), url, "", "")
	if err == nil || !strings.Contains(err.Error(), "frontmatter block") {
		t.Fatalf("err = %v, want frontmatter-block error", err)
	}
}

func TestFetchExternalSkill_InvalidYAML(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: [unclosed\n---\nbody\n",
	}, "")
	_, err := fetchExternalSkill(context.Background(), url, "", "")
	if err == nil || !strings.Contains(err.Error(), "not valid YAML") {
		t.Fatalf("err = %v, want YAML error", err)
	}
}

func TestFetchExternalSkill_SkillPathPrefix(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{
		"skills/nested/SKILL.md": "---\nname: nested-skill\ndescription: Nested\n---\n\nNested body.\n",
	}, "")
	got, err := fetchExternalSkill(context.Background(), url, "", "skills/nested")
	if err != nil {
		t.Fatalf("fetchExternalSkill(skillPath): %v", err)
	}
	if got.Name != "nested-skill" {
		t.Errorf("Name = %q, want nested-skill", got.Name)
	}
}

func TestFetchExternalSkill_SkillPathTrailingSlash(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{
		"skills/nested/SKILL.md": "---\nname: nested-skill\ndescription: Nested\n---\n\nBody.\n",
	}, "")
	got, err := fetchExternalSkill(context.Background(), url, "", "skills/nested/")
	if err != nil {
		t.Fatalf("fetchExternalSkill(trailing slash): %v", err)
	}
	if got.Name != "nested-skill" {
		t.Errorf("Name = %q, want nested-skill", got.Name)
	}
}

func TestFetchExternalSkill_BadURL(t *testing.T) {
	_, err := fetchExternalSkill(context.Background(), missingRepo(t), "", "")
	if err == nil || !strings.Contains(err.Error(), "could not fetch") {
		t.Fatalf("err = %v, want could-not-fetch error", err)
	}
}

// --- handleImportSkillFromGit ------------------------------------------------

func importRequest(t *testing.T, body string) *http.Request {
	t.Helper()
	r := pluginRequest(http.MethodPost, "/v1/workspaces/kai/skills/import", body)
	r.SetPathValue("slug", "kai")
	return r
}

func TestHandleImportSkillFromGit_MissingSourceURL(t *testing.T) {
	s := pluginServer(&fakePluginStore{})
	w := httptest.NewRecorder()
	s.handleImportSkillFromGit(w, importRequest(t, `{"source_url":""}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleImportSkillFromGit_FetchFailure(t *testing.T) {
	s := pluginServer(&fakePluginStore{})
	w := httptest.NewRecorder()
	body := `{"source_url":"` + missingRepo(t) + `"}`
	s.handleImportSkillFromGit(w, importRequest(t, body))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400 on fetch failure, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleImportSkillFromGit_ValidationFailure(t *testing.T) {
	// Missing description → skillspec rejects it (findings response, 400).
	url, _ := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: no-description\n---\n\nBody.\n",
	}, "")
	s := pluginServer(&fakePluginStore{})
	w := httptest.NewRecorder()
	body := `{"source_url":"` + url + `"}`
	s.handleImportSkillFromGit(w, importRequest(t, body))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400 on validation failure, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["findings"] == nil {
		t.Fatalf("expected findings in validation-failure response, got %s", w.Body.String())
	}
}

func TestHandleImportSkillFromGit_HappyPath(t *testing.T) {
	url, commit := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: property-law\ndescription: Property law expertise for conveyancing.\n---\n\nGuidance on conveyancing.\n",
	}, "")

	var scanningCalled, provenanceCalled bool
	var gotSourceURL, gotCommit string
	ps := &fakePluginStore{
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{ID: "sk-1", Name: name, Frontmatter: fm}, nil
		},
		markSkillScanningFn: func(_ context.Context, skillID string) error {
			scanningCalled = true
			if skillID != "sk-1" {
				t.Errorf("MarkSkillScanning called with %q, want sk-1", skillID)
			}
			return nil
		},
		recordExternalImportFn: func(_ context.Context, skillID, sourceURL, sourceRef, resolvedCommit, skillPath, importedBy string) error {
			provenanceCalled = true
			gotSourceURL = sourceURL
			gotCommit = resolvedCommit
			return nil
		},
	}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: validWsUUID(), agentWsID: validWsUUID()}
	})
	w := httptest.NewRecorder()
	body := `{"source_url":"` + url + `"}`
	s.handleImportSkillFromGit(w, importRequest(t, body))

	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", w.Code, w.Body.String())
	}
	if !scanningCalled {
		t.Error("expected MarkSkillScanning to be called")
	}
	if !provenanceCalled {
		t.Error("expected RecordExternalImport to be called")
	}
	if gotSourceURL != url {
		t.Errorf("RecordExternalImport sourceURL = %q, want %q", gotSourceURL, url)
	}
	if gotCommit != commit {
		t.Errorf("RecordExternalImport resolvedCommit = %q, want %q", gotCommit, commit)
	}

	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["import_status"] != "scanning" {
		t.Errorf("import_status = %v, want scanning", resp["import_status"])
	}
	if resp["id"] != "sk-1" {
		t.Errorf("id = %v, want sk-1", resp["id"])
	}
}

// --- handleReimportSkill (ADR-0152 honesty amendment) ------------------------

func activeImport(context.Context, string) (string, error) { return "active", nil }

func reimportRequest(t *testing.T, skillID, body string) *http.Request {
	t.Helper()
	r := pluginRequest(http.MethodPost, "/v1/workspaces/kai/skills/"+skillID+"/reimport", body)
	r.SetPathValue("slug", "kai")
	r.SetPathValue("id", skillID)
	return r
}

// reimportWS is the workspace the reimport tests' slug resolves to and, unless
// a test says otherwise, the one their skill lives in.
const reimportWS = testSkillWsID

func reimportServer(ps *fakePluginStore, override func(*server)) *server {
	if ps.getSkillWsForSkillFn == nil {
		ps.getSkillWsForSkillFn = func(context.Context, string) (string, error) { return reimportWS, nil }
	}
	return pluginServerWith(ps, override)
}

// A caller with skill:write in workspace A must not reach a skill of workspace
// B through A's URL: 404, and nothing of B's is read or written.
func TestHandleReimportSkill_SkillOfAnotherWorkspaceIs404(t *testing.T) {
	touched := false
	ps := &fakePluginStore{
		getSkillWsForSkillFn:   func(context.Context, string) (string, error) { return "ws-other", nil },
		getSkillImportStatusFn: func(context.Context, string) (string, error) { touched = true; return "active", nil },
		getExternalImportFn: func(context.Context, string) (externalImportRow, bool, error) {
			touched = true
			return externalImportRow{}, false, nil
		},
		tryPromoteShadowFn: func(context.Context, string) (string, json.RawMessage, bool, error) {
			touched = true
			return "", nil, false, nil
		},
	}
	s := reimportServer(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: reimportWS, agentWsID: reimportWS}
	})
	w := httptest.NewRecorder()
	s.handleReimportSkill(w, reimportRequest(t, "sk-b", `{"replace_draft":true}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404 for another workspace's skill, got %d: %s", w.Code, w.Body.String())
	}
	if touched {
		t.Error("the other workspace's skill was read or promoted before the 404")
	}
}

func TestHandleReimportSkill_NotAnImport(t *testing.T) {
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{}, false, nil
		},
	}
	s := reimportServer(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: reimportWS, agentWsID: reimportWS}
	})
	w := httptest.NewRecorder()
	s.handleReimportSkill(w, reimportRequest(t, "sk-1", ""))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for a non-imported skill, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "nothing to re-import") {
		t.Fatalf("expected the named reason, got %s", w.Body.String())
	}
}

func TestHandleReimportSkill_PromotesCleanShadowCandidateWithoutFetching(t *testing.T) {
	// A clean shadow candidate must be taken WITHOUT touching the network —
	// if fetchExternalSkill's underlying cloneRepo were reached, this test
	// would need a real git remote; sourceURL below is intentionally bogus
	// to prove the promotion path never gets there (ADR-0181 §Slice 3).
	promoteCalled := false
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{SkillID: "sk-1", SourceURL: "https://bogus.invalid/repo.git", SourceRef: "main", ResolvedCommit: "old-sha"}, true, nil
		},
		tryPromoteShadowFn: func(_ context.Context, skillID string) (string, json.RawMessage, bool, error) {
			promoteCalled = true
			if skillID != "sk-1" {
				t.Errorf("promote skillID = %q, want sk-1", skillID)
			}
			return "property-law", json.RawMessage(`{"name":"property-law"}`), true, nil
		},
		getSkillImportStatusFn: activeImport,
	}
	s := reimportServer(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: reimportWS, agentWsID: reimportWS}
		s.skillVersions = &fakeSkillVersionStore{}
	})
	w := httptest.NewRecorder()
	s.handleReimportSkill(w, reimportRequest(t, "sk-1", `{}`))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if !promoteCalled {
		t.Fatal("expected TryPromoteShadowCandidate to be attempted")
	}
	if !strings.Contains(w.Body.String(), `"promoted":true`) || !strings.Contains(w.Body.String(), `"draft":true`) {
		t.Errorf("response should confirm promotion into a draft: %s", w.Body.String())
	}
}

func TestHandleReimportSkill_FallsBackWhenNothingToPromote(t *testing.T) {
	url, commit := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: property-law\ndescription: Property law expertise for conveyancing.\n---\n\nUpdated guidance.\n",
	}, "")
	var draftActor, gotCommit string
	var touchedLive bool
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{SkillID: "sk-1", SourceURL: url, SourceRef: "", ResolvedCommit: "old-sha"}, true, nil
		},
		getSkillImportStatusFn: activeImport,
		tryPromoteShadowFn: func(_ context.Context, _ string) (string, json.RawMessage, bool, error) {
			return "", nil, false, nil // nothing eligible — no candidate, or not clean
		},
		getSkillWithBodyFn: func(_ context.Context, _ string) (skillRow, error) {
			return skillRow{ID: "sk-1", RuntimeMode: "native"}, nil
		},
		importSkillDraftFn: func(_ context.Context, _, name string, _ json.RawMessage, actorID string) (int, error) {
			draftActor = actorID
			return 4, nil
		},
		updateSkillLiveFn: func(_ context.Context, _, _ string, _ json.RawMessage, _, _ []byte, _, _ string) error {
			touchedLive = true
			return nil
		},
		markSkillScanningFn: func(_ context.Context, _ string) error {
			touchedLive = true
			return nil
		},
		recordExternalImportFn: func(_ context.Context, _, _, _, resolvedCommit, _, _ string) error {
			gotCommit = resolvedCommit
			return nil
		},
	}
	s := reimportServer(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: reimportWS, agentWsID: reimportWS}
		s.skillVersions = &fakeSkillVersionStore{}
	})
	w := httptest.NewRecorder()
	s.handleReimportSkill(w, reimportRequest(t, "sk-1", `{}`))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	// ADR-0186 §7: the upstream becomes a draft; live keeps serving and is not
	// re-quarantined.
	if draftActor != pluginTestCallerID || touchedLive {
		t.Errorf("draft by %q, live touched %v; want a draft by the caller and live left alone", draftActor, touchedLive)
	}
	if gotCommit != commit {
		t.Errorf("provenance commit = %q, want %q", gotCommit, commit)
	}
	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["draft"] != true || resp["draft_seq"] != float64(4) || resp["import_status"] != "active" {
		t.Errorf("response = %v; want draft v4 with the skill still active", resp)
	}
}

func TestHandleReimportSkill_RefusesToReplaceUnpublishedChanges(t *testing.T) {
	ps := &fakePluginStore{
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			// Bogus remote: the refusal must come before any fetch.
			return externalImportRow{SkillID: "sk-1", SourceURL: "https://bogus.invalid/repo.git"}, true, nil
		},
		getSkillImportStatusFn: activeImport,
		tryPromoteShadowFn: func(_ context.Context, _ string) (string, json.RawMessage, bool, error) {
			t.Error("promotion attempted over unpublished changes")
			return "", nil, false, nil
		},
	}
	vs := &fakeSkillVersionStore{state: skillVersionState{Unpublished: true}}
	s := reimportServer(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: reimportWS, agentWsID: reimportWS}
		s.skillVersions = vs
	})
	w := httptest.NewRecorder()
	s.handleReimportSkill(w, reimportRequest(t, "sk-1", `{}`))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "unpublished_changes") {
		t.Fatalf("want 409 unpublished_changes, got %d: %s", w.Code, w.Body.String())
	}

	// replace_draft goes ahead.
	promoted := false
	ps.tryPromoteShadowFn = func(_ context.Context, _ string) (string, json.RawMessage, bool, error) {
		promoted = true
		return "n", nil, true, nil
	}
	w = httptest.NewRecorder()
	s.handleReimportSkill(w, reimportRequest(t, "sk-1", `{"replace_draft":true}`))
	if w.Code != http.StatusOK || !promoted {
		t.Fatalf("replace_draft: want 200 and a promotion, got %d (promoted %v): %s", w.Code, promoted, w.Body.String())
	}
}

// A rejected import has no good live version to protect: re-import overwrites
// it and re-quarantines, as before drafts.
func TestHandleReimportSkill_RejectedSkillOverwritesAndRequarantines(t *testing.T) {
	url, commit := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: property-law\ndescription: Property law expertise for conveyancing.\n---\n\nUpdated guidance.\n",
	}, "")

	var updateCalled, scanningCalled, provenanceCalled bool
	var gotRef, gotCommit string
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{SkillID: "sk-1", SourceURL: url, SourceRef: "", ResolvedCommit: "old-sha", SkillPath: ""}, true, nil
		},
		getSkillImportStatusFn: func(context.Context, string) (string, error) { return "rejected", nil },
		getSkillWithBodyFn: func(_ context.Context, _ string) (skillRow, error) {
			return skillRow{ID: "sk-1", RuntimeMode: "native"}, nil
		},
		updateSkillLiveFn: func(_ context.Context, skillID, name string, _ json.RawMessage, _, _ []byte, actorID, reason string) error {
			updateCalled = true
			if skillID != "sk-1" {
				t.Errorf("UpdateSkillLive skillID = %q, want sk-1", skillID)
			}
			// Taking the upstream is a publish by the caller, logged as such.
			if actorID == "" || !strings.HasPrefix(reason, "re-import ") {
				t.Errorf("UpdateSkillLive actor %q reason %q, want the caller and a re-import reason", actorID, reason)
			}
			return nil
		},
		markSkillScanningFn: func(_ context.Context, skillID string) error {
			scanningCalled = true
			return nil
		},
		recordExternalImportFn: func(_ context.Context, _, sourceURL, sourceRef, resolvedCommit, _, _ string) error {
			provenanceCalled = true
			gotRef = sourceRef
			gotCommit = resolvedCommit
			return nil
		},
	}
	s := reimportServer(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: reimportWS, agentWsID: reimportWS}
	})
	w := httptest.NewRecorder()
	s.handleReimportSkill(w, reimportRequest(t, "sk-1", `{}`))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if !updateCalled {
		t.Error("expected UpdateSkill to be called")
	}
	if !scanningCalled {
		t.Error("expected MarkSkillScanning to be called (re-quarantine)")
	}
	if !provenanceCalled {
		t.Error("expected RecordExternalImport to be called")
	}
	if gotRef != "" {
		t.Errorf("sourceRef = %q, want empty (re-resolve recorded ref)", gotRef)
	}
	if gotCommit != commit {
		t.Errorf("resolvedCommit = %q, want %q", gotCommit, commit)
	}
}

func TestHandleReimportSkill_ValidationFailureLeavesContentUntouched(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: no-description\n---\n\nBody.\n",
	}, "")
	var updateCalled bool
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{SkillID: "sk-1", SourceURL: url}, true, nil
		},
		updateSkillLiveFn: func(_ context.Context, _, _ string, _ json.RawMessage, _, _ []byte, _, _ string) error {
			updateCalled = true
			return nil
		},
	}
	s := reimportServer(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: reimportWS, agentWsID: reimportWS}
	})
	w := httptest.NewRecorder()
	s.handleReimportSkill(w, reimportRequest(t, "sk-1", ""))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400 on validation failure, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["findings"] == nil {
		t.Fatalf("expected named findings in the rejection, got %s", w.Body.String())
	}
	if updateCalled {
		t.Error("a failed re-import must never touch the skill's stored content")
	}
}

// serveGitRepo serves the repository in dir over smart HTTP on loopback, and
// allows that host for the length of the test.
func serveGitRepo(t *testing.T, dir string) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is needed to serve fixtures: %v", err)
	}
	srv := httptest.NewServer(&cgi.Handler{
		Path: git,
		Args: []string{"http-backend"},
		Env:  []string{"GIT_PROJECT_ROOT=" + dir, "GIT_HTTP_EXPORT_ALL=1"},
	})
	t.Cleanup(srv.Close)
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	return srv.URL + "/.git"
}

// --- address rules ----------------------------------------------------------

func TestSkillImport_RefusesOtherAddressForms(t *testing.T) {
	// A real repository on disk, so a form that got through would succeed.
	dir := t.TempDir()
	if _, err := git.PlainInit(dir, false); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{
		"file://" + dir, dir, "./repo",
		"ssh://git@example.com/repo.git", "git://example.com/repo.git", "git@example.com:org/repo.git",
	} {
		w := httptest.NewRecorder()
		pluginServer(&fakePluginStore{}).handleImportSkillFromGit(w, importRequest(t, `{"source_url":"`+url+`"}`))
		assertRefused(t, url, w)
		if _, err := (gogitRefLister{}).ListRefs(context.Background(), url); !errors.Is(err, outbound.ErrRefused) {
			t.Errorf("ListRefs(%q) = %v, want ErrRefused", url, err)
		}
	}
}

// The member is told nothing about where a refused address leads, including
// when the refusal happens at connection time, inside go-git.
func TestSkillImport_RefusedAddressGetsTheFixedMessage(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	url, _ := loopbackServer(t)
	for _, ref := range []string{"", "main", strings.Repeat("a", 40)} {
		w := httptest.NewRecorder()
		pluginServer(&fakePluginStore{}).handleImportSkillFromGit(w, importRequest(t, `{"source_url":"`+url+`/repo.git","source_ref":"`+ref+`"}`))
		assertRefused(t, "ref "+ref, w)
	}
}

func assertRefused(t *testing.T, name string, w *httptest.ResponseRecorder) {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s: %v in %q", name, err, w.Body.String())
	}
	if w.Code != http.StatusBadRequest || body["reason"] != outbound.ErrRefused.Error() {
		t.Errorf("%s: %d %q, want 400 and the fixed message", name, w.Code, body["reason"])
	}
}

// missingRepo is a permitted address with no repository behind it.
func missingRepo(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	return srv.URL + "/no/such/repo"
}

func TestHandleCheckSkillUpdate_RefusedAddressGetsTheFixedMessage(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	url, hits := loopbackServer(t)
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{SkillID: "sk-1", SourceURL: url + "/repo.git", SourceRef: "main", ResolvedCommit: "old"}, true, nil
		},
	}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: testSkillWsID, agentWsID: testSkillWsID}
		s.driftLister = gogitRefLister{}
	})
	w := httptest.NewRecorder()
	s.handleCheckSkillUpdate(w, checkUpdateRequest(t, "sk-1"))
	assertRefused(t, "check-update", w)
	if n := hits.Load(); n != 0 {
		t.Errorf("the registry sent %d request(s) to an internal address", n)
	}
}
