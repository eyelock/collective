package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Four real call sites were silently dropping rows past the first page:
// their registry/gateway endpoint IS paginated (httpx.ParseLimitOffset) but
// the web handler did a single unparameterized fetch with no Link-header
// follow-through. Each test here registers a genuine TWO-page sequence (via
// onNextPage, seam_test.go) and asserts a row that only exists on page 2
// actually reaches the rendered page — the exact failure mode the old code
// had with no error, no indication, nothing.

func TestHandleNominations_FollowsPastFirstPage(t *testing.T) {
	reg := newFake().
		onList(http.MethodGet, "/v1/nominations", http.StatusOK,
			`[{"nomination_id":"pn1","associate_username":"page-one-row","nominated_by_username":"alice","status":"pending"}]`,
			`</v1/nominations?status=pending&limit=1&offset=1>; rel="next"`).
		onNextPage(http.MethodGet, "/v1/nominations?status=pending&limit=1&offset=1", http.StatusOK,
			`[{"nomination_id":"pn2","associate_username":"page-two-row","nominated_by_username":"bob","status":"pending"}]`, "").
		onList(http.MethodGet, "/v1/ownership-transfers", http.StatusOK, `[]`, "")
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleNominations(rec, ctxReq(http.MethodGet, "/nominations", "", nil))

	body := rec.Body.String()
	if !strings.Contains(body, "page-one-row") {
		t.Errorf("page 1's row missing entirely")
	}
	if !strings.Contains(body, "page-two-row") {
		t.Errorf("page 2's row silently dropped — this is the exact bug: a pending-nominations queue past the default page size lost rows off the bottom with no error")
	}
}

func TestHandleAgentOwnershipTransfers_FollowsPastFirstPage(t *testing.T) {
	reg := newFake().
		onList(http.MethodGet, "/v1/nominations", http.StatusOK, `[]`, "").
		onList(http.MethodGet, "/v1/ownership-transfers", http.StatusOK,
			`[{"nomination_id":"an1","agent_name":"page-one-agent","is_template":false,"nominated_by_username":"alice","status":"pending"}]`,
			`</v1/ownership-transfers?status=pending&limit=1&offset=1>; rel="next"`).
		onNextPage(http.MethodGet, "/v1/ownership-transfers?status=pending&limit=1&offset=1", http.StatusOK,
			`[{"nomination_id":"an2","agent_name":"page-two-agent","is_template":false,"nominated_by_username":"bob","status":"pending"}]`, "")
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleNominations(rec, ctxReq(http.MethodGet, "/nominations", "", nil))

	body := rec.Body.String()
	if !strings.Contains(body, "page-one-agent") {
		t.Errorf("page 1's row missing entirely")
	}
	if !strings.Contains(body, "page-two-agent") {
		t.Errorf("page 2's row silently dropped — the agent ownership-transfer queue lost rows off the bottom with no error")
	}
}

func TestHandleMarketplaceRequests_FollowsPastFirstPage(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/workspaces/ws1/skills", http.StatusOK,
			`{"skills":[{"id":"sk-1","name":"listed-skill","listed":true}]}`).
		onList(http.MethodGet, "/v1/skills/sk-1/install-requests", http.StatusOK,
			`[{"request_id":"req-1","requester_username":"page-one-requester","created_at":"2026-07-01T00:00:00Z"}]`,
			`</v1/skills/sk-1/install-requests?status=pending&limit=1&offset=1>; rel="next"`).
		onNextPage(http.MethodGet, "/v1/skills/sk-1/install-requests?status=pending&limit=1&offset=1", http.StatusOK,
			`[{"request_id":"req-2","requester_username":"page-two-requester","created_at":"2026-07-02T00:00:00Z"}]`, "")
	s := newTestServer(t, reg, nil, nil)

	r := ctxReq(http.MethodGet, "/workspaces/ws1/marketplace/requests", "", map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleMarketplaceRequests(w, r)

	body := w.Body.String()
	if !strings.Contains(body, "page-one-requester") {
		t.Errorf("page 1's row missing entirely")
	}
	if !strings.Contains(body, "page-two-requester") {
		t.Errorf("page 2's row silently dropped — a skill with more than one page of pending install-requests lost rows off the bottom with no error")
	}
}

// The 4th instance of the same bug: the agent detail page's inline review
// banner (pendingNominationReview, handlers_agent_context.go) scans the
// ownership-transfer queue for THIS agent's own pending nomination. If that
// nomination happens to sit on page 2, the admin reviewing the agent would
// see no review banner at all — not an error, just silently absent, exactly
// as if nothing were pending.
func TestPendingNominationReview_FindsRowOnSecondPage(t *testing.T) {
	reg := agentContextFixture().
		onList(http.MethodGet, "/v1/ownership-transfers", http.StatusOK,
			`[{"nomination_id":"an0","agent_id":"ag-9","agent_name":"other-bot","is_template":true,"nominated_by_username":"bob","rationale":"unrelated","status":"pending"}]`,
			`</v1/ownership-transfers?status=pending&limit=1&offset=1>; rel="next"`).
		onNextPage(http.MethodGet, "/v1/ownership-transfers?status=pending&limit=1&offset=1", http.StatusOK,
			`[{"nomination_id":"an1","agent_id":"ag-1","agent_name":"site-photos","is_template":false,"nominated_by_username":"kai","rationale":"page two review","status":"pending"}]`, "")
	s := newTestServer(t, reg, agentContextGateway(), nil)

	rec := httptest.NewRecorder()
	s.handleAgentContextPage(rec, ctxReq(http.MethodGet, "/agents/kai/site-photos?from=nominations", "",
		map[string]string{"owner": "kai", "name": "site-photos"}))

	body := rec.Body.String()
	if !strings.Contains(body, "Reviewing for collective ownership") || !strings.Contains(body, "page two review") {
		t.Errorf("review banner for a page-2 nomination silently missing — this agent DOES have a pending nomination, the admin should see it")
	}
}
