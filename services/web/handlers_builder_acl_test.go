package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const tACLMemberUUID = "11111111-1111-1111-1111-111111111111"

// aclSubjectChoices turns /v1/members into name-picker options whose VALUE is
// the canonical subject the registry validates (open / collective /
// partner:<uuid>) and whose LABEL is the username — no UUID is ever shown, and
// no free-typed "partner:<username>" token can reach the draft.
func TestACLSubjectChoices_NamePickerCanonicalValues(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"`+tACLMemberUUID+`","username":"sam"}]`)
	s := newTestServer(t, reg, nil, nil)

	opts, display := s.aclSubjectChoices(context.Background(), testSession())

	want := map[string]string{"open": "", "collective": "", "partner:" + tACLMemberUUID: "sam"}
	got := map[string]string{}
	for _, o := range opts {
		got[o.Value] = o.Label
	}
	for v := range want {
		if _, ok := got[v]; !ok {
			t.Errorf("missing subject option %q in %v", v, got)
		}
	}
	// The member option carries the canonical partner:<uuid> as its value but
	// shows the username — the UUID is never the label.
	if got["partner:"+tACLMemberUUID] != "sam" {
		t.Errorf("member option label = %q, want username 'sam'", got["partner:"+tACLMemberUUID])
	}
	if display["partner:"+tACLMemberUUID] != "sam" {
		t.Errorf("display map should resolve partner:<uuid> -> username for read-back")
	}
}

// A member picked by name submits its canonical partner:<uuid> subject, which is
// what the wizard stores in the draft — not the free-typed "partner:<username>"
// that silently never resolved (the Track-A bug this fix closes).
func TestBuilderStep4_StoresCanonicalSubject(t *testing.T) {
	reg := newFake().on(http.MethodPatch, "/v1/agent-drafts/d1", http.StatusOK, `{}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()

	s.handleBuilderStepSave(rec, ctxReq(http.MethodPost, "/workspace/agents/new/d1/step/4",
		"acl_subject=partner:"+tACLMemberUUID+"&acl_level=full",
		map[string]string{"slug": "kai", "draft_id": "d1", "step": "4"}))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect to next step, got %d: %s", rec.Code, rec.Body.String())
	}
	patch := reg.lastTo(http.MethodPatch, "/v1/agent-drafts/d1")
	if patch == nil {
		t.Fatal("expected a PATCH to persist the draft")
	}
	if !strings.Contains(string(patch.body), "partner:"+tACLMemberUUID) {
		t.Errorf("draft should store the canonical subject; body = %s", patch.body)
	}
}

// A free-typed username (the old "partner:<username>" trap) is rejected rather
// than stored as a dead, never-matching ACL row.
func TestBuilderStep4_RejectsNonCanonicalSubject(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/agent-drafts/d1", http.StatusOK, `{"draft":{}}`).
		on(http.MethodGet, "/v1/members", http.StatusOK,
			`[{"partner_id":"`+tACLMemberUUID+`","username":"sam"}]`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()

	s.handleBuilderStepSave(rec, ctxReq(http.MethodPost, "/workspace/agents/new/d1/step/4",
		"acl_subject=sam&acl_level=full",
		map[string]string{"slug": "kai", "draft_id": "d1", "step": "4"}))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected a 200 re-render with an error, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Pick a member") {
		t.Errorf("expected the access-row error message; body = %s", rec.Body.String())
	}
	if reg.lastTo(http.MethodPatch, "/v1/agent-drafts/d1") != nil {
		t.Errorf("a non-canonical subject must not be persisted to the draft")
	}
}
