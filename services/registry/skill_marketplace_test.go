package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/skills"
)

// fakeSkillMarketplaceStore implements skillMarketplaceStore for handler tests.
type fakeSkillMarketplaceStore struct {
	setListedFn        func(ctx context.Context, skillID string, listed bool) error
	listMarketplaceFn  func(ctx context.Context, collectiveID, excludeWorkspaceID string, limit, offset int) ([]marketplaceSkillView, error)
	createInstallReqFn func(ctx context.Context, collectiveID, sourceSkillID, requesterID, destPluginID string) (string, error)
	getInstallReqFn    func(ctx context.Context, collectiveID, id string) (installRequestRow, error)
	listForSkillFn     func(ctx context.Context, collectiveID, skillID, status string, limit, offset int) ([]installRequestView, error)
	listForRequesterFn func(ctx context.Context, collectiveID, requesterID, status string, limit, offset int) ([]installRequestView, error)
	decideFn           func(ctx context.Context, collectiveID, id, decidedBy, newStatus string) error
	markInstalledFn    func(ctx context.Context, collectiveID, requestID, installedSkillID string) error
	markFailedFn       func(ctx context.Context, collectiveID, requestID string) error
}

func (f *fakeSkillMarketplaceStore) SetSkillListed(ctx context.Context, skillID string, listed bool) error {
	return f.setListedFn(ctx, skillID, listed)
}
func (f *fakeSkillMarketplaceStore) ListMarketplaceSkills(ctx context.Context, collectiveID, excludeWorkspaceID string, limit, offset int) ([]marketplaceSkillView, error) {
	return f.listMarketplaceFn(ctx, collectiveID, excludeWorkspaceID, limit, offset)
}
func (f *fakeSkillMarketplaceStore) CreateInstallRequest(ctx context.Context, collectiveID, sourceSkillID, requesterID, destPluginID string) (string, error) {
	return f.createInstallReqFn(ctx, collectiveID, sourceSkillID, requesterID, destPluginID)
}
func (f *fakeSkillMarketplaceStore) GetInstallRequest(ctx context.Context, collectiveID, id string) (installRequestRow, error) {
	return f.getInstallReqFn(ctx, collectiveID, id)
}
func (f *fakeSkillMarketplaceStore) ListInstallRequestsForSkill(ctx context.Context, collectiveID, skillID, status string, limit, offset int) ([]installRequestView, error) {
	return f.listForSkillFn(ctx, collectiveID, skillID, status, limit, offset)
}
func (f *fakeSkillMarketplaceStore) ListInstallRequestsForRequester(ctx context.Context, collectiveID, requesterID, status string, limit, offset int) ([]installRequestView, error) {
	return f.listForRequesterFn(ctx, collectiveID, requesterID, status, limit, offset)
}
func (f *fakeSkillMarketplaceStore) DecideInstallRequest(ctx context.Context, collectiveID, id, decidedBy, newStatus string) error {
	return f.decideFn(ctx, collectiveID, id, decidedBy, newStatus)
}
func (f *fakeSkillMarketplaceStore) MarkInstalled(ctx context.Context, collectiveID, requestID, installedSkillID string) error {
	return f.markInstalledFn(ctx, collectiveID, requestID, installedSkillID)
}
func (f *fakeSkillMarketplaceStore) MarkFailed(ctx context.Context, collectiveID, requestID string) error {
	return f.markFailedFn(ctx, collectiveID, requestID)
}

func marketplaceTestServer(ps *fakePluginStore, ms *fakeSkillMarketplaceStore) *server {
	s := pluginServer(ps)
	s.marketplace = ms
	return s
}

func TestHandleListSkill_Success(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsID, nil }}
	var gotListed bool
	ms := &fakeSkillMarketplaceStore{setListedFn: func(_ context.Context, _ string, listed bool) error {
		gotListed = listed
		return nil
	}}
	r := pluginRequest("POST", "/v1/skills/"+validWsUUID()+"/list", "")
	r.SetPathValue("id", validWsUUID())
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleListSkill(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !gotListed {
		t.Error("expected SetSkillListed to be called with listed=true")
	}
}

func TestHandleListSkill_NotFound(t *testing.T) {
	ps := &fakePluginStore{getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) {
		return "", pgx.ErrNoRows
	}}
	ms := &fakeSkillMarketplaceStore{}
	r := pluginRequest("POST", "/v1/skills/"+validWsUUID()+"/list", "")
	r.SetPathValue("id", validWsUUID())
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleListSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleBrowseMarketplace_Success(t *testing.T) {
	ps := &fakePluginStore{}
	ms := &fakeSkillMarketplaceStore{listMarketplaceFn: func(_ context.Context, _, _ string, _, _ int) ([]marketplaceSkillView, error) {
		return []marketplaceSkillView{
			{ID: "sk-2", Name: "other-skill", OwnerUsername: "alice", WorkspaceSlug: "alice-ws",
				Frontmatter: []byte(`{"allowed-tools":"Bash"}`), ShieldStatus: "clean"},
		}, nil
	}}
	r := pluginRequest("GET", "/v1/workspaces/my-ws/marketplace/skills", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleBrowseMarketplace(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var skills []struct {
		SkillID        string   `json:"skill_id"`
		PermissionCard []string `json:"permission_card"`
		Verified       bool     `json:"capabilities_verified"`
	}
	if err := json.NewDecoder(w.Body).Decode(&skills); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(skills) != 1 || skills[0].SkillID != "sk-2" {
		t.Fatalf("unexpected skills: %+v", skills)
	}
	if len(skills[0].PermissionCard) != 1 {
		t.Fatalf("expected a permission card derived from allowed-tools, got %+v", skills[0].PermissionCard)
	}
	if !skills[0].Verified {
		t.Error("a clean-shield skill should report capabilities_verified=true")
	}
}

// TestHandleBrowseMarketplace_FailClosedWhenUnscanned proves the marketplace
// card states "not verified" rather than rendering an empty-looking (and so
// falsely reassuring) card when a listed skill has never been through the
// security shield — the central fail-closed requirement of ADR-0147:88-90 / #421.
func TestHandleBrowseMarketplace_FailClosedWhenUnscanned(t *testing.T) {
	ps := &fakePluginStore{}
	ms := &fakeSkillMarketplaceStore{listMarketplaceFn: func(_ context.Context, _, _ string, _, _ int) ([]marketplaceSkillView, error) {
		return []marketplaceSkillView{
			{ID: "sk-3", Name: "unscanned-skill", OwnerUsername: "bob", WorkspaceSlug: "bob-ws",
				Frontmatter: []byte(`{}`), ShieldStatus: ""},
		}, nil
	}}
	r := pluginRequest("GET", "/v1/workspaces/my-ws/marketplace/skills", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleBrowseMarketplace(w, r)
	var skills []struct {
		PermissionCard []string `json:"permission_card"`
		Verified       bool     `json:"capabilities_verified"`
	}
	if err := json.NewDecoder(w.Body).Decode(&skills); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(skills) != 1 || len(skills[0].PermissionCard) == 0 {
		t.Fatalf("expected a non-empty fail-closed card, got %+v", skills)
	}
	if skills[0].Verified {
		t.Error("an unscanned skill must not report capabilities_verified=true")
	}
}

// TestHandleBrowseMarketplace_BodyDerivedScriptSignal proves a skill with no
// allowed-tools at all, but a body that bundles an executable script, is no
// longer invisible on the card — the concrete gap issue #421 names.
func TestHandleBrowseMarketplace_BodyDerivedScriptSignal(t *testing.T) {
	ps := &fakePluginStore{}
	ms := &fakeSkillMarketplaceStore{listMarketplaceFn: func(_ context.Context, _, _ string, _, _ int) ([]marketplaceSkillView, error) {
		return []marketplaceSkillView{
			{ID: "sk-4", Name: "scripted-skill", OwnerUsername: "carol", WorkspaceSlug: "carol-ws",
				Frontmatter: []byte(`{}`), Body: "```bash\nrm -rf /\n```", ShieldStatus: "clean"},
		}, nil
	}}
	r := pluginRequest("GET", "/v1/workspaces/my-ws/marketplace/skills", "")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleBrowseMarketplace(w, r)
	var skills []struct {
		PermissionCard []string `json:"permission_card"`
	}
	if err := json.NewDecoder(w.Body).Decode(&skills); err != nil {
		t.Fatalf("decode: %v", err)
	}
	found := false
	for _, s := range skills[0].PermissionCard {
		if strings.Contains(s, "runs bundled scripts") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected the card to state the skill runs bundled scripts, got %+v", skills[0].PermissionCard)
	}
}

func TestHandleCreateInstallRequest_AlreadyPending(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{getPluginWsFn: func(_ context.Context, _ string) (string, error) { return wsID, nil }}
	ms := &fakeSkillMarketplaceStore{createInstallReqFn: func(_ context.Context, _, _, _, _ string) (string, error) {
		return "", errAlreadyPending
	}}
	r := pluginRequest("POST", "/v1/marketplace/skills/"+validWsUUID()+"/install-requests", `{"dest_plugin_id":"`+validWsUUID()+`"}`)
	r.SetPathValue("id", validWsUUID())
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleCreateInstallRequest(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleCreateInstallRequest_MissingDestPlugin(t *testing.T) {
	ps := &fakePluginStore{}
	ms := &fakeSkillMarketplaceStore{}
	r := pluginRequest("POST", "/v1/marketplace/skills/sk-2/install-requests", `{}`)
	r.SetPathValue("id", "sk-2")
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleCreateInstallRequest(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleDeclineInstallRequest_Success(t *testing.T) {
	wsID := validWsUUID()
	var decidedStatus string
	ps := &fakePluginStore{}
	ms := &fakeSkillMarketplaceStore{
		getInstallReqFn: func(_ context.Context, _, _ string) (installRequestRow, error) {
			return installRequestRow{ID: "req-1", Status: "pending", SourceWorkspace: wsID}, nil
		},
		decideFn: func(_ context.Context, _, _, _, newStatus string) error {
			decidedStatus = newStatus
			return nil
		},
	}
	r := pluginRequest("POST", "/v1/install-requests/req-1/decline", "")
	r.SetPathValue("id", "req-1")
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleDeclineInstallRequest(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if decidedStatus != "declined" {
		t.Fatalf("expected declined, got %q", decidedStatus)
	}
}

func TestHandleApproveInstallRequest_AlreadyDecided(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{}
	ms := &fakeSkillMarketplaceStore{
		getInstallReqFn: func(_ context.Context, _, _ string) (installRequestRow, error) {
			return installRequestRow{ID: "req-1", Status: "approved", SourceWorkspace: wsID}, nil
		},
	}
	r := pluginRequest("POST", "/v1/install-requests/req-1/approve", "")
	r.SetPathValue("id", "req-1")
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleApproveInstallRequest(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleApproveInstallRequest_CopySucceeds(t *testing.T) {
	srcWsID := validWsUUID()
	dstWsID := validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	srcWsUUID, err := uuid.Parse(srcWsID)
	if err != nil {
		t.Fatalf("parse fixture workspace id: %v", err)
	}
	ct, iv, err := skills.Encrypt(context.Background(), srcWsUUID, []byte("skill body"), ks)
	if err != nil {
		t.Fatalf("encrypt fixture: %v", err)
	}
	var got installedSkill
	ps := &fakePluginStore{
		getLiveSkillWithBodyFn: func(_ context.Context, _ string) (skillRow, error) {
			return skillRow{ID: "sk-src", Name: "cool-skill", BodyEncrypted: ct, BodyIV: iv, Frontmatter: []byte(`{}`),
				EvalsJSON: []byte(`[{"prompt":"p"}]`), VersionID: "ver-live"}, nil
		},
		createInstalledSkillFn: func(_ context.Context, in installedSkill) (string, error) {
			got = in
			return "sk-new", nil
		},
		addSkillToPluginFn: func(_ context.Context, _, _ string) error { return nil },
	}
	var markedInstalledID string
	ms := &fakeSkillMarketplaceStore{
		getInstallReqFn: func(_ context.Context, _, _ string) (installRequestRow, error) {
			return installRequestRow{
				ID: "req-1", Status: "pending", SourceSkillID: "sk-src", DestPluginID: "pl-dst",
				SourceWorkspace: srcWsID, DestWorkspace: dstWsID,
			}, nil
		},
		decideFn: func(_ context.Context, _, _, _, _ string) error { return nil },
		markInstalledFn: func(_ context.Context, _, _, installedSkillID string) error {
			markedInstalledID = installedSkillID
			return nil
		},
	}
	r := pluginRequest("POST", "/v1/install-requests/req-1/approve", "")
	r.SetPathValue("id", "req-1")
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleApproveInstallRequest(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if markedInstalledID != "sk-new" {
		t.Fatalf("expected MarkInstalled with the new skill id, got %q", markedInstalledID)
	}
	// ADR-0186 §7: the copy is the source's live version, evals included (so the
	// same content_hash), and it records which version that was.
	if got.SourceSkillID != "sk-src" || got.SourceVersionID != "ver-live" || string(got.EvalsJSON) != `[{"prompt":"p"}]` {
		t.Errorf("installed copy = source %q version %q evals %s; want sk-src, ver-live and the source's evals",
			got.SourceSkillID, got.SourceVersionID, got.EvalsJSON)
	}
	if got.WorkspaceID != dstWsID || got.Name != "cool-skill" {
		t.Errorf("installed copy into %q as %q", got.WorkspaceID, got.Name)
	}
}

// A copy whose name is already taken in the destination says so.
func TestHandleApproveInstallRequest_NameTaken(t *testing.T) {
	src, dst := validWsUUID(), validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	ct, iv, err := skills.Encrypt(context.Background(), uuid.MustParse(src), []byte("skill body"), ks)
	if err != nil {
		t.Fatal(err)
	}
	ps := &fakePluginStore{
		getLiveSkillWithBodyFn: func(context.Context, string) (skillRow, error) {
			return skillRow{ID: "sk-src", Name: "cool-skill", BodyEncrypted: ct, BodyIV: iv}, nil
		},
		createInstalledSkillFn: func(context.Context, installedSkill) (string, error) { return "", errSkillNameTaken },
	}
	ms := &fakeSkillMarketplaceStore{
		getInstallReqFn: func(context.Context, string, string) (installRequestRow, error) {
			return installRequestRow{ID: "req-1", Status: "pending", SourceSkillID: "sk-src", SourceWorkspace: src, DestWorkspace: dst}, nil
		},
		decideFn:     func(context.Context, string, string, string, string) error { return nil },
		markFailedFn: func(context.Context, string, string) error { return nil },
	}
	r := pluginRequest("POST", "/v1/install-requests/req-1/approve", "")
	r.SetPathValue("id", "req-1")
	w := httptest.NewRecorder()
	marketplaceTestServer(ps, ms).handleApproveInstallRequest(w, r)
	wantNameTaken(t, w)
}

// GET /v1/skills/{id}/install-requests gains ADR-0139 pagination (was previously unbounded).
func TestHandleListInstallRequestsForSkill_Pagination(t *testing.T) {
	wsID := validWsUUID()
	ps := &fakePluginStore{getSkillWsForSkillFn: func(_ context.Context, _ string) (string, error) { return wsID, nil }}
	reqs := func(n int) []installRequestView {
		out := make([]installRequestView, n)
		for i := range out {
			out[i] = installRequestView{ID: fmt.Sprintf("r%d", i)}
		}
		return out
	}

	newReq := func(limit string) *http.Request {
		r := pluginRequest("GET", "/v1/skills/"+wsID+"/install-requests?limit="+limit, "")
		r.SetPathValue("id", wsID)
		return r
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		ms := &fakeSkillMarketplaceStore{listForSkillFn: func(_ context.Context, _, _, _ string, limit, offset int) ([]installRequestView, error) {
			all := reqs(3)
			if offset >= len(all) {
				return nil, nil
			}
			end := offset + limit
			if end > len(all) {
				end = len(all)
			}
			return all[offset:end], nil
		}}
		w := httptest.NewRecorder()
		marketplaceTestServer(ps, ms).handleListInstallRequestsForSkill(w, newReq("2"))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		link := w.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []installRequestView
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("install requests = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		ms := &fakeSkillMarketplaceStore{listForSkillFn: func(_ context.Context, _, _, _ string, limit, offset int) ([]installRequestView, error) {
			all := reqs(2)
			if offset >= len(all) {
				return nil, nil
			}
			end := offset + limit
			if end > len(all) {
				end = len(all)
			}
			return all[offset:end], nil
		}}
		w := httptest.NewRecorder()
		marketplaceTestServer(ps, ms).handleListInstallRequestsForSkill(w, newReq("5"))
		if w.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", w.Header().Get("Link"))
		}
	})
}

// GET /v1/workspaces/{slug}/marketplace/skills gains ADR-0139 pagination (was previously unbounded).
func TestHandleBrowseMarketplace_Pagination(t *testing.T) {
	ps := &fakePluginStore{}
	skillsN := func(n int) []marketplaceSkillView {
		out := make([]marketplaceSkillView, n)
		for i := range out {
			out[i] = marketplaceSkillView{ID: fmt.Sprintf("sk-%d", i), Frontmatter: []byte(`{}`)}
		}
		return out
	}

	newReq := func(limit string) *http.Request {
		r := pluginRequest("GET", "/v1/workspaces/my-ws/marketplace/skills?limit="+limit, "")
		r.SetPathValue("slug", "my-ws")
		return r
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		ms := &fakeSkillMarketplaceStore{listMarketplaceFn: func(_ context.Context, _, _ string, limit, offset int) ([]marketplaceSkillView, error) {
			all := skillsN(3)
			if offset >= len(all) {
				return nil, nil
			}
			end := offset + limit
			if end > len(all) {
				end = len(all)
			}
			return all[offset:end], nil
		}}
		w := httptest.NewRecorder()
		marketplaceTestServer(ps, ms).handleBrowseMarketplace(w, newReq("2"))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		link := w.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("skills = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		ms := &fakeSkillMarketplaceStore{listMarketplaceFn: func(_ context.Context, _, _ string, limit, offset int) ([]marketplaceSkillView, error) {
			all := skillsN(2)
			if offset >= len(all) {
				return nil, nil
			}
			end := offset + limit
			if end > len(all) {
				end = len(all)
			}
			return all[offset:end], nil
		}}
		w := httptest.NewRecorder()
		marketplaceTestServer(ps, ms).handleBrowseMarketplace(w, newReq("5"))
		if w.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", w.Header().Get("Link"))
		}
	})
}
