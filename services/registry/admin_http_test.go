package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleListMembers(t *testing.T) {
	q := "/v1/admin/members?collective_id=c0"

	t.Run("denied without collective:admin → 403", func(t *testing.T) {
		s := aclServer(&fakeACLStore{}, nil, false)
		rec := httptest.NewRecorder()
		s.handleListMembers(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("admin → 200 with members + roles", func(t *testing.T) {
		acl := &fakeACLStore{members: []collectiveMember{
			{ID: "p1", Username: "kai", Roles: []string{"collective.admin"}},
			{ID: "p2", Username: "noor", Roles: []string{}},
		}}
		s := aclServer(acl, nil, true)
		rec := httptest.NewRecorder()
		s.handleListMembers(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got []collectiveMember
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("members = %d, want 2", len(got))
		}
		if got[0].Username != "kai" || len(got[0].Roles) != 1 || got[0].Roles[0] != "collective.admin" {
			t.Errorf("kai row wrong: %+v", got[0])
		}
		if got[1].Username != "noor" || len(got[1].Roles) != 0 {
			t.Errorf("noor should hold no collective role: %+v", got[1])
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		s := aclServer(&fakeACLStore{membersErr: errors.New("db down")}, nil, true)
		rec := httptest.NewRecorder()
		s.handleListMembers(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "query failed") {
			t.Errorf("body = %s", rec.Body.String())
		}
	})

	// ADR-0139 §8: the total is the count of ALL matching members, not the size
	// of this page — memberCount is deliberately larger than the rows returned.
	t.Run("admin → X-Total-Count carries the full member total", func(t *testing.T) {
		acl := &fakeACLStore{
			members:     []collectiveMember{{ID: "p1", Username: "kai"}, {ID: "p2", Username: "noor"}},
			memberCount: 7,
		}
		s := aclServer(acl, nil, true)
		rec := httptest.NewRecorder()
		s.handleListMembers(rec, req(http.MethodGet, q, "", nil))
		if got := rec.Header().Get("X-Total-Count"); got != "7" {
			t.Errorf("X-Total-Count = %q, want 7 (the total, not the page size)", got)
		}
	})

	// A count failure is non-fatal: the list still returns 200, just without the
	// size hint (opt-in metadata, ADR-0139 §8).
	t.Run("count failure degrades — 200 with no X-Total-Count", func(t *testing.T) {
		acl := &fakeACLStore{
			members:        []collectiveMember{{ID: "p1", Username: "kai"}},
			memberCountErr: errors.New("count down"),
		}
		s := aclServer(acl, nil, true)
		rec := httptest.NewRecorder()
		s.handleListMembers(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (count failure must not fail the list)", rec.Code)
		}
		if got := rec.Header().Get("X-Total-Count"); got != "" {
			t.Errorf("X-Total-Count = %q, want absent when the count fails", got)
		}
	})
}

// adminServer wires the stores the admin-console endpoints need behind the
// collective.admin gate (rbac.hasAllowed).
func adminServer(allowed bool, acl aclStore, ch channelStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: allowed},
		acl:         acl,
		channels:    ch,
	}
}

func TestHandleListAdminChannels(t *testing.T) {
	q := "/v1/admin/channels?collective_id=c0"

	t.Run("denied without collective:admin → 403", func(t *testing.T) {
		s := adminServer(false, &fakeACLStore{}, &fakeChannelStore{})
		rec := httptest.NewRecorder()
		s.handleListAdminChannels(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("admin → 200 with routes + health rollup", func(t *testing.T) {
		ch := &fakeChannelStore{collectiveRtes: []CollectiveRoute{
			{ID: "r1", Username: "kai", Adapter: "email", Address: "kai@x.io", Carrier: "c0 mailer", Enabled: true, Delivered: 3, Failed: 1, Pending: 0},
		}}
		s := adminServer(true, &fakeACLStore{}, ch)
		rec := httptest.NewRecorder()
		s.handleListAdminChannels(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got struct {
			Routes []CollectiveRoute `json:"routes"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if len(got.Routes) != 1 || got.Routes[0].Username != "kai" || got.Routes[0].Delivered != 3 {
			t.Errorf("routes = %+v", got.Routes)
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		s := adminServer(true, &fakeACLStore{}, &fakeChannelStore{collectiveErr: errors.New("db down")})
		rec := httptest.NewRecorder()
		s.handleListAdminChannels(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// TestHandleListCollectiveMembers covers the non-admin picker endpoint
// (GET /v1/members) which needs only requireCollective, not the collective:admin gate.
func TestHandleListAdminAudit(t *testing.T) {
	q := "/v1/admin/audit?collective_id=c0"

	t.Run("denied without collective:admin → 403", func(t *testing.T) {
		s := adminServer(false, &fakeACLStore{}, &fakeChannelStore{})
		rec := httptest.NewRecorder()
		s.handleListAdminAudit(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("admin → 200 with audit entries", func(t *testing.T) {
		acl := &fakeACLStore{aclChanges: []aclChangeEntry{
			{AgentID: "a1", AgentName: "Helper", ChangedBy: "kai", Reason: "tighten", ChangedAt: "2026-05-26T10:00:00Z"},
		}}
		s := adminServer(true, acl, &fakeChannelStore{})
		rec := httptest.NewRecorder()
		s.handleListAdminAudit(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Helper") || !strings.Contains(rec.Body.String(), "tighten") {
			t.Errorf("body = %s", rec.Body.String())
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		s := adminServer(true, &fakeACLStore{aclChangesErr: errors.New("db down")}, &fakeChannelStore{})
		rec := httptest.NewRecorder()
		s.handleListAdminAudit(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}
