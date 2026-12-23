// acl_handlers_test.go — handler tests for ACL + member endpoints.
// Shared test infra (fakeACLStore, aclServer, vAgent) is in acl_helpers_test.go.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// --- handleListMembers (admin) ------------------------------------------------

func TestHandleListMembersPagination(t *testing.T) {
	m1 := collectiveMember{ID: "p1", Username: "alice"}

	t.Run("store error → 500", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{membersErr: errors.New("boom")}, rbac: &fakeRBAC{hasAllowed: true}}
		rec := httptest.NewRecorder()
		s.handleListMembers(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("results fit within limit → no Link header", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{members: []collectiveMember{m1}}, rbac: &fakeRBAC{hasAllowed: true}}
		rec := httptest.NewRecorder()
		s.handleListMembers(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if link := rec.Header().Get("Link"); link != "" {
			t.Errorf("Link header present on last page: %q", link)
		}
	})
	t.Run("store returns limit+1 rows → Link rel=next, only limit returned", func(t *testing.T) {
		// limit defaults to 50; supply 51 rows to trigger the next-page link.
		rows := make([]collectiveMember, 51)
		for i := range rows {
			rows[i] = m1
		}
		s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, acl: &fakeACLStore{members: rows}, rbac: &fakeRBAC{hasAllowed: true}}
		rec := httptest.NewRecorder()
		s.handleListMembers(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if link := rec.Header().Get("Link"); link == "" {
			t.Error("Link header absent on page with more results")
		}
		var got []collectiveMember
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 50 {
			t.Errorf("body rows = %d, want 50 (limit)", len(got))
		}
	})
}

// --- handleListAgentACLs ----------------------------------------------------

func TestHandleListAgentACLs(t *testing.T) {
	ws := &fakeWorkspaceStore{agentWsID: "w1"}
	idPath := map[string]string{"id": vAgent}

	t.Run("invalid agent_id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, ws, true).handleListAgentACLs(rec, req(http.MethodGet, q, "", map[string]string{"id": "nope"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("agent not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, &fakeWorkspaceStore{agentWsErr: pgx.ErrNoRows}, true).handleListAgentACLs(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("ws lookup error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, &fakeWorkspaceStore{agentWsErr: errors.New("boom")}, true).handleListAgentACLs(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, ws, false).handleListAgentACLs(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{aclsErr: errors.New("boom")}, ws, true).handleListAgentACLs(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{acls: []aclRow{{Subject: "open", Level: "full"}}}, ws, true).handleListAgentACLs(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handlePutAgentACLs -----------------------------------------------------

func TestHandlePutAgentACLs(t *testing.T) {
	ws := &fakeWorkspaceStore{agentWsID: "w1"}
	idPath := map[string]string{"id": vAgent}
	good := `{"acls":[{"subject":"open","level":"full"}],"reason":"opening up"}`

	t.Run("not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, &fakeWorkspaceStore{agentWsErr: pgx.ErrNoRows}, true).handlePutAgentACLs(rec, req(http.MethodPut, q, good, idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, ws, false).handlePutAgentACLs(rec, req(http.MethodPut, q, good, idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, ws, true).handlePutAgentACLs(rec, req(http.MethodPut, q, "{bad", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("invalid subject → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, ws, true).handlePutAgentACLs(rec, req(http.MethodPut, q, `{"acls":[{"subject":"bogus","level":"full"}]}`, idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("invalid level → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, ws, true).handlePutAgentACLs(rec, req(http.MethodPut, q, `{"acls":[{"subject":"open","level":"maybe"}]}`, idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("over the cardinality limit → 422, store never called", func(t *testing.T) {
		rows := make([]string, maxACLEntriesPerAgent+1)
		for i := range rows {
			rows[i] = `{"subject":"partner:` + vAgent + `","level":"full"}`
		}
		body := `{"acls":[` + strings.Join(rows, ",") + `]}`
		acl := &fakeACLStore{}
		rec := httptest.NewRecorder()
		aclServer(acl, ws, true).handlePutAgentACLs(rec, req(http.MethodPut, q, body, idPath))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		if acl.replacedACLs != nil {
			t.Errorf("store.ReplaceACLs must not be called when over the limit, got %+v", acl.replacedACLs)
		}
	})
	t.Run("snapshot error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{aclsErr: errors.New("boom")}, ws, true).handlePutAgentACLs(rec, req(http.MethodPut, q, good, idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("replace error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{replaceErr: errors.New("boom")}, ws, true).handlePutAgentACLs(rec, req(http.MethodPut, q, good, idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 and store got rows + reason + actor", func(t *testing.T) {
		acl := &fakeACLStore{acls: []aclRow{{Subject: "open", Level: "denied"}}}
		rec := httptest.NewRecorder()
		aclServer(acl, ws, true).handlePutAgentACLs(rec, req(http.MethodPut, q, good, idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if len(acl.replacedACLs) != 1 || acl.replacedACLs[0].Level != "full" {
			t.Errorf("replaced acls = %+v", acl.replacedACLs)
		}
		if acl.replacedReason != "opening up" || acl.replacedBy != vCaller {
			t.Errorf("reason=%q by=%q", acl.replacedReason, acl.replacedBy)
		}
		// before-snapshot must be the prior state the store will audit
		if len(acl.replacedBefore) != 1 || acl.replacedBefore[0].Level != "denied" {
			t.Errorf("before = %+v", acl.replacedBefore)
		}
	})
}

// --- handlePreviewACLs ------------------------------------------------------

func TestHandlePreviewACLs(t *testing.T) {
	ws := &fakeWorkspaceStore{}
	idPath := map[string]string{"id": vAgent}
	meta := func() *fakeACLStore { return &fakeACLStore{owner: "o1", wsID: "w1"} }
	body := `{"acls":[{"subject":"open","level":"full"}]}`

	t.Run("agent not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{metaErr: pgx.ErrNoRows}, ws, true).handlePreviewACLs(rec, req(http.MethodPost, q, body, idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), ws, false).handlePreviewACLs(rec, req(http.MethodPost, q, body, idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), ws, true).handlePreviewACLs(rec, req(http.MethodPost, q, "{bad", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("load current error → 500", func(t *testing.T) {
		m := meta()
		m.aclRowsErr = errors.New("boom")
		rec := httptest.NewRecorder()
		aclServer(m, ws, true).handlePreviewACLs(rec, req(http.MethodPost, q, body, idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("partner list error → 500", func(t *testing.T) {
		m := meta()
		m.partnersErr = errors.New("boom")
		rec := httptest.NewRecorder()
		aclServer(m, ws, true).handlePreviewACLs(rec, req(http.MethodPost, q, body, idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		m := meta()
		m.partners = []partnerRef{{ID: "p1", Username: "alice"}}
		rec := httptest.NewRecorder()
		aclServer(m, ws, true).handlePreviewACLs(rec, req(http.MethodPost, q, body, idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handleEffectiveACLs ----------------------------------------------------

func TestHandleEffectiveACLs(t *testing.T) {
	ws := &fakeWorkspaceStore{}
	idPath := map[string]string{"id": vAgent}
	meta := func() *fakeACLStore { return &fakeACLStore{owner: "o1", wsID: "w1"} }

	t.Run("not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{metaErr: pgx.ErrNoRows}, ws, true).handleEffectiveACLs(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), ws, false).handleEffectiveACLs(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("acl load error → 500", func(t *testing.T) {
		m := meta()
		m.aclRowsErr = errors.New("boom")
		rec := httptest.NewRecorder()
		aclServer(m, ws, true).handleEffectiveACLs(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), ws, true).handleEffectiveACLs(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handleACLHistory -------------------------------------------------------

func TestHandleACLHistory(t *testing.T) {
	ws := &fakeWorkspaceStore{}
	idPath := map[string]string{"id": vAgent}
	meta := func() *fakeACLStore { return &fakeACLStore{owner: "o1", wsID: "w1"} }

	t.Run("not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{metaErr: pgx.ErrNoRows}, ws, true).handleACLHistory(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), ws, false).handleACLHistory(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("history error → 500", func(t *testing.T) {
		m := meta()
		m.historyErr = errors.New("boom")
		rec := httptest.NewRecorder()
		aclServer(m, ws, true).handleACLHistory(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), ws, true).handleACLHistory(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// GET /v1/agents/{id}/acls/history gains ADR-0139 pagination (was previously
// hardcoded LIMIT 200 with no Link header).
func TestHandleACLHistory_Pagination(t *testing.T) {
	ws := &fakeWorkspaceStore{}
	idPath := map[string]string{"id": vAgent}
	entries := func(n int) []historyEntry {
		out := make([]historyEntry, n)
		for i := range out {
			out[i] = historyEntry{ID: fmt.Sprintf("c%d", i)}
		}
		return out
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		m := &fakeACLStore{owner: "o1", wsID: "w1", history: entries(3)}
		rec := httptest.NewRecorder()
		aclServer(m, ws, true).handleACLHistory(rec, req(http.MethodGet, q+"&limit=2", "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []historyEntry
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("history = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		m := &fakeACLStore{owner: "o1", wsID: "w1", history: entries(2)}
		rec := httptest.NewRecorder()
		aclServer(m, ws, true).handleACLHistory(rec, req(http.MethodGet, q+"&limit=5", "", idPath))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})
}

// --- handleAccessTest -------------------------------------------------------

func TestHandleAccessTest(t *testing.T) {
	idPath := map[string]string{"id": vAgent}
	meta := func() *fakeACLStore { return &fakeACLStore{owner: "o1", wsID: "w1"} }
	const testCaller = "33333333-3333-3333-3333-333333333333"

	t.Run("not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{metaErr: pgx.ErrNoRows}, &fakeWorkspaceStore{}, true).handleAccessTest(rec, req(http.MethodPost, q, `{"caller":"`+testCaller+`"}`, idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), &fakeWorkspaceStore{}, false).handleAccessTest(rec, req(http.MethodPost, q, `{"caller":"`+testCaller+`"}`, idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), &fakeWorkspaceStore{}, true).handleAccessTest(rec, req(http.MethodPost, q, "{bad", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("caller_username not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{partnerErr: pgx.ErrNoRows}
		aclServer(meta(), ws, true).handleAccessTest(rec, req(http.MethodPost, q, `{"caller_username":"ghost"}`, idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("missing caller → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), &fakeWorkspaceStore{}, true).handleAccessTest(rec, req(http.MethodPost, q, `{}`, idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("caller not a uuid → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(meta(), &fakeWorkspaceStore{}, true).handleAccessTest(rec, req(http.MethodPost, q, `{"caller":"nope"}`, idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("acl load error → 500", func(t *testing.T) {
		m := meta()
		m.aclRowsErr = errors.New("boom")
		rec := httptest.NewRecorder()
		aclServer(m, &fakeWorkspaceStore{}, true).handleAccessTest(rec, req(http.MethodPost, q, `{"caller":"`+testCaller+`"}`, idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success via caller_username → 200", func(t *testing.T) {
		m := meta()
		m.aclRows = []ACLRow{{Subject: "open", Level: "full"}}
		ws := &fakeWorkspaceStore{partnerID: testCaller}
		rec := httptest.NewRecorder()
		aclServer(m, ws, true).handleAccessTest(rec, req(http.MethodPost, q, `{"caller_username":"alice"}`, idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := decodeBody(t, rec)
		if body["allowed"] != true {
			t.Errorf("allowed = %v, want true", body["allowed"])
		}
	})
}
