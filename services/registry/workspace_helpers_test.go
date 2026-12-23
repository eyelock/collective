// workspace_helpers_test.go — pure-helper unit tests and the shared
// fakeWorkspaceStore + test-scaffolding used by workspace_crud_test.go
// and workspace_members_agents_test.go.
package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// --- pure helpers -----------------------------------------------------------

func TestValidSlug(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"alpha", true},
		{"a", true},
		{"team-1", true},
		{"with-9-digits", true},
		{"", false},
		{"UPPER", false},
		{"has space", false},
		{"under_score", false},
		{"emoji-😀", false},
		{reservedCollectiveSlug, false}, // ADR-0134: reserved, never partner-creatable
		{strings.Repeat("a", 64), true},
		{strings.Repeat("a", 65), false},
	}
	for _, tc := range cases {
		if got := validSlug(tc.in); got != tc.want {
			t.Errorf("validSlug(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestItoa(t *testing.T) {
	cases := map[int]string{0: "0", 1: "1", 9: "9", 10: "10", 42: "42", 1000: "1000", -7: "-7"}
	for in, want := range cases {
		if got := itoa(in); got != want {
			t.Errorf("itoa(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildWorkspaceUpdate(t *testing.T) {
	str := func(s string) *string { return &s }
	bptr := func(b bool) *bool { return &b }

	t.Run("no fields", func(t *testing.T) {
		clause, args, has := buildWorkspaceUpdate(updateWorkspaceRequest{}, "w1")
		if has {
			t.Errorf("hasFields = true, want false")
		}
		if clause != "" {
			t.Errorf("clause = %q, want empty", clause)
		}
		if len(args) != 1 || args[0] != "w1" {
			t.Errorf("args = %v, want [w1]", args)
		}
	})
	t.Run("display_name only is trimmed and indexed $2", func(t *testing.T) {
		clause, args, has := buildWorkspaceUpdate(updateWorkspaceRequest{DisplayName: str("  New Name  ")}, "w1")
		if !has || clause != "display_name = $2" {
			t.Errorf("clause = %q, has = %v", clause, has)
		}
		if len(args) != 2 || args[1] != "New Name" {
			t.Errorf("args = %v, want [w1, \"New Name\"]", args)
		}
	})
	t.Run("description uses NULLIF", func(t *testing.T) {
		clause, _, _ := buildWorkspaceUpdate(updateWorkspaceRequest{Description: str("d")}, "w1")
		if clause != "description = NULLIF($2, '')" {
			t.Errorf("clause = %q", clause)
		}
	})
	t.Run("all three fields, ordered with ascending indices", func(t *testing.T) {
		clause, args, has := buildWorkspaceUpdate(updateWorkspaceRequest{
			DisplayName: str("N"), Description: str("D"), Public: bptr(true),
		}, "w1")
		want := "display_name = $2, description = NULLIF($3, ''), public = $4"
		if !has || clause != want {
			t.Errorf("clause = %q, want %q", clause, want)
		}
		if len(args) != 4 || args[3] != true {
			t.Errorf("args = %v", args)
		}
	})
	t.Run("timezone is trimmed and NULLIF'd", func(t *testing.T) {
		clause, args, has := buildWorkspaceUpdate(updateWorkspaceRequest{Timezone: str("  Europe/London  ")}, "w1")
		if !has || clause != "timezone = NULLIF($2, '')" {
			t.Errorf("clause = %q, has = %v", clause, has)
		}
		if len(args) != 2 || args[1] != "Europe/London" {
			t.Errorf("args = %v, want [w1, \"Europe/London\"]", args)
		}
	})
	t.Run("default_engagement_level is set directly", func(t *testing.T) {
		clause, args, has := buildWorkspaceUpdate(updateWorkspaceRequest{DefaultEngagementLevel: str("review")}, "w1")
		if !has || clause != "default_engagement_level = $2" {
			t.Errorf("clause = %q, has = %v", clause, has)
		}
		if len(args) != 2 || args[1] != "review" {
			t.Errorf("args = %v, want [w1, \"review\"]", args)
		}
	})
}

// --- fake workspaceStore ----------------------------------------------------

type fakeWorkspaceStore struct {
	resolveWsID  string
	resolveWsErr error
	partnerID    string
	partnerErr   error
	agentWsID    string
	agentWsErr   error
	agentScope   string
	scopeWsID    string
	scopeErr     error
	wsScope      string // ADR-0134: WorkspaceOwnerScope return; "" → "partner"
	wsScopeErr   error

	listWs      []WorkspaceListItem
	listWsErr   error
	ownedSlug   string
	ownedErr    error
	createWsID  string
	createErr   error
	loadWs      Workspace
	loadErr     error
	updateErr   error
	recentCount int64
	recentErr   error
	deleteErr   error
	transferErr error

	members       []memberView
	membersErr    error
	addErr        error
	ownerCount    int64
	ownerCountErr error
	isOwner       bool
	removed       int64
	removeErr     error

	wsAgents           []Agent
	wsAgentsErr        error
	createAgentID      string
	createAgentErr     error
	delAgentCount      int64
	delAgentErr        error
	updateRuntimeN     int64
	updateRuntimeErr   error
	setApprovalCount   int64
	setApprovalErr     error
	setSystemPromptErr error

	// recorded
	updatedClause       string
	updatedArgs         []any
	transferArgs        [4]string
	createdAgent        createAgentRequest
	updatedRuntimeURL   string
	setRequiresApproval bool
	setSystemPrompt     string
	setDescription      string
	setDescriptionErr   error
	setVendor           string
	setModel            string
	setModelErr         error
	setHidden           bool
	setHiddenCalled     bool

	setHiddenZero bool // true → SetAgentHidden reports 0 rows (lost race with a delete)
	setHiddenErr  error
}

func (f *fakeWorkspaceStore) ResolveWorkspace(_ context.Context, _, _ string) (string, error) {
	return f.resolveWsID, f.resolveWsErr
}
func (f *fakeWorkspaceStore) ResolvePartnerByUsername(_ context.Context, _, _ string) (string, error) {
	return f.partnerID, f.partnerErr
}
func (f *fakeWorkspaceStore) WorkspaceOfAgent(_ context.Context, _, _ string) (string, error) {
	return f.agentWsID, f.agentWsErr
}
func (f *fakeWorkspaceStore) AgentScope(_ context.Context, _, _ string) (string, string, error) {
	// New scope-aware tests set agentScope/scopeWsID/scopeErr directly. Legacy
	// tests only set agentWsID/agentWsErr (the old workspaceOfAgent fields); fall
	// back to those so the partner path keeps its existing 404/permission cases.
	if f.agentScope != "" || f.scopeWsID != "" || f.scopeErr != nil {
		return f.agentScope, f.scopeWsID, f.scopeErr
	}
	return "partner", f.agentWsID, f.agentWsErr
}

// WorkspaceOwnerScope (ADR-0134): defaults to "partner" so legacy skill tests
// keep the workspace-scoped permission path; collective-scope tests set wsScope.
func (f *fakeWorkspaceStore) WorkspaceOwnerScope(_ context.Context, _, _ string) (string, error) {
	if f.wsScope == "" {
		return "partner", f.wsScopeErr
	}
	return f.wsScope, f.wsScopeErr
}
func (f *fakeWorkspaceStore) ListWorkspaces(_ context.Context, _, _ string) ([]WorkspaceListItem, error) {
	return f.listWs, f.listWsErr
}
func (f *fakeWorkspaceStore) OwnedWorkspaceSlug(_ context.Context, _, _ string) (string, error) {
	return f.ownedSlug, f.ownedErr
}
func (f *fakeWorkspaceStore) CreateWorkspaceWithOwner(_ context.Context, _, _, _, _, _ string) (string, error) {
	return f.createWsID, f.createErr
}
func (f *fakeWorkspaceStore) LoadWorkspace(_ context.Context, _ string) (Workspace, error) {
	return f.loadWs, f.loadErr
}
func (f *fakeWorkspaceStore) UpdateWorkspace(_ context.Context, setClause string, args []any) error {
	f.updatedClause, f.updatedArgs = setClause, args
	return f.updateErr
}
func (f *fakeWorkspaceStore) CountRecentActivity(_ context.Context, _ string) (int64, error) {
	return f.recentCount, f.recentErr
}
func (f *fakeWorkspaceStore) DeleteWorkspace(_ context.Context, _ string) error { return f.deleteErr }
func (f *fakeWorkspaceStore) TransferOwnership(_ context.Context, wsID, cid, caller, newOwner string) error {
	f.transferArgs = [4]string{wsID, cid, caller, newOwner}
	return f.transferErr
}
func (f *fakeWorkspaceStore) ListMembers(_ context.Context, _ string) ([]memberView, error) {
	return f.members, f.membersErr
}
func (f *fakeWorkspaceStore) AddMember(_ context.Context, _, _, _, _, _ string) error {
	return f.addErr
}
func (f *fakeWorkspaceStore) CountWorkspaceOwners(_ context.Context, _ string) (int64, error) {
	return f.ownerCount, f.ownerCountErr
}
func (f *fakeWorkspaceStore) IsWorkspaceOwner(_ context.Context, _, _ string) (bool, error) {
	return f.isOwner, nil
}
func (f *fakeWorkspaceStore) RemoveMember(_ context.Context, _, _ string) (int64, error) {
	return f.removed, f.removeErr
}
func (f *fakeWorkspaceStore) ListWorkspaceAgents(_ context.Context, _ string) ([]Agent, error) {
	return f.wsAgents, f.wsAgentsErr
}
func (f *fakeWorkspaceStore) CreateAgent(_ context.Context, _, _, _ string, req createAgentRequest) (string, error) {
	f.createdAgent = req
	return f.createAgentID, f.createAgentErr
}
func (f *fakeWorkspaceStore) SetAgentRequiresApproval(_ context.Context, _, _ string, requires bool) (int64, error) {
	f.setRequiresApproval = requires
	return f.setApprovalCount, f.setApprovalErr
}
func (f *fakeWorkspaceStore) DeleteAgent(_ context.Context, _, _ string) (int64, error) {
	return f.delAgentCount, f.delAgentErr
}
func (f *fakeWorkspaceStore) UpdateAgentRuntimeURL(_ context.Context, _, _, runtimeURL string) (int64, error) {
	f.updatedRuntimeURL = runtimeURL
	return f.updateRuntimeN, f.updateRuntimeErr
}
func (f *fakeWorkspaceStore) SetAgentSystemPrompt(_ context.Context, _, _, prompt string) (int64, error) {
	f.setSystemPrompt = prompt
	return 1, f.setSystemPromptErr
}
func (f *fakeWorkspaceStore) SetAgentDescription(_ context.Context, _, _, description string) (int64, error) {
	f.setDescription = description
	return 1, f.setDescriptionErr
}
func (f *fakeWorkspaceStore) SetAgentModel(_ context.Context, _, _, vendor, model string) (int64, error) {
	f.setVendor, f.setModel = vendor, model
	return 1, f.setModelErr
}
func (f *fakeWorkspaceStore) SetAgentHidden(_ context.Context, _, _ string, hidden bool) (int64, error) {
	f.setHidden, f.setHiddenCalled = hidden, true
	if f.setHiddenErr != nil {
		return 0, f.setHiddenErr
	}
	if f.setHiddenZero {
		return 0, nil
	}
	return 1, nil
}

// --- test scaffolding -------------------------------------------------------

const vCaller = "11111111-1111-1111-1111-111111111111"

// q is the standard authenticated target (path + valid collective + caller).
const q = "/v1/ws?collective_id=c0&caller=" + vCaller

func happyWsStore() *fakeWorkspaceStore {
	return &fakeWorkspaceStore{
		resolveWsID:   "w1",
		partnerID:     "p-target",
		createWsID:    "w-new",
		createAgentID: "a-new",
		ownedErr:      pgx.ErrNoRows, // default: caller owns nothing
	}
}

func wsServer(ws workspaceStore, allowed bool) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: allowed},
		workspaces:  ws,
	}
}

// req builds an authed request with caller + collective stamped into context
// exactly as the auth middleware would (ADR-0031).
func req(method, target, body string, paths map[string]string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	ctx := context.WithValue(r.Context(), ctxKeyPartnerID, vCaller)
	ctx = context.WithValue(ctx, ctxKeyCollectiveSlug, "c0")
	return r.WithContext(ctx)
}

// withSlug stamps a verified collective slug into r's context, exactly as the
// auth middleware does for an authenticated request. Tests for
// requireCollective-backed handlers use this instead of a ?collective_id= param,
// which production no longer reads (the tenant comes only from the verified JWT).
func withSlug(r *http.Request, slug string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ctxKeyCollectiveSlug, slug))
}

// suppress unused-import warning
var _ = errors.New
