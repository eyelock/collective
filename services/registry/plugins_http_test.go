package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skills"
)

// fakePluginStore implements pluginStore for handler tests.
type fakePluginStore struct {
	skillGradeErr error // non-nil → SkillGrade returns this error
	// Slice 11 (original CRUD)
	createPluginFn func(ctx context.Context, collectiveID, workspaceID, name, description, version string) (pluginRow, error)
	listPluginsFn  func(ctx context.Context, workspaceID string) ([]pluginRow, error)
	getPluginWsFn  func(ctx context.Context, pluginID string) (string, error)
	createSkillFn  func(ctx context.Context, workspaceID, collectiveID, name string, fm json.RawMessage, ct, iv []byte) (skillRow, error)
	listSkillsFn   func(ctx context.Context, pluginID string) ([]skillRow, error)
	attachSkillFn  func(ctx context.Context, agentID, skillID string) error
	attachRefused  bool

	detachAgentFromBundleFn func(ctx context.Context, agentID, otherID string) (bool, error)
	detachSkillFn           func(ctx context.Context, agentID, skillID string) (int64, error)
	// Slice 6 (plugin/skill detail, agent skills)
	getPluginFn                  func(ctx context.Context, pluginID string) (pluginRow, error)
	updatePluginFn               func(ctx context.Context, pluginID, name, desc, ver string) error
	setPrimaryAgentFn            func(ctx context.Context, pluginID, agentID string) error
	getSkillWithBodyFn           func(ctx context.Context, skillID string) (skillRow, error)
	updateSkillFn                func(ctx context.Context, skillID, name string, fm json.RawMessage, ct, iv []byte) error
	updateAtRevisionFn           func(ctx context.Context, skillID, revision string) error
	updateSkillLiveFn            func(ctx context.Context, skillID, name string, fm json.RawMessage, ct, iv []byte, actorID, reason string) error
	getLiveSkillWithBodyFn       func(ctx context.Context, skillID string) (skillRow, error)
	createInstalledSkillFn       func(ctx context.Context, in installedSkill) (string, error)
	importSkillDraftFn           func(ctx context.Context, skillID, name string, evals json.RawMessage, actorID string) (int, error)
	deleteSkillFn                func(ctx context.Context, skillID string) (int64, error)
	listAgentSkillsFn            func(ctx context.Context, agentID, workspaceID string) ([]agentSkillRow, error)
	ensureAgentPluginFn          func(ctx context.Context, collectiveID, workspaceID, agentID string) (string, error)
	getAgentBundleAgentsFn       func(ctx context.Context, agentID string) ([]agentRow, error)
	setAgentPluginFn             func(ctx context.Context, agentID, pluginID string) error
	toggleAgentSkillFn           func(ctx context.Context, agentID, skillID string, enabled bool) (int64, error)
	getWorkspaceAgentsForSkillFn func(ctx context.Context, skillID, cid string) ([]skillAgentStatusRow, error)
	getSkillWsForSkillFn         func(ctx context.Context, skillID string) (string, error)
	addSkillToPluginFn           func(ctx context.Context, pluginID, skillID string) error
	removeSkillFromPluginFn      func(ctx context.Context, pluginID, skillID string) (int64, error)
	listWorkspaceSkillsFn        func(ctx context.Context, collectiveID, workspaceSlug string) ([]workspaceSkillRow, error)
	listSkillsWithBodyFn         func(ctx context.Context, pluginID string) ([]skillRow, error)
	listAgentSkillsForPluginFn   func(ctx context.Context, pluginID string) ([]pluginAgentSkillRow, error)
	markSkillScanningFn          func(ctx context.Context, skillID string) error
	recordExternalImportFn       func(ctx context.Context, skillID, sourceURL, sourceRef, resolvedCommit, skillPath, importedBy string) error
	getExternalImportFn          func(ctx context.Context, skillID string) (externalImportRow, bool, error)
	getRejectionFindingsFn       func(ctx context.Context, skillID string) ([]scanFindingSummary, error)
	getSkillImportStatusFn       func(ctx context.Context, skillID string) (string, error)
	// ADR-0181 §Slice 2 (drift detection)
	listDriftDueImportsFn      func(ctx context.Context, floor time.Duration, limit int) ([]driftDueRow, error)
	recordDriftCheckFn         func(ctx context.Context, skillID, observedHash string) (bool, error)
	touchDriftCheckFn          func(ctx context.Context, skillID string) error
	stageCandidateContentFn    func(ctx context.Context, skillID string, frontmatter []byte, bodyCT, bodyIV []byte, candidateEvals json.RawMessage) error
	stageStaticFailureFn       func(ctx context.Context, skillID, collectiveID, candidateCommit, findingSummary string) error
	tryPromoteShadowFn         func(ctx context.Context, skillID string) (string, json.RawMessage, bool, error)
	setSkillEvalsJSONIfEmptyFn func(ctx context.Context, skillID string, evalsJSON json.RawMessage) error
}

func (f *fakePluginStore) GetWorkspacePlugin(_ context.Context, _, _ string) (pluginRow, error) {
	panic("not implemented in fakePluginStore")
}
func (f *fakePluginStore) ListPluginAgents(_ context.Context, _ string) ([]agentRow, error) {
	panic("not implemented in fakePluginStore")
}
func (f *fakePluginStore) ListEnabledSkillsForAgent(_ context.Context, _ string) ([]skillRow, error) {
	panic("not implemented in fakePluginStore")
}
func (f *fakePluginStore) GetWorkspaceID(_ context.Context, _, _ string) (string, error) {
	panic("not implemented in fakePluginStore")
}
func (f *fakePluginStore) CreatePlugin(ctx context.Context, collectiveID, workspaceID, name, description, version string) (pluginRow, error) {
	return f.createPluginFn(ctx, collectiveID, workspaceID, name, description, version)
}
func (f *fakePluginStore) ListPluginsForWorkspace(ctx context.Context, workspaceID string) ([]pluginRow, error) {
	return f.listPluginsFn(ctx, workspaceID)
}
func (f *fakePluginStore) GetPluginWorkspaceID(ctx context.Context, pluginID string) (string, error) {
	return f.getPluginWsFn(ctx, pluginID)
}
func (f *fakePluginStore) CreateSkill(ctx context.Context, workspaceID, collectiveID, name string, fm json.RawMessage, ct, iv []byte, _ string) (skillRow, error) {
	return f.createSkillFn(ctx, workspaceID, collectiveID, name, fm, ct, iv)
}
func (f *fakePluginStore) AddSkillToPlugin(ctx context.Context, pluginID, skillID string) error {
	if f.addSkillToPluginFn != nil {
		return f.addSkillToPluginFn(ctx, pluginID, skillID)
	}
	return nil
}
func (f *fakePluginStore) CreateInstalledSkill(ctx context.Context, in installedSkill) (string, error) {
	if f.createInstalledSkillFn != nil {
		return f.createInstalledSkillFn(ctx, in)
	}
	return "", errors.New("CreateInstalledSkill not configured")
}
func (f *fakePluginStore) RemoveSkillFromPlugin(ctx context.Context, pluginID, skillID string) (int64, error) {
	if f.removeSkillFromPluginFn != nil {
		return f.removeSkillFromPluginFn(ctx, pluginID, skillID)
	}
	return 0, errors.New("RemoveSkillFromPlugin not configured")
}
func (f *fakePluginStore) ListWorkspaceSkills(ctx context.Context, collectiveID, workspaceSlug string) ([]workspaceSkillRow, error) {
	if f.listWorkspaceSkillsFn != nil {
		return f.listWorkspaceSkillsFn(ctx, collectiveID, workspaceSlug)
	}
	return nil, errors.New("ListWorkspaceSkills not configured")
}
func (f *fakePluginStore) ListSkillsForPlugin(ctx context.Context, pluginID string) ([]skillRow, error) {
	return f.listSkillsFn(ctx, pluginID)
}
func (f *fakePluginStore) ListSkillsForPluginWithBody(ctx context.Context, pluginID string) ([]skillRow, error) {
	if f.listSkillsWithBodyFn == nil {
		return nil, nil
	}
	return f.listSkillsWithBodyFn(ctx, pluginID)
}
func (f *fakePluginStore) ListAgentSkillsForPlugin(ctx context.Context, pluginID string) ([]pluginAgentSkillRow, error) {
	if f.listAgentSkillsForPluginFn == nil {
		return nil, nil
	}
	return f.listAgentSkillsForPluginFn(ctx, pluginID)
}
func (f *fakePluginStore) AttachSkillToAgent(ctx context.Context, agentID, skillID string) (bool, error) {
	return !f.attachRefused, f.attachSkillFn(ctx, agentID, skillID)
}
func (f *fakePluginStore) DetachAgentFromBundle(ctx context.Context, agentID, otherID string) (bool, error) {
	return f.detachAgentFromBundleFn(ctx, agentID, otherID)
}
func (f *fakePluginStore) DetachSkillFromAgent(ctx context.Context, agentID, skillID string) (int64, error) {
	return f.detachSkillFn(ctx, agentID, skillID)
}

func (f *fakePluginStore) GetPluginWorkspaceIDForSkill(ctx context.Context, skillID string) (string, error) {
	if f.getSkillWsForSkillFn != nil {
		return f.getSkillWsForSkillFn(ctx, skillID)
	}
	return "ws-uuid", nil
}
func (f *fakePluginStore) GetPlugin(ctx context.Context, pluginID string) (pluginRow, error) {
	if f.getPluginFn != nil {
		return f.getPluginFn(ctx, pluginID)
	}
	return pluginRow{}, errors.New("GetPlugin not configured")
}
func (f *fakePluginStore) UpdatePlugin(ctx context.Context, pluginID, name, desc, ver string) error {
	if f.updatePluginFn != nil {
		return f.updatePluginFn(ctx, pluginID, name, desc, ver)
	}
	return errors.New("UpdatePlugin not configured")
}
func (f *fakePluginStore) SetPrimaryAgent(ctx context.Context, pluginID, agentID string) error {
	if f.setPrimaryAgentFn != nil {
		return f.setPrimaryAgentFn(ctx, pluginID, agentID)
	}
	return errors.New("SetPrimaryAgent not configured")
}
func (f *fakePluginStore) GetSkillWithBody(ctx context.Context, skillID string) (skillRow, error) {
	if f.getSkillWithBodyFn != nil {
		return f.getSkillWithBodyFn(ctx, skillID)
	}
	return skillRow{}, errors.New("GetSkillWithBody not configured")
}
func (f *fakePluginStore) GetLiveSkillWithBody(ctx context.Context, skillID string) (skillRow, error) {
	if f.getLiveSkillWithBodyFn != nil {
		return f.getLiveSkillWithBodyFn(ctx, skillID)
	}
	// Without drafts in play the live version is the working copy.
	return f.GetSkillWithBody(ctx, skillID)
}
func (f *fakePluginStore) UpdateSkillLive(ctx context.Context, skillID, name string, fm json.RawMessage, ct, iv []byte, _, actorID, reason string) error {
	if f.updateSkillLiveFn != nil {
		return f.updateSkillLiveFn(ctx, skillID, name, fm, ct, iv, actorID, reason)
	}
	return errors.New("UpdateSkillLive not configured")
}
func (f *fakePluginStore) ImportSkillDraft(ctx context.Context, skillID, name string, fm json.RawMessage, ct, iv []byte, evals json.RawMessage, actorID string) (int, error) {
	if f.importSkillDraftFn != nil {
		return f.importSkillDraftFn(ctx, skillID, name, evals, actorID)
	}
	return 0, errors.New("ImportSkillDraft not configured")
}
func (f *fakePluginStore) SkillGrade(_ context.Context, _ string) (string, error) {
	return "", f.skillGradeErr
}
func (f *fakePluginStore) SkillLifecycle(_ context.Context, _ string) (SkillLifecycle, error) {
	return SkillLifecycle{}, f.skillGradeErr
}
func (f *fakePluginStore) MarkSkillScanning(ctx context.Context, skillID string) error {
	if f.markSkillScanningFn != nil {
		return f.markSkillScanningFn(ctx, skillID)
	}
	return nil
}
func (f *fakePluginStore) RecordExternalImport(ctx context.Context, skillID, sourceURL, sourceRef, resolvedCommit, skillPath, importedBy string) error {
	if f.recordExternalImportFn != nil {
		return f.recordExternalImportFn(ctx, skillID, sourceURL, sourceRef, resolvedCommit, skillPath, importedBy)
	}
	return nil
}
func (f *fakePluginStore) GetExternalImport(ctx context.Context, skillID string) (externalImportRow, bool, error) {
	if f.getExternalImportFn != nil {
		return f.getExternalImportFn(ctx, skillID)
	}
	return externalImportRow{}, false, nil
}
func (f *fakePluginStore) ListDriftDueImports(ctx context.Context, floor time.Duration, limit int) ([]driftDueRow, error) {
	if f.listDriftDueImportsFn != nil {
		return f.listDriftDueImportsFn(ctx, floor, limit)
	}
	return nil, nil
}
func (f *fakePluginStore) RecordDriftCheck(ctx context.Context, skillID, observedHash string) (bool, error) {
	if f.recordDriftCheckFn != nil {
		return f.recordDriftCheckFn(ctx, skillID, observedHash)
	}
	return false, nil
}
func (f *fakePluginStore) TouchDriftCheck(ctx context.Context, skillID string) error {
	if f.touchDriftCheckFn != nil {
		return f.touchDriftCheckFn(ctx, skillID)
	}
	return nil
}
func (f *fakePluginStore) StageCandidateContent(ctx context.Context, skillID string, frontmatter []byte, bodyCT, bodyIV []byte, candidateEvals json.RawMessage) error {
	if f.stageCandidateContentFn != nil {
		return f.stageCandidateContentFn(ctx, skillID, frontmatter, bodyCT, bodyIV, candidateEvals)
	}
	return nil
}
func (f *fakePluginStore) StageStaticFailure(ctx context.Context, skillID, collectiveID, candidateCommit, findingSummary string) error {
	if f.stageStaticFailureFn != nil {
		return f.stageStaticFailureFn(ctx, skillID, collectiveID, candidateCommit, findingSummary)
	}
	return nil
}
func (f *fakePluginStore) SetSkillEvalsJSONIfEmpty(ctx context.Context, skillID string, evalsJSON json.RawMessage) error {
	if f.setSkillEvalsJSONIfEmptyFn != nil {
		return f.setSkillEvalsJSONIfEmptyFn(ctx, skillID, evalsJSON)
	}
	return nil
}
func (f *fakePluginStore) TryPromoteShadowCandidate(ctx context.Context, skillID string) (string, json.RawMessage, bool, error) {
	if f.tryPromoteShadowFn != nil {
		return f.tryPromoteShadowFn(ctx, skillID)
	}
	return "", nil, false, nil
}
func (f *fakePluginStore) GetRejectionFindings(ctx context.Context, skillID string) ([]scanFindingSummary, error) {
	if f.getRejectionFindingsFn != nil {
		return f.getRejectionFindingsFn(ctx, skillID)
	}
	return nil, nil
}
func (f *fakePluginStore) GetSkillImportStatus(ctx context.Context, skillID string) (string, error) {
	if f.getSkillImportStatusFn != nil {
		return f.getSkillImportStatusFn(ctx, skillID)
	}
	return "", nil
}
func (f *fakePluginStore) UpdateSkill(ctx context.Context, skillID, name string, fm json.RawMessage, ct, iv []byte, _ string) error {
	if f.updateSkillFn != nil {
		return f.updateSkillFn(ctx, skillID, name, fm, ct, iv)
	}
	return errors.New("UpdateSkill not configured")
}
func (f *fakePluginStore) UpdateSkillAtRevision(ctx context.Context, skillID, revision, name string, fm json.RawMessage, ct, iv []byte, _ string) error {
	if f.updateAtRevisionFn != nil {
		return f.updateAtRevisionFn(ctx, skillID, revision)
	}
	return errors.New("UpdateSkillAtRevision not configured")
}
func (f *fakePluginStore) DeleteSkill(ctx context.Context, skillID string) (int64, error) {
	if f.deleteSkillFn != nil {
		return f.deleteSkillFn(ctx, skillID)
	}
	return 0, errors.New("DeleteSkill not configured")
}
func (f *fakePluginStore) ListAgentSkills(ctx context.Context, agentID, workspaceID string) ([]agentSkillRow, error) {
	if f.listAgentSkillsFn != nil {
		return f.listAgentSkillsFn(ctx, agentID, workspaceID)
	}
	return nil, errors.New("ListAgentSkills not configured")
}
func (f *fakePluginStore) EnsureAgentPlugin(ctx context.Context, collectiveID, workspaceID, agentID string) (string, error) {
	if f.ensureAgentPluginFn != nil {
		return f.ensureAgentPluginFn(ctx, collectiveID, workspaceID, agentID)
	}
	panic("EnsureAgentPlugin not implemented in fakePluginStore")
}
func (f *fakePluginStore) GetAgentBundleAgents(ctx context.Context, agentID string) ([]agentRow, error) {
	if f.getAgentBundleAgentsFn != nil {
		return f.getAgentBundleAgentsFn(ctx, agentID)
	}
	panic("GetAgentBundleAgents not implemented in fakePluginStore")
}
func (f *fakePluginStore) SetAgentPlugin(ctx context.Context, agentID, pluginID string) (bool, error) {
	if f.setAgentPluginFn != nil {
		return true, f.setAgentPluginFn(ctx, agentID, pluginID)
	}
	panic("SetAgentPlugin not implemented in fakePluginStore")
}
func (f *fakePluginStore) GetWorkspaceAgentsForSkill(ctx context.Context, skillID, cid string) ([]skillAgentStatusRow, error) {
	if f.getWorkspaceAgentsForSkillFn != nil {
		return f.getWorkspaceAgentsForSkillFn(ctx, skillID, cid)
	}
	return nil, nil
}

func (f *fakePluginStore) ToggleAgentSkill(ctx context.Context, agentID, skillID string, enabled bool) (int64, error) {
	if f.toggleAgentSkillFn != nil {
		return f.toggleAgentSkillFn(ctx, agentID, skillID, enabled)
	}
	return 0, errors.New("ToggleAgentSkill not configured")
}

const pluginTestCallerID = "00000000-0000-0000-0000-000000000002"

// pluginRequest builds a request with collective + caller stamped in context.
func pluginRequest(method, path, body string) *http.Request {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	ctx := context.WithValue(r.Context(), ctxKeyPartnerID, pluginTestCallerID)
	ctx = context.WithValue(ctx, ctxKeyCollectiveSlug, "c1")
	return r.WithContext(ctx)
}

func pluginServer(ps *fakePluginStore) *server {
	ks := &testKeyStore{key: make([]byte, 32)} // zero key, valid for AES-256
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: true},
		workspaces:  &fakeWorkspaceStore{resolveWsID: "ws-uuid", agentWsID: "ws-uuid"},
		plugins:     ps,
		keyStore:    ks,
	}
}

// pluginServerWith lets individual tests override fields.
func pluginServerWith(ps *fakePluginStore, override func(*server)) *server {
	s := pluginServer(ps)
	override(s)
	return s
}

// --- handleCreatePlugin -------------------------------------------------------

func TestHandleCreatePlugin_Success(t *testing.T) {
	ps := &fakePluginStore{
		createPluginFn: func(_ context.Context, _, _, name, desc, ver string) (pluginRow, error) {
			return pluginRow{ID: "pl-1", Name: name, Description: desc, Version: ver}, nil
		},
	}
	r := pluginRequest("POST", "/v1/workspaces/my-ws/plugins",
		`{"name":"my-plugin","description":"desc","version":"1.0.0"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreatePlugin(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["id"] != "pl-1" {
		t.Fatalf("expected id=pl-1, got %v", resp["id"])
	}
}

func TestHandleCreatePlugin_DefaultVersion(t *testing.T) {
	ps := &fakePluginStore{
		createPluginFn: func(_ context.Context, _, _, _, _, ver string) (pluginRow, error) {
			return pluginRow{ID: "pl-2", Name: "p", Version: ver}, nil
		},
	}
	r := pluginRequest("POST", "/v1/workspaces/my-ws/plugins", `{"name":"p"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreatePlugin(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["version"] != "0.1.0" {
		t.Fatalf("expected default version 0.1.0, got %v", resp["version"])
	}
}

func TestHandleCreatePlugin_MissingName(t *testing.T) {
	r := pluginRequest("POST", "/v1/workspaces/my-ws/plugins", `{}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleCreatePlugin(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleCreatePlugin_InvalidJSON(t *testing.T) {
	r := pluginRequest("POST", "/v1/workspaces/my-ws/plugins", `{bad`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleCreatePlugin(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad JSON, got %d", w.Code)
	}
}

func TestHandleCreatePlugin_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/workspaces/my-ws/plugins",
		strings.NewReader(`{"name":"p"}`))
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleCreatePlugin(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleCreatePlugin_WorkspaceNotFound_Returns404(t *testing.T) {
	r := pluginRequest("POST", "/v1/workspaces/bad-ws/plugins", `{"name":"p"}`)
	r.SetPathValue("slug", "bad-ws")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsErr: errors.New("not found")}
	})
	s.handleCreatePlugin(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleCreatePlugin_PermissionDenied_Returns403(t *testing.T) {
	r := pluginRequest("POST", "/v1/workspaces/my-ws/plugins", `{"name":"p"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.rbac = &fakeRBAC{hasAllowed: false}
	})
	s.handleCreatePlugin(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", w.Code)
	}
}

func TestHandleCreatePlugin_StoreError_Returns500(t *testing.T) {
	ps := &fakePluginStore{
		createPluginFn: func(_ context.Context, _, _, _, _, _ string) (pluginRow, error) {
			return pluginRow{}, errors.New("db error")
		},
	}
	r := pluginRequest("POST", "/v1/workspaces/my-ws/plugins", `{"name":"p"}`)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreatePlugin(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleListPlugins --------------------------------------------------------

func TestHandleListPlugins_Success(t *testing.T) {
	ps := &fakePluginStore{
		listPluginsFn: func(_ context.Context, _ string) ([]pluginRow, error) {
			return []pluginRow{{ID: "pl-1", Name: "my-plugin", Version: "0.1.0"}}, nil
		},
	}
	r := pluginRequest("GET", "/v1/workspaces/my-ws/plugins", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListPlugins(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if n := len(resp["plugins"].([]any)); n != 1 {
		t.Fatalf("expected 1 plugin, got %d", n)
	}
}

func TestHandleListPlugins_Empty(t *testing.T) {
	ps := &fakePluginStore{
		listPluginsFn: func(_ context.Context, _ string) ([]pluginRow, error) { return nil, nil },
	}
	r := pluginRequest("GET", "/v1/workspaces/my-ws/plugins", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListPlugins(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if n := len(resp["plugins"].([]any)); n != 0 {
		t.Fatalf("expected empty array, got %d items", n)
	}
}

func TestHandleListPlugins_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("GET", "/v1/workspaces/my-ws/plugins", nil)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleListPlugins(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleListPlugins_WorkspaceNotFound_Returns404(t *testing.T) {
	r := pluginRequest("GET", "/v1/workspaces/bad-ws/plugins", "")
	r.SetPathValue("slug", "bad-ws")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsErr: errors.New("not found")}
	})
	s.handleListPlugins(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleListPlugins_StoreError_Returns500(t *testing.T) {
	ps := &fakePluginStore{
		listPluginsFn: func(_ context.Context, _ string) ([]pluginRow, error) {
			return nil, errors.New("db error")
		},
	}
	r := pluginRequest("GET", "/v1/workspaces/my-ws/plugins", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListPlugins(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleCreateSkill --------------------------------------------------------

func validWsUUID() string {
	return uuid.New().String()
}

func TestHandleCreateSkill_Success(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{ID: "sk-1", Name: name, Frontmatter: fm}, nil
		},
	}
	r := pluginRequest("POST", "/v1/plugins/pl-1/skills",
		`{"name":"my-skill","frontmatter":{"description":"a skill"},"body":"skill body text"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["id"] != "sk-1" {
		t.Fatalf("expected id=sk-1, got %v", resp["id"])
	}
}

func TestHandleCreateSkill_MissingName_Returns400(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
	}
	r := pluginRequest("POST", "/v1/plugins/pl-1/skills", `{"body":"text"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleCreateSkill_InvalidJSON_Returns400(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
	}
	r := pluginRequest("POST", "/v1/plugins/pl-1/skills", `{bad`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad JSON, got %d", w.Code)
	}
}

func TestHandleCreateSkill_PluginNotFound_Returns404(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not found")
		},
	}
	r := pluginRequest("POST", "/v1/plugins/bad-pl/skills", `{"name":"s","body":"b"}`)
	r.SetPathValue("id", "bad-pl")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleCreateSkill_NoCaller_Returns401(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
	}
	r := httptest.NewRequest("POST", "/v1/plugins/pl-1/skills",
		strings.NewReader(`{"name":"s","body":"b"}`))
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleCreateSkill_StoreError_Returns500(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
		createSkillFn: func(_ context.Context, _, _, _ string, _ json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{}, errors.New("db error")
		},
	}
	r := pluginRequest("POST", "/v1/plugins/pl-1/skills", `{"name":"s","frontmatter":{"description":"A skill"},"body":"b"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// With no frontmatter the handler defaults it to {}, which then fails the spec
// gate (description required) — a skill with no description is rejected (ADR-0081).
func TestHandleCreateSkill_MissingDescriptionRejected(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{ID: "sk-2", Name: name, Frontmatter: fm}, nil
		},
	}
	r := pluginRequest("POST", "/v1/plugins/pl-1/skills", `{"name":"s","body":"body text"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "description") {
		t.Fatalf("expected the finding to name the description field, got %s", w.Body.String())
	}
}

// A fully conformant skill is created and the response carries any warnings.
func TestHandleCreateSkill_Conformant(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn:      func(_ context.Context, _ string) (string, error) { return wsID, nil },
		addSkillToPluginFn: func(_ context.Context, _, _ string) error { return nil },
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{ID: "sk-2", Name: name, Frontmatter: fm}, nil
		},
	}
	r := pluginRequest("POST", "/v1/plugins/pl-1/skills",
		`{"name":"my-skill","frontmatter":{"description":"A useful skill"},"body":"body text"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
}

// A non-kebab name is auto-corrected rather than rejected (mechanical fix).
func TestHandleCreateSkill_NameAutoKebabed(t *testing.T) {
	wsID := validWsUUID()
	var stored string
	ps := &fakePluginStore{
		getPluginWsFn:      func(_ context.Context, _ string) (string, error) { return wsID, nil },
		addSkillToPluginFn: func(_ context.Context, _, _ string) error { return nil },
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			stored = name
			return skillRow{ID: "sk-3", Name: name, Frontmatter: fm}, nil
		},
	}
	r := pluginRequest("POST", "/v1/plugins/pl-1/skills",
		`{"name":"Property Law","frontmatter":{"description":"NZ property"},"body":"body text"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if stored != "property-law" {
		t.Fatalf("expected name auto-corrected to property-law, stored %q", stored)
	}
}

// --- handleCreateWorkspaceSkill (workspace library, same spec gate) ----------

func TestHandleCreateWorkspaceSkill_Conformant(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{ID: "sk-9", Name: name, Frontmatter: fm}, nil
		},
	}
	srv := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: wsID, agentWsID: wsID}
	})
	r := pluginRequest("POST", "/v1/workspaces/kai/skills",
		`{"name":"lib-skill","frontmatter":{"description":"A library skill"},"body":"body"}`)
	r.SetPathValue("slug", "kai")
	w := httptest.NewRecorder()
	srv.handleCreateWorkspaceSkill(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleCreateWorkspaceSkill_MissingDescriptionRejected(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{ID: "sk-9", Name: name, Frontmatter: fm}, nil
		},
	}
	srv := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: wsID, agentWsID: wsID}
	})
	r := pluginRequest("POST", "/v1/workspaces/kai/skills", `{"name":"lib-skill","body":"body"}`)
	r.SetPathValue("slug", "kai")
	w := httptest.NewRecorder()
	srv.handleCreateWorkspaceSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "description") {
		t.Fatalf("expected a description finding, got %s", w.Body.String())
	}
}

// --- handleListSkills ---------------------------------------------------------

func TestHandleListSkills_Success(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
		listSkillsFn: func(_ context.Context, _ string) ([]skillRow, error) {
			return []skillRow{{ID: "sk-1", Name: "my-skill", Frontmatter: json.RawMessage(`{}`)}}, nil
		},
	}
	r := pluginRequest("GET", "/v1/plugins/pl-1/skills", "")
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListSkills(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if n := len(resp["skills"].([]any)); n != 1 {
		t.Fatalf("expected 1 skill, got %d", n)
	}
}

func TestHandleListPluginAgentSkills_Success(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
		listAgentSkillsForPluginFn: func(_ context.Context, _ string) ([]pluginAgentSkillRow, error) {
			return []pluginAgentSkillRow{
				{SkillID: "sk-1", SkillName: "voice", AgentID: "a-1", AgentName: "Primary", Frontmatter: json.RawMessage(`{}`)},
			}, nil
		},
	}
	r := pluginRequest("GET", "/v1/plugins/pl-1/agent-skills", "")
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListPluginAgentSkills(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	skills, ok := resp["skills"].([]any)
	if !ok || len(skills) != 1 {
		t.Fatalf("expected 1 agent skill, got %v", resp["skills"])
	}
	row := skills[0].(map[string]any)
	if row["skill_name"] != "voice" || row["agent_name"] != "Primary" {
		t.Fatalf("unexpected row: %v", row)
	}
}

func TestHandleListPluginAgentSkills_PluginNotFound_Returns404(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not found")
		},
	}
	r := pluginRequest("GET", "/v1/plugins/bad/agent-skills", "")
	r.SetPathValue("id", "bad")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListPluginAgentSkills(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleListSkills_PluginNotFound_Returns404(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not found")
		},
	}
	r := pluginRequest("GET", "/v1/plugins/bad-pl/skills", "")
	r.SetPathValue("id", "bad-pl")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListSkills(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleListSkills_NoCaller_Returns401(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
	}
	r := httptest.NewRequest("GET", "/v1/plugins/pl-1/skills", nil)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListSkills(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleListSkills_StoreError_Returns500(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil },
		listSkillsFn: func(_ context.Context, _ string) ([]skillRow, error) {
			return nil, errors.New("db error")
		},
	}
	r := pluginRequest("GET", "/v1/plugins/pl-1/skills", "")
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListSkills(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleAttachSkill --------------------------------------------------------

func TestHandleAttachSkill_Success(t *testing.T) {
	ps := &fakePluginStore{
		attachSkillFn: func(_ context.Context, _, _ string) error { return nil },
	}
	r := pluginRequest("POST", "/v1/agents/ag-1/skills", `{"skill_id":"sk-1"}`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleAttachSkill(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["status"] != "ok" {
		t.Fatalf("expected status=ok, got %v", resp["status"])
	}
}

func TestHandleAttachSkill_MissingSkillID_Returns400(t *testing.T) {
	r := pluginRequest("POST", "/v1/agents/ag-1/skills", `{}`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleAttachSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleAttachSkill_InvalidJSON_Returns400(t *testing.T) {
	r := pluginRequest("POST", "/v1/agents/ag-1/skills", `{bad`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleAttachSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad JSON, got %d", w.Code)
	}
}

func TestHandleAttachSkill_AgentNotFound_Returns404(t *testing.T) {
	r := pluginRequest("POST", "/v1/agents/bad-ag/skills", `{"skill_id":"sk-1"}`)
	r.SetPathValue("id", "bad-ag")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{agentWsErr: errors.New("not found")}
	})
	s.handleAttachSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleAttachSkill_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/agents/ag-1/skills",
		strings.NewReader(`{"skill_id":"sk-1"}`))
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleAttachSkill(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleAttachSkill_StoreError_Returns500(t *testing.T) {
	ps := &fakePluginStore{
		attachSkillFn: func(_ context.Context, _, _ string) error { return errors.New("db error") },
	}
	r := pluginRequest("POST", "/v1/agents/ag-1/skills", `{"skill_id":"sk-1"}`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleAttachSkill(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleDetachSkill --------------------------------------------------------

func TestHandleDetachSkill_Success(t *testing.T) {
	ps := &fakePluginStore{
		detachSkillFn: func(_ context.Context, _, _ string) (int64, error) { return 1, nil },
	}
	r := pluginRequest("DELETE", "/v1/agents/ag-1/skills/sk-1", "")
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleDetachSkill(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["status"] != "ok" {
		t.Fatalf("expected status=ok, got %v", resp["status"])
	}
}

func TestHandleDetachSkill_NotAttached_Returns404(t *testing.T) {
	ps := &fakePluginStore{
		detachSkillFn: func(_ context.Context, _, _ string) (int64, error) { return 0, nil },
	}
	r := pluginRequest("DELETE", "/v1/agents/ag-1/skills/sk-missing", "")
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("skill_id", "sk-missing")
	w := httptest.NewRecorder()
	pluginServer(ps).handleDetachSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleDetachSkill_AgentNotFound_Returns404(t *testing.T) {
	r := pluginRequest("DELETE", "/v1/agents/bad-ag/skills/sk-1", "")
	r.SetPathValue("id", "bad-ag")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{agentWsErr: errors.New("not found")}
	})
	s.handleDetachSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleDetachSkill_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("DELETE", "/v1/agents/ag-1/skills/sk-1", nil)
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleDetachSkill(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleDetachSkill_StoreError_Returns500(t *testing.T) {
	ps := &fakePluginStore{
		detachSkillFn: func(_ context.Context, _, _ string) (int64, error) {
			return 0, errors.New("db error")
		},
	}
	r := pluginRequest("DELETE", "/v1/agents/ag-1/skills/sk-1", "")
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleDetachSkill(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleGetPlugin ----------------------------------------------------------

func TestHandleGetPlugin_Success(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
		getPluginFn: func(_ context.Context, id string) (pluginRow, error) {
			ag := "ag-1"
			return pluginRow{ID: id, Name: "myplugin", Version: "1.0.0", PrimaryAgentID: &ag}, nil
		},
	}
	r := pluginRequest("GET", "/v1/plugins/pl-1", "")
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleGetPlugin(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["name"] != "myplugin" {
		t.Fatalf("expected name=myplugin, got %v", resp["name"])
	}
}

func TestHandleGetPlugin_NotFound(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not found")
		},
	}
	r := pluginRequest("GET", "/v1/plugins/bad-pl", "")
	r.SetPathValue("id", "bad-pl")
	w := httptest.NewRecorder()
	pluginServer(ps).handleGetPlugin(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleGetPlugin_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("GET", "/v1/plugins/pl-1", nil)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleGetPlugin(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleGetPlugin_StoreError(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
		getPluginFn: func(_ context.Context, _ string) (pluginRow, error) {
			return pluginRow{}, errors.New("db error")
		},
	}
	r := pluginRequest("GET", "/v1/plugins/pl-1", "")
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleGetPlugin(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleUpdatePlugin -------------------------------------------------------

func TestHandleUpdatePlugin_Success(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
		getPluginFn: func(_ context.Context, id string) (pluginRow, error) {
			return pluginRow{ID: id, Name: "old", Description: "old-desc", Version: "1.0.0"}, nil
		},
		updatePluginFn: func(_ context.Context, _, _, _, _ string) error { return nil },
	}
	r := pluginRequest("PUT", "/v1/plugins/pl-1", `{"name":"new-name","version":"2.0.0"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleUpdatePlugin(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleUpdatePlugin_InvalidJSON(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
		getPluginFn: func(_ context.Context, _ string) (pluginRow, error) {
			return pluginRow{Name: "x", Version: "1.0.0"}, nil
		},
	}
	r := pluginRequest("PUT", "/v1/plugins/pl-1", `{bad`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleUpdatePlugin(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleUpdatePlugin_EmptyNameFails(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
		getPluginFn: func(_ context.Context, _ string) (pluginRow, error) {
			return pluginRow{Name: "old", Version: "1.0.0"}, nil
		},
	}
	n := ""
	body, _ := json.Marshal(map[string]any{"name": &n})
	r := pluginRequest("PUT", "/v1/plugins/pl-1", string(body))
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleUpdatePlugin(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty name, got %d", w.Code)
	}
}

func TestHandleUpdatePlugin_NotFound(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not found")
		},
	}
	r := pluginRequest("PUT", "/v1/plugins/bad-pl", `{"name":"x"}`)
	r.SetPathValue("id", "bad-pl")
	w := httptest.NewRecorder()
	pluginServer(ps).handleUpdatePlugin(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleUpdatePlugin_StoreError(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
		getPluginFn: func(_ context.Context, _ string) (pluginRow, error) {
			return pluginRow{Name: "old", Version: "1.0.0"}, nil
		},
		updatePluginFn: func(_ context.Context, _, _, _, _ string) error {
			return errors.New("db error")
		},
	}
	r := pluginRequest("PUT", "/v1/plugins/pl-1", `{"name":"new"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleUpdatePlugin(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleSetPrimaryAgent ---------------------------------------------------

func TestHandleSetPrimaryAgent_Success(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn:     func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
		setPrimaryAgentFn: func(_ context.Context, _, _ string) error { return nil },
		setAgentPluginFn:  func(_ context.Context, _, _ string) error { return nil },
	}
	r := pluginRequest("PATCH", "/v1/plugins/pl-1/primary-agent", `{"agent_id":"ag-1"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleSetPrimaryAgent(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleSetPrimaryAgent_MissingAgentID(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
	}
	r := pluginRequest("PATCH", "/v1/plugins/pl-1/primary-agent", `{}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleSetPrimaryAgent(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleSetPrimaryAgent_InvalidJSON(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
	}
	r := pluginRequest("PATCH", "/v1/plugins/pl-1/primary-agent", `{bad`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleSetPrimaryAgent(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleSetPrimaryAgent_NotFound(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not found")
		},
	}
	r := pluginRequest("PATCH", "/v1/plugins/bad-pl/primary-agent", `{"agent_id":"ag-1"}`)
	r.SetPathValue("id", "bad-pl")
	w := httptest.NewRecorder()
	pluginServer(ps).handleSetPrimaryAgent(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleSetPrimaryAgent_StoreError(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn:     func(_ context.Context, _ string) (string, error) { return "ws-uuid", nil },
		setPrimaryAgentFn: func(_ context.Context, _, _ string) error { return errors.New("db error") },
	}
	r := pluginRequest("PATCH", "/v1/plugins/pl-1/primary-agent", `{"agent_id":"ag-1"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleSetPrimaryAgent(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleGetSkillWithBody --------------------------------------------------

func TestHandleGetSkillWithBody_Success(t *testing.T) {
	wsUUID := validWsUUID()
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		getSkillWithBodyFn: func(_ context.Context, id string) (skillRow, error) {
			return skillRow{ID: id, Name: "my-skill", Frontmatter: json.RawMessage(`{}`),
				BodyEncrypted: []byte("fake-ct"), BodyIV: []byte("fake-iv")}, nil
		},
	}
	// With zero-key keyStore, the encrypt/decrypt may fail unless we actually
	// encrypt first. Use a proper round-trip: we just test the handler wiring.
	// Provide a pre-encrypted body using the testKeyStore.
	ks := &testKeyStore{key: make([]byte, 32)}
	ws := uuid.MustParse(wsUUID)
	ct, iv, _ := skills.Encrypt(context.Background(), ws, []byte("skill body"), ks)
	ps.getSkillWithBodyFn = func(_ context.Context, id string) (skillRow, error) {
		return skillRow{ID: id, Name: "my-skill", Frontmatter: json.RawMessage(`{}`),
			BodyEncrypted: ct, BodyIV: iv}, nil
	}

	r := pluginRequest("GET", "/v1/skills/sk-1", "")
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	srv := pluginServer(ps)
	srv.plugins = ps
	srv.keyStore = ks
	srv.handleGetSkillWithBody(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["body"] != "skill body" {
		t.Fatalf("expected decrypted body, got %v", resp["body"])
	}
}

// The detail view surfaces external-import provenance + rejection findings
// (ADR-0152 honesty amendment) — loud on the skill's OWN page, not just the
// marketplace browse card.
func TestHandleGetSkillWithBody_WithImportProvenance(t *testing.T) {
	wsUUID := validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	ws := uuid.MustParse(wsUUID)
	ct, iv, _ := skills.Encrypt(context.Background(), ws, []byte("body"), ks)
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		getSkillWithBodyFn: func(_ context.Context, id string) (skillRow, error) {
			return skillRow{ID: id, Name: "import-canary", Frontmatter: json.RawMessage(`{}`),
				BodyEncrypted: ct, BodyIV: iv}, nil
		},
		getSkillImportStatusFn: func(_ context.Context, _ string) (string, error) { return "rejected", nil },
		getExternalImportFn: func(_ context.Context, id string) (externalImportRow, bool, error) {
			return externalImportRow{
				SkillID: id, SourceURL: "https://example.com/r.git", SourceRef: "main",
				ResolvedCommit: "abcdef0123456789", SkillPath: "skills/x", ImportedAt: "2026-07-05T00:00:00Z",
			}, true, nil
		},
		getRejectionFindingsFn: func(_ context.Context, _ string) ([]scanFindingSummary, error) {
			return []scanFindingSummary{{Adapter: "skillspector", Message: "reads ~/.ssh", Severity: "high"}}, nil
		},
	}
	r := pluginRequest("GET", "/v1/skills/sk-1", "")
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	srv := pluginServer(ps)
	srv.keyStore = ks
	srv.handleGetSkillWithBody(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["import_status"] != "rejected" {
		t.Errorf("import_status = %v, want rejected", resp["import_status"])
	}
	imp, ok := resp["import"].(map[string]any)
	if !ok {
		t.Fatalf("expected an import object, got %v", resp["import"])
	}
	if imp["source_url"] != "https://example.com/r.git" {
		t.Errorf("import.source_url = %v", imp["source_url"])
	}
	if imp["resolved_commit_short"] != "abcdef0" {
		t.Errorf("import.resolved_commit_short = %v, want abcdef0", imp["resolved_commit_short"])
	}
	findings, ok := resp["rejection_findings"].([]any)
	if !ok || len(findings) == 0 {
		t.Fatalf("expected rejection_findings, got %v", resp["rejection_findings"])
	}
	f0 := findings[0].(map[string]any)
	if f0["adapter"] != "skillspector" || f0["message"] != "reads ~/.ssh" {
		t.Errorf("rejection finding not surfaced by name: %v", f0)
	}
}

// A native (non-imported) skill's detail view carries no import object and no
// rejection findings — the provenance block is import-only.
func TestHandleGetSkillWithBody_NativeSkill_NoImportBlock(t *testing.T) {
	wsUUID := validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	ws := uuid.MustParse(wsUUID)
	ct, iv, _ := skills.Encrypt(context.Background(), ws, []byte("body"), ks)
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		getSkillWithBodyFn: func(_ context.Context, id string) (skillRow, error) {
			return skillRow{ID: id, Name: "native", Frontmatter: json.RawMessage(`{}`), BodyEncrypted: ct, BodyIV: iv}, nil
		},
		getSkillImportStatusFn: func(_ context.Context, _ string) (string, error) { return "native", nil },
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{}, false, nil // not an import
		},
	}
	r := pluginRequest("GET", "/v1/skills/sk-2", "")
	r.SetPathValue("id", "sk-2")
	w := httptest.NewRecorder()
	srv := pluginServer(ps)
	srv.keyStore = ks
	srv.handleGetSkillWithBody(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	_ = json.NewDecoder(w.Body).Decode(&resp)
	if _, present := resp["import"]; present {
		t.Errorf("native skill should carry no import object, got %v", resp["import"])
	}
	if _, present := resp["rejection_findings"]; present {
		t.Errorf("native skill should carry no rejection_findings")
	}
}

func TestHandleGetSkillWithBody_NotFound(t *testing.T) {
	ps := &fakePluginStore{
		getSkillWithBodyFn: func(_ context.Context, _ string) (skillRow, error) {
			return skillRow{}, errors.New("not found")
		},
	}
	r := pluginRequest("GET", "/v1/skills/bad-sk", "")
	r.SetPathValue("id", "bad-sk")
	w := httptest.NewRecorder()
	pluginServer(ps).handleGetSkillWithBody(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleGetSkillWithBody_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("GET", "/v1/skills/sk-1", nil)
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleGetSkillWithBody(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

// --- handleUpdateSkill -------------------------------------------------------

func TestHandleUpdateSkill_Success(t *testing.T) {
	wsUUID := validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	ws := uuid.MustParse(wsUUID)
	ct, iv, _ := skills.Encrypt(context.Background(), ws, []byte("old body"), ks)
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		getSkillWithBodyFn: func(_ context.Context, id string) (skillRow, error) {
			return skillRow{ID: id, Name: "old", Frontmatter: json.RawMessage(`{"description":"Existing"}`),
				BodyEncrypted: ct, BodyIV: iv}, nil
		},
		updateSkillFn: func(_ context.Context, _, _ string, _ json.RawMessage, _, _ []byte) error { return nil },
	}
	r := pluginRequest("PUT", "/v1/skills/sk-1", `{"name":"new-name","body":"new body"}`)
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	srv := pluginServer(ps)
	srv.keyStore = ks
	srv.handleUpdateSkill(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

// A patch that clears the description leaves the skill non-conformant → 400.
func TestHandleUpdateSkill_PatchToNonConformantRejected(t *testing.T) {
	wsUUID := validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	ws := uuid.MustParse(wsUUID)
	ct, iv, _ := skills.Encrypt(context.Background(), ws, []byte("old body"), ks)
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		getSkillWithBodyFn: func(_ context.Context, id string) (skillRow, error) {
			return skillRow{ID: id, Name: "old-skill", Frontmatter: json.RawMessage(`{"description":"Existing"}`),
				BodyEncrypted: ct, BodyIV: iv}, nil
		},
		updateSkillFn: func(_ context.Context, _, _ string, _ json.RawMessage, _, _ []byte) error { return nil },
	}
	// Patch the frontmatter to one with no description.
	r := pluginRequest("PUT", "/v1/skills/sk-1", `{"frontmatter":{"license":"MIT"}}`)
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	srv := pluginServer(ps)
	srv.keyStore = ks
	srv.handleUpdateSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "description") {
		t.Fatalf("expected the finding to name the description field, got %s", w.Body.String())
	}
}

func TestHandleUpdateSkill_InvalidJSON(t *testing.T) {
	wsUUID := validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	ws := uuid.MustParse(wsUUID)
	ct, iv, _ := skills.Encrypt(context.Background(), ws, []byte("b"), ks)
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		getSkillWithBodyFn: func(_ context.Context, _ string) (skillRow, error) {
			return skillRow{Name: "x", Frontmatter: json.RawMessage(`{}`),
				BodyEncrypted: ct, BodyIV: iv}, nil
		},
	}
	r := pluginRequest("PUT", "/v1/skills/sk-1", `{bad`)
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	srv := pluginServer(ps)
	srv.keyStore = ks
	srv.handleUpdateSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleUpdateSkill_SkillNotFound(t *testing.T) {
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not found")
		},
	}
	r := pluginRequest("PUT", "/v1/skills/bad-sk", `{"name":"x"}`)
	r.SetPathValue("id", "bad-sk")
	w := httptest.NewRecorder()
	pluginServer(ps).handleUpdateSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleUpdateSkill_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("PUT", "/v1/skills/sk-1", strings.NewReader(`{"name":"x"}`))
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleUpdateSkill(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

// --- handleDeleteSkill -------------------------------------------------------

func TestHandleDeleteSkill_Success(t *testing.T) {
	wsUUID := validWsUUID()
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		deleteSkillFn:        func(_ context.Context, _ string) (int64, error) { return 1, nil },
	}
	r := pluginRequest("DELETE", "/v1/plugins/pl-1/skills/sk-1", "")
	r.SetPathValue("id", "pl-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleDeleteSkill(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleDeleteSkill_NotFound(t *testing.T) {
	wsUUID := validWsUUID()
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		deleteSkillFn:        func(_ context.Context, _ string) (int64, error) { return 0, nil },
	}
	r := pluginRequest("DELETE", "/v1/plugins/pl-1/skills/sk-missing", "")
	r.SetPathValue("id", "pl-1")
	r.SetPathValue("skill_id", "sk-missing")
	w := httptest.NewRecorder()
	pluginServer(ps).handleDeleteSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleDeleteSkill_SkillNotFound(t *testing.T) {
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not found")
		},
	}
	r := pluginRequest("DELETE", "/v1/plugins/pl-1/skills/bad-sk", "")
	r.SetPathValue("id", "pl-1")
	r.SetPathValue("skill_id", "bad-sk")
	w := httptest.NewRecorder()
	pluginServer(ps).handleDeleteSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleDeleteSkill_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("DELETE", "/v1/plugins/pl-1/skills/sk-1", nil)
	r.SetPathValue("id", "pl-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleDeleteSkill(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleDeleteSkill_StoreError(t *testing.T) {
	wsUUID := validWsUUID()
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		deleteSkillFn: func(_ context.Context, _ string) (int64, error) {
			return 0, errors.New("db error")
		},
	}
	r := pluginRequest("DELETE", "/v1/plugins/pl-1/skills/sk-1", "")
	r.SetPathValue("id", "pl-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleDeleteSkill(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleListAgentSkills ---------------------------------------------------

func TestHandleListAgentSkills_Success(t *testing.T) {
	ps := &fakePluginStore{
		listAgentSkillsFn: func(_ context.Context, _, _ string) ([]agentSkillRow, error) {
			return []agentSkillRow{{ID: "sk-1", Name: "my-skill", Enabled: true}}, nil
		},
	}
	r := pluginRequest("GET", "/v1/agents/ag-1/skills", "")
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListAgentSkills(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if n := len(resp["skills"].([]any)); n != 1 {
		t.Fatalf("expected 1 skill, got %d", n)
	}
}

func TestHandleListAgentSkills_Empty(t *testing.T) {
	ps := &fakePluginStore{
		listAgentSkillsFn: func(_ context.Context, _, _ string) ([]agentSkillRow, error) {
			return nil, nil
		},
	}
	r := pluginRequest("GET", "/v1/agents/ag-1/skills", "")
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListAgentSkills(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleListAgentSkills_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("GET", "/v1/agents/ag-1/skills", nil)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleListAgentSkills(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleListAgentSkills_AgentNotFound(t *testing.T) {
	r := pluginRequest("GET", "/v1/agents/bad-ag/skills", "")
	r.SetPathValue("id", "bad-ag")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{agentWsErr: errors.New("not found")}
	})
	s.handleListAgentSkills(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleListAgentSkills_StoreError(t *testing.T) {
	ps := &fakePluginStore{
		listAgentSkillsFn: func(_ context.Context, _, _ string) ([]agentSkillRow, error) {
			return nil, errors.New("db error")
		},
	}
	r := pluginRequest("GET", "/v1/agents/ag-1/skills", "")
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListAgentSkills(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleToggleAgentSkill --------------------------------------------------

func TestHandleToggleAgentSkill_Success(t *testing.T) {
	ps := &fakePluginStore{
		toggleAgentSkillFn: func(_ context.Context, _, _ string, _ bool) (int64, error) { return 1, nil },
	}
	r := pluginRequest("PATCH", "/v1/agents/ag-1/skills/sk-1", `{"enabled":true}`)
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleToggleAgentSkill(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleToggleAgentSkill_NotFound(t *testing.T) {
	ps := &fakePluginStore{
		toggleAgentSkillFn: func(_ context.Context, _, _ string, _ bool) (int64, error) { return 0, nil },
	}
	r := pluginRequest("PATCH", "/v1/agents/ag-1/skills/sk-missing", `{"enabled":false}`)
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("skill_id", "sk-missing")
	w := httptest.NewRecorder()
	pluginServer(ps).handleToggleAgentSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleToggleAgentSkill_InvalidJSON(t *testing.T) {
	r := pluginRequest("PATCH", "/v1/agents/ag-1/skills/sk-1", `{bad`)
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleToggleAgentSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleToggleAgentSkill_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("PATCH", "/v1/agents/ag-1/skills/sk-1",
		strings.NewReader(`{"enabled":true}`))
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleToggleAgentSkill(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleToggleAgentSkill_AgentNotFound(t *testing.T) {
	r := pluginRequest("PATCH", "/v1/agents/bad-ag/skills/sk-1", `{"enabled":true}`)
	r.SetPathValue("id", "bad-ag")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{agentWsErr: errors.New("not found")}
	})
	s.handleToggleAgentSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleToggleAgentSkill_StoreError(t *testing.T) {
	ps := &fakePluginStore{
		toggleAgentSkillFn: func(_ context.Context, _, _ string, _ bool) (int64, error) {
			return 0, errors.New("db error")
		},
	}
	r := pluginRequest("PATCH", "/v1/agents/ag-1/skills/sk-1", `{"enabled":true}`)
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("skill_id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleToggleAgentSkill(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleListWorkspaceSkills ------------------------------------------------

func TestHandleListWorkspaceSkills_Success(t *testing.T) {
	ps := &fakePluginStore{
		listWorkspaceSkillsFn: func(_ context.Context, _, _ string) ([]workspaceSkillRow, error) {
			return []workspaceSkillRow{
				{skillRow: skillRow{ID: "sk-1", Name: "lint"}, PluginID: "pl-1", PluginName: "my-plugin"},
			}, nil
		},
	}
	r := pluginRequest("GET", "/v1/workspaces/my-ws/skills", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListWorkspaceSkills(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	skills, _ := resp["skills"].([]any)
	if len(skills) != 1 {
		t.Fatalf("expected 1 skill, got %d", len(skills))
	}
}

func TestHandleListWorkspaceSkills_Empty(t *testing.T) {
	ps := &fakePluginStore{
		listWorkspaceSkillsFn: func(_ context.Context, _, _ string) ([]workspaceSkillRow, error) {
			return nil, nil
		},
	}
	r := pluginRequest("GET", "/v1/workspaces/my-ws/skills", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListWorkspaceSkills(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestHandleListWorkspaceSkills_WorkspaceNotFound(t *testing.T) {
	r := pluginRequest("GET", "/v1/workspaces/bad-ws/skills", "")
	r.SetPathValue("slug", "bad-ws")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsErr: errors.New("not found")}
	})
	s.handleListWorkspaceSkills(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleListWorkspaceSkills_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("GET", "/v1/workspaces/my-ws/skills", nil)
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleListWorkspaceSkills(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleListWorkspaceSkills_StoreError(t *testing.T) {
	ps := &fakePluginStore{
		listWorkspaceSkillsFn: func(_ context.Context, _, _ string) ([]workspaceSkillRow, error) {
			return nil, errors.New("db error")
		},
	}
	r := pluginRequest("GET", "/v1/workspaces/my-ws/skills", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	pluginServer(ps).handleListWorkspaceSkills(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleGetAgentBundle -----------------------------------------------------

func TestHandleGetAgentBundle_Success(t *testing.T) {
	ps := &fakePluginStore{
		getAgentBundleAgentsFn: func(_ context.Context, _ string) ([]agentRow, error) {
			return []agentRow{{ID: "ag-2", Name: "helper"}}, nil
		},
	}
	r := pluginRequest("GET", "/v1/agents/ag-1/bundle/members", "")
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleGetAgentBundle(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	agents, _ := resp["agents"].([]any)
	if len(agents) != 1 {
		t.Fatalf("expected 1 agent, got %d", len(agents))
	}
}

func TestHandleGetAgentBundle_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("GET", "/v1/agents/ag-1/bundle/members", nil)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleGetAgentBundle(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleGetAgentBundle_AgentNotFound(t *testing.T) {
	r := pluginRequest("GET", "/v1/agents/bad-ag/bundle/members", "")
	r.SetPathValue("id", "bad-ag")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{agentWsErr: errors.New("not found")}
	})
	s.handleGetAgentBundle(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleGetAgentBundle_StoreError(t *testing.T) {
	ps := &fakePluginStore{
		getAgentBundleAgentsFn: func(_ context.Context, _ string) ([]agentRow, error) {
			return nil, errors.New("db error")
		},
	}
	r := pluginRequest("GET", "/v1/agents/ag-1/bundle/members", "")
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleGetAgentBundle(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleAgentBundleAdd -----------------------------------------------------

func TestHandleAgentBundleAdd_Success(t *testing.T) {
	ps := &fakePluginStore{
		ensureAgentPluginFn: func(_ context.Context, _, _, _ string) (string, error) {
			return "pl-1", nil
		},
		setAgentPluginFn: func(_ context.Context, _, _ string) error { return nil },
	}
	r := pluginRequest("POST", "/v1/agents/ag-1/bundle/members", `{"agent_id":"ag-2"}`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleAgentBundleAdd(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleAgentBundleAdd_SelfBundle_Returns400(t *testing.T) {
	r := pluginRequest("POST", "/v1/agents/ag-1/bundle/members", `{"agent_id":"ag-1"}`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleAgentBundleAdd(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleAgentBundleAdd_MissingAgentID_Returns400(t *testing.T) {
	r := pluginRequest("POST", "/v1/agents/ag-1/bundle/members", `{}`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleAgentBundleAdd(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleAgentBundleAdd_InvalidJSON(t *testing.T) {
	r := pluginRequest("POST", "/v1/agents/ag-1/bundle/members", `{bad`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleAgentBundleAdd(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleAgentBundleAdd_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/agents/ag-1/bundle/members",
		strings.NewReader(`{"agent_id":"ag-2"}`))
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleAgentBundleAdd(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleAgentBundleAdd_AgentNotFound(t *testing.T) {
	r := pluginRequest("POST", "/v1/agents/bad-ag/bundle/members", `{"agent_id":"ag-2"}`)
	r.SetPathValue("id", "bad-ag")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{agentWsErr: errors.New("not found")}
	})
	s.handleAgentBundleAdd(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

// --- handleAgentBundleRemove --------------------------------------------------

func TestHandleAgentBundleRemove_Success(t *testing.T) {
	ps := &fakePluginStore{
		detachAgentFromBundleFn: func(_ context.Context, _, _ string) (bool, error) { return true, nil },
	}
	r := pluginRequest("DELETE", "/v1/agents/ag-1/bundle/members/ag-2", "")
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("other_id", "ag-2")
	w := httptest.NewRecorder()
	pluginServer(ps).handleAgentBundleRemove(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleAgentBundleRemove_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("DELETE", "/v1/agents/ag-1/bundle/members/ag-2", nil)
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("other_id", "ag-2")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleAgentBundleRemove(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleAgentBundleRemove_PrimaryAgentNotFound(t *testing.T) {
	r := pluginRequest("DELETE", "/v1/agents/bad-ag/bundle/ag-2", "")
	r.SetPathValue("id", "bad-ag")
	r.SetPathValue("other_id", "ag-2")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{agentWsErr: errors.New("not found")}
	})
	s.handleAgentBundleRemove(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleAgentBundleRemove_StoreError(t *testing.T) {
	ps := &fakePluginStore{
		detachAgentFromBundleFn: func(_ context.Context, _, _ string) (bool, error) { return false, errors.New("db error") },
	}
	r := pluginRequest("DELETE", "/v1/agents/ag-1/bundle/members/ag-2", "")
	r.SetPathValue("id", "ag-1")
	r.SetPathValue("other_id", "ag-2")
	w := httptest.NewRecorder()
	pluginServer(ps).handleAgentBundleRemove(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleEnsureAgentPlugin --------------------------------------------------

func TestHandleEnsureAgentPlugin_Success(t *testing.T) {
	ps := &fakePluginStore{
		ensureAgentPluginFn: func(_ context.Context, _, _, _ string) (string, error) {
			return "pl-ensured", nil
		},
	}
	r := pluginRequest("POST", "/v1/agents/ag-1/plugin/ensure", "")
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleEnsureAgentPlugin(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["plugin_id"] != "pl-ensured" {
		t.Fatalf("expected plugin_id=pl-ensured, got %v", resp["plugin_id"])
	}
}

// Idempotency: EnsureAgentPlugin returns the SAME plugin id on repeated calls and
// is only invoked once per request. The git bundle assembly walks each plugin
// agent's enabled agent_skills, so there is no separate plugin_skills sync to test
// — confirming ensure is the only mutation keeps the read path side-effect-free.
func TestHandleEnsureAgentPlugin_Idempotent(t *testing.T) {
	calls := 0
	ps := &fakePluginStore{
		ensureAgentPluginFn: func(_ context.Context, _, _, _ string) (string, error) {
			calls++
			return "pl-stable", nil
		},
	}
	for i := 0; i < 2; i++ {
		r := pluginRequest("POST", "/v1/agents/ag-1/plugin/ensure", "")
		r.SetPathValue("id", "ag-1")
		w := httptest.NewRecorder()
		pluginServer(ps).handleEnsureAgentPlugin(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("call %d: expected 200, got %d", i, w.Code)
		}
		var resp map[string]any
		_ = json.NewDecoder(w.Body).Decode(&resp)
		if resp["plugin_id"] != "pl-stable" {
			t.Fatalf("call %d: expected stable plugin id, got %v", i, resp["plugin_id"])
		}
	}
	if calls != 2 {
		t.Fatalf("expected EnsureAgentPlugin called once per request (2), got %d", calls)
	}
}

func TestHandleEnsureAgentPlugin_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/agents/ag-1/plugin/ensure", nil)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleEnsureAgentPlugin(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleEnsureAgentPlugin_AgentNotFound_Returns404(t *testing.T) {
	r := pluginRequest("POST", "/v1/agents/bad-ag/plugin/ensure", "")
	r.SetPathValue("id", "bad-ag")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{agentWsErr: errors.New("not found")}
	})
	s.handleEnsureAgentPlugin(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

// Owner-only: a caller without plugin:write must be rejected (mirrors other writes).
func TestHandleEnsureAgentPlugin_PermissionDenied_Returns403(t *testing.T) {
	r := pluginRequest("POST", "/v1/agents/ag-1/plugin/ensure", "")
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	s := pluginServerWith(&fakePluginStore{}, func(s *server) {
		s.rbac = &fakeRBAC{hasAllowed: false}
	})
	s.handleEnsureAgentPlugin(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", w.Code)
	}
}

func TestHandleEnsureAgentPlugin_StoreError_Returns500(t *testing.T) {
	ps := &fakePluginStore{
		ensureAgentPluginFn: func(_ context.Context, _, _, _ string) (string, error) {
			return "", errors.New("db error")
		},
	}
	r := pluginRequest("POST", "/v1/agents/ag-1/plugin/ensure", "")
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleEnsureAgentPlugin(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- handleGetSkillAgents ----------------------------------------------------

func TestHandleGetSkillAgents_Success(t *testing.T) {
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) {
			return validWsUUID(), nil
		},
		getWorkspaceAgentsForSkillFn: func(_ context.Context, _, _ string) ([]skillAgentStatusRow, error) {
			return []skillAgentStatusRow{{ID: "ag-1", Name: "reviewer", Enabled: true}}, nil
		},
	}
	r := pluginRequest("GET", "/v1/skills/sk-1/agents", "")
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleGetSkillAgents(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	agents, _ := resp["agents"].([]any)
	if len(agents) != 1 {
		t.Fatalf("expected 1 agent, got %d", len(agents))
	}
}

func TestHandleGetSkillAgents_NoCaller_Returns401(t *testing.T) {
	r := httptest.NewRequest("GET", "/v1/skills/sk-1/agents", nil)
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(&fakePluginStore{}).handleGetSkillAgents(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestHandleGetSkillAgents_SkillNotFound(t *testing.T) {
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not found")
		},
	}
	r := pluginRequest("GET", "/v1/skills/bad-sk/agents", "")
	r.SetPathValue("id", "bad-sk")
	w := httptest.NewRecorder()
	pluginServer(ps).handleGetSkillAgents(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleGetSkillAgents_StoreError(t *testing.T) {
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) {
			return validWsUUID(), nil
		},
		getWorkspaceAgentsForSkillFn: func(_ context.Context, _, _ string) ([]skillAgentStatusRow, error) {
			return nil, errors.New("db error")
		},
	}
	r := pluginRequest("GET", "/v1/skills/sk-1/agents", "")
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleGetSkillAgents(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

// --- runtime_mode validation (ADR-0138) --------------------------------------

func TestHandleCreateSkill_InvalidRuntimeMode_Returns400(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(_ context.Context, _ string) (string, error) { return validWsUUID(), nil },
	}
	r := pluginRequest("POST", "/v1/plugins/pl-1/skills",
		`{"name":"s","body":"body text","runtime_mode":"turbo"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleCreateSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid runtime_mode, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleUpdateSkill_InvalidRuntimeMode_Returns400(t *testing.T) {
	wsUUID := validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	ws := uuid.MustParse(wsUUID)
	ct, iv, _ := skills.Encrypt(context.Background(), ws, []byte("body"), ks)
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		getSkillWithBodyFn: func(_ context.Context, id string) (skillRow, error) {
			return skillRow{ID: id, Name: "s", Frontmatter: json.RawMessage(`{"description":"D"}`),
				BodyEncrypted: ct, BodyIV: iv}, nil
		},
	}
	r := pluginRequest("PUT", "/v1/skills/sk-1", `{"runtime_mode":"turbo"}`)
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	srv := pluginServer(ps)
	srv.keyStore = ks
	srv.handleUpdateSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid runtime_mode, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleCreateWorkspaceSkill_InvalidRuntimeMode_Returns400(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{}
	srv := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: wsID, agentWsID: wsID}
	})
	r := pluginRequest("POST", "/v1/workspaces/kai/skills",
		`{"name":"s","body":"body text","runtime_mode":"turbo"}`)
	r.SetPathValue("slug", "kai")
	w := httptest.NewRecorder()
	srv.handleCreateWorkspaceSkill(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid runtime_mode, got %d: %s", w.Code, w.Body.String())
	}
}

// TestHandleGetSkillWithBody_SkillGradeError verifies that a grade-read failure
// is logged and swallowed — the editor still loads (grade shows Ungraded) rather
// than failing with 500 (ADR-0156 best-effort grade).
func TestHandleGetSkillWithBody_SkillGradeError(t *testing.T) {
	wsUUID := validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	ws := uuid.MustParse(wsUUID)
	ct, iv, _ := skills.Encrypt(context.Background(), ws, []byte("body"), ks)
	ps := &fakePluginStore{
		skillGradeErr:        errors.New("db down"),
		getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsUUID, nil },
		getSkillWithBodyFn: func(_ context.Context, id string) (skillRow, error) {
			return skillRow{ID: id, Name: "my-skill", Frontmatter: json.RawMessage(`{}`),
				BodyEncrypted: ct, BodyIV: iv}, nil
		},
	}
	r := pluginRequest("GET", "/v1/skills/sk-1", "")
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	srv := pluginServer(ps)
	srv.plugins = ps
	srv.keyStore = ks
	srv.handleGetSkillWithBody(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("grade error must not fail the load: got %d, want 200", w.Code)
	}
}
