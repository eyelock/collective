// project_helpers_test.go — pure-logic unit tests and the shared
// fakeProjectStore + test-scaffolding used by project_handlers_test.go.
package main

import (
	"context"
	"testing"
)

// --- fake projectStore ----------------------------------------------------------

type fakeProjectStore struct {
	resolveID  string
	resolveErr error
	listItems  []ProjectListItem
	listErr    error
	createID   string
	createErr  error
	loadProj   Project
	loadErr    error
	updateErr  error
	archivedN  int
	archiveErr error

	partnerMembers []memberView
	pmErr          error
	addMemberErr   error
	removed        int64
	removeErr      error
	ownerCount     int64
	ownerCountErr  error
	isOwner        bool
	isMember       bool
	isMemberErr    error

	shares    []projectShareView
	sharesErr error
	shareErr  error
	revokeErr error

	agentMembers   []ProjectAgent
	amErr          error
	agentOwner     string
	agentOwnerErr  error
	addAgentErr    error
	removeAgentN   int64
	removeAgentErr error

	// recorded
	updatedClause string
}

func (f *fakeProjectStore) ResolveProject(_ context.Context, _, _ string) (string, error) {
	return f.resolveID, f.resolveErr
}
func (f *fakeProjectStore) ListProjects(_ context.Context, _, _ string) ([]ProjectListItem, error) {
	return f.listItems, f.listErr
}
func (f *fakeProjectStore) CreateProjectWithOwner(_ context.Context, _, _, _, _, _ string) (string, error) {
	return f.createID, f.createErr
}
func (f *fakeProjectStore) LoadProject(_ context.Context, _ string) (Project, error) {
	return f.loadProj, f.loadErr
}
func (f *fakeProjectStore) UpdateProject(_ context.Context, clause string, _ []any) error {
	f.updatedClause = clause
	return f.updateErr
}
func (f *fakeProjectStore) ArchiveProjectCascade(_ context.Context, _, _, _ string) (int, error) {
	return f.archivedN, f.archiveErr
}
func (f *fakeProjectStore) IsProjectMember(_ context.Context, _, _ string) (bool, error) {
	return f.isMember, f.isMemberErr
}
func (f *fakeProjectStore) ListShares(_ context.Context, _ string) ([]projectShareView, error) {
	return f.shares, f.sharesErr
}
func (f *fakeProjectStore) ShareAgent(_ context.Context, _, _, _, _, _, _ string) error {
	return f.shareErr
}
func (f *fakeProjectStore) RevokeShare(_ context.Context, _, _, _, _, _ string) error {
	return f.revokeErr
}
func (f *fakeProjectStore) ListPartnerMembers(_ context.Context, _ string) ([]memberView, error) {
	return f.partnerMembers, f.pmErr
}
func (f *fakeProjectStore) AddPartnerMember(_ context.Context, _, _, _, _, _ string) error {
	return f.addMemberErr
}
func (f *fakeProjectStore) RemovePartnerMember(_ context.Context, _, _ string) (int64, error) {
	return f.removed, f.removeErr
}
func (f *fakeProjectStore) CountProjectOwners(_ context.Context, _ string) (int64, error) {
	return f.ownerCount, f.ownerCountErr
}
func (f *fakeProjectStore) IsProjectOwner(_ context.Context, _, _ string) (bool, error) {
	return f.isOwner, nil
}
func (f *fakeProjectStore) ListAgentMembers(_ context.Context, _ string) ([]ProjectAgent, error) {
	return f.agentMembers, f.amErr
}
func (f *fakeProjectStore) ResolveAgentOwner(_ context.Context, _, _ string) (string, error) {
	return f.agentOwner, f.agentOwnerErr
}
func (f *fakeProjectStore) AddAgentMember(_ context.Context, _, _, _, _, _ string) error {
	return f.addAgentErr
}
func (f *fakeProjectStore) RemoveAgentMember(_ context.Context, _, _ string) (int64, error) {
	return f.removeAgentN, f.removeAgentErr
}

// --- test scaffolding -----------------------------------------------------------

func projectServer(ps projectStore, ws workspaceStore, allowed bool) *server {
	if ws == nil {
		ws = &fakeWorkspaceStore{}
	}
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: allowed, roleID: "role-1"},
		workspaces:  ws,
		projects:    ps,
		acl:         &fakeACLStore{owner: vCaller, wsID: "w1"},
		visibility:  &fakeVisibilityDB{},
	}
}

// happyProjectStore resolves a project and answers reads/writes successfully.
func happyProjectStore() *fakeProjectStore {
	return &fakeProjectStore{
		resolveID:  "pr1",
		createID:   "pr-new",
		loadProj:   Project{ID: "pr1", Slug: "demo", DisplayName: "Demo", Status: "active"},
		agentOwner: "owner-1",
	}
}

// validAgentID is any well-formed UUID for agent_id path/body checks.
const validAgentID = "10000000-0000-0000-0000-000000000003"

func slugPath(extra map[string]string) map[string]string {
	m := map[string]string{"slug": "demo"}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

// --- pure logic -----------------------------------------------------------------

func TestValidProjectRole(t *testing.T) {
	if !validProjectRole("project.owner") || !validProjectRole("project.member") {
		t.Error("project.owner/member should be valid")
	}
	if validProjectRole("workspace.owner") || validProjectRole("") {
		t.Error("non-project roles should be invalid")
	}
}

func TestBuildProjectUpdate(t *testing.T) {
	str := func(s string) *string { return &s }
	t.Run("no fields", func(t *testing.T) {
		_, args, has := buildProjectUpdate(updateProjectRequest{}, "pr1")
		if has || len(args) != 1 || args[0] != "pr1" {
			t.Errorf("has=%v args=%v", has, args)
		}
	})
	t.Run("display name trimmed at $2", func(t *testing.T) {
		clause, args, has := buildProjectUpdate(updateProjectRequest{DisplayName: str("  New  ")}, "pr1")
		if !has || clause != "display_name = $2" || args[1] != "New" {
			t.Errorf("clause=%q args=%v", clause, args)
		}
	})
	t.Run("description at $2", func(t *testing.T) {
		clause, args, has := buildProjectUpdate(updateProjectRequest{Description: str("a project desc")}, "pr1")
		if !has || !contains(clause, "NULLIF($2") || args[1] != "a project desc" {
			t.Errorf("clause=%q args=%v", clause, args)
		}
	})
	t.Run("both fields at $2 and $3", func(t *testing.T) {
		clause, args, has := buildProjectUpdate(updateProjectRequest{DisplayName: str("N"), Description: str("D")}, "pr1")
		if !has || len(args) != 3 || !contains(clause, "$2") || !contains(clause, "$3") {
			t.Errorf("clause=%q args=%v", clause, args)
		}
	})
}

func contains(s, sub string) bool { return len(s) >= len(sub) && indexOf(s, sub) >= 0 }
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
