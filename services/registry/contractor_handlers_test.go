// contractor_handlers_test.go — handler tests for contractor-network endpoints.
// Shared fakes and scaffolding (fakeNetworkStore, cnFakes, happyFakes, etc.) are in contractor_fakes_test.go.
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

// --- network ----------------------------------------------------------------

func TestHandleNetwork(t *testing.T) {
	t.Run("list 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleListNetwork(rec, req(http.MethodGet, q, "", map[string]string{"slug": "sam"}))
		assertCode(t, rec, 200)
	})
	t.Run("annotate 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleAnnotateEdge(rec, req(http.MethodPatch, q, `{"annotation":"solid florist"}`, edgePaths("e1")))
		assertCode(t, rec, 200)
	})
	t.Run("annotate edge not found 404", func(t *testing.T) {
		f := happyFakes()
		f.net.edgeErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		f.server(true).handleAnnotateEdge(rec, req(http.MethodPatch, q, `{"annotation":"x"}`, edgePaths("nope")))
		assertCode(t, rec, 404)
	})
	t.Run("remove associate 200 (cascade)", func(t *testing.T) {
		f := happyFakes()
		f.net.revokedShares = 2
		rec := httptest.NewRecorder()
		f.server(true).handleRemoveFromNetwork(rec, req(http.MethodDelete, q, "", edgePaths("e1")))
		assertCode(t, rec, 200)
		if !strings.Contains(rec.Body.String(), `"revoked_shares":2`) {
			t.Errorf("expected revoked_shares in body, got %s", rec.Body.String())
		}
	})
	t.Run("remove denied 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(false).handleRemoveFromNetwork(rec, req(http.MethodDelete, q, "", edgePaths("e1")))
		assertCode(t, rec, 403)
	})
	t.Run("remove store error 500", func(t *testing.T) {
		f := happyFakes()
		f.net.removeErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handleRemoveFromNetwork(rec, req(http.MethodDelete, q, "", edgePaths("e1")))
		assertCode(t, rec, 500)
	})
}

// #600 — /v1/workspaces/{slug}/network gains ADR-0139 pagination.
func TestHandleNetwork_Pagination(t *testing.T) {
	slug := map[string]string{"slug": "sam"}
	entries := func(n int) []networkEntry {
		out := make([]networkEntry, n)
		for i := range out {
			out[i] = networkEntry{EdgeID: fmt.Sprintf("e%d", i), MemberUsername: fmt.Sprintf("u%d", i), Tier: "associate", Status: "active"}
		}
		return out
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		f := happyFakes()
		f.net.list = entries(3)
		rec := httptest.NewRecorder()
		f.server(true).handleListNetwork(rec, req(http.MethodGet, q+"&limit=2", "", slug))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []networkEntry
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("network = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		f := happyFakes()
		f.net.list = entries(2)
		rec := httptest.NewRecorder()
		f.server(true).handleListNetwork(rec, req(http.MethodGet, q+"&limit=5", "", slug))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})

	t.Run("X-Total-Count rides the response, independent of page size", func(t *testing.T) {
		f := happyFakes()
		f.net.list = entries(2)
		f.net.total = 47
		rec := httptest.NewRecorder()
		f.server(true).handleListNetwork(rec, req(http.MethodGet, q+"&limit=2", "", slug))
		if got := rec.Header().Get("X-Total-Count"); got != "47" {
			t.Errorf("X-Total-Count = %q, want 47", got)
		}
	})

	t.Run("count failure degrades — 200 with no X-Total-Count", func(t *testing.T) {
		f := happyFakes()
		f.net.countErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handleListNetwork(rec, req(http.MethodGet, q, "", slug))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (count failure is soft)", rec.Code)
		}
		if got := rec.Header().Get("X-Total-Count"); got != "" {
			t.Errorf("X-Total-Count = %q, want absent when the count fails", got)
		}
	})
}

func TestHandleMyIntroducer(t *testing.T) {
	t.Run("200 with introducer", func(t *testing.T) {
		f := happyFakes()
		f.net.introducer = introducerView{Username: "alice", DisplayName: "Alice", Since: "2026-01-01T00:00:00Z"}
		rec := httptest.NewRecorder()
		f.server(true).handleMyIntroducer(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 200)
		if !strings.Contains(rec.Body.String(), "alice") {
			t.Errorf("expected introducer username, got %s", rec.Body.String())
		}
	})
	t.Run("404 when no inbound edge", func(t *testing.T) {
		f := happyFakes()
		f.net.introducerErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		f.server(true).handleMyIntroducer(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 404)
	})
}

// --- contractor cards -------------------------------------------------------

func TestHandleCards(t *testing.T) {
	slug := map[string]string{"slug": "sam"}
	t.Run("list 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleListCards(rec, req(http.MethodGet, q, "", slug))
		assertCode(t, rec, 200)
	})
	t.Run("create 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleCreateCard(rec, req(http.MethodPost, q, `{"name":"Dev the florist","skills":["floristry"]}`, slug))
		assertCode(t, rec, 200)
	})
	t.Run("create blank name 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleCreateCard(rec, req(http.MethodPost, q, `{"name":"  "}`, slug))
		assertCode(t, rec, 400)
	})
	t.Run("create denied 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(false).handleCreateCard(rec, req(http.MethodPost, q, `{"name":"Dev"}`, slug))
		assertCode(t, rec, 403)
	})
	t.Run("update 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleUpdateCard(rec, req(http.MethodPatch, q, `{"name":"Dev v2"}`, cardPaths("card1")))
		assertCode(t, rec, 200)
	})
	t.Run("update unknown card 404", func(t *testing.T) {
		f := happyFakes()
		f.card.byIDErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		f.server(true).handleUpdateCard(rec, req(http.MethodPatch, q, `{"name":"x"}`, cardPaths("nope")))
		assertCode(t, rec, 404)
	})
	t.Run("delete 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleDeleteCard(rec, req(http.MethodDelete, q, "", cardPaths("card1")))
		assertCode(t, rec, 200)
	})
	t.Run("delete nothing 404", func(t *testing.T) {
		f := happyFakes()
		f.card.deleted = 0
		rec := httptest.NewRecorder()
		f.server(true).handleDeleteCard(rec, req(http.MethodDelete, q, "", cardPaths("card1")))
		assertCode(t, rec, 404)
	})
}

// #600 — /v1/workspaces/{slug}/cards gains ADR-0139 pagination.
func TestHandleCards_Pagination(t *testing.T) {
	slug := map[string]string{"slug": "sam"}
	cards := func(n int) []cardView {
		out := make([]cardView, n)
		for i := range out {
			out[i] = cardView{ID: fmt.Sprintf("c%d", i), Name: fmt.Sprintf("Card %d", i), Status: cardStatusActive}
		}
		return out
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		f := happyFakes()
		f.card.list = cards(3)
		rec := httptest.NewRecorder()
		f.server(true).handleListCards(rec, req(http.MethodGet, q+"&limit=2", "", slug))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []cardView
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("cards = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		f := happyFakes()
		f.card.list = cards(2)
		rec := httptest.NewRecorder()
		f.server(true).handleListCards(rec, req(http.MethodGet, q+"&limit=5", "", slug))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})

	t.Run("X-Total-Count rides the response, independent of page size", func(t *testing.T) {
		f := happyFakes()
		f.card.list = cards(2)
		f.card.total = 47
		rec := httptest.NewRecorder()
		f.server(true).handleListCards(rec, req(http.MethodGet, q+"&limit=2", "", slug))
		if got := rec.Header().Get("X-Total-Count"); got != "47" {
			t.Errorf("X-Total-Count = %q, want 47", got)
		}
	})

	t.Run("count failure degrades — 200 with no X-Total-Count", func(t *testing.T) {
		f := happyFakes()
		f.card.countErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handleListCards(rec, req(http.MethodGet, q, "", slug))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (count failure is soft)", rec.Code)
		}
		if got := rec.Header().Get("X-Total-Count"); got != "" {
			t.Errorf("X-Total-Count = %q, want absent when the count fails", got)
		}
	})
}

// --- profiles ---------------------------------------------------------------

func TestHandleProfiles(t *testing.T) {
	uname := map[string]string{"username": "dana"}
	t.Run("get 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleGetProfile(rec, req(http.MethodGet, q, "", uname))
		assertCode(t, rec, 200)
	})
	t.Run("put self 200", func(t *testing.T) {
		// caller (vCaller) must equal the resolved partner — happyWsStore returns
		// "p-target"; override resolver via a workspaces store whose partner = caller.
		s := happyFakes().server(true)
		s.workspaces = &fakeWorkspaceStore{resolveWsID: "w1", partnerID: vCaller}
		rec := httptest.NewRecorder()
		s.handlePutProfile(rec, req(http.MethodPut, q, `{"availability":"available","skills":["Go"]}`, uname))
		assertCode(t, rec, 200)
	})
	t.Run("put not-self 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handlePutProfile(rec, req(http.MethodPut, q, `{"availability":"available"}`, uname))
		assertCode(t, rec, 403)
	})
}

// --- concierge settings (ADR-0167) -------------------------------------------

func TestHandleConciergeSettings(t *testing.T) {
	t.Run("get 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleGetConciergeSettings(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 200)
		if !strings.Contains(rec.Body.String(), "hi") {
			t.Errorf("expected the bio in the response, got %s", rec.Body.String())
		}
	})
	t.Run("get not found 404", func(t *testing.T) {
		f := happyFakes()
		f.cs.getErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		f.server(true).handleGetConciergeSettings(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 404)
	})
	t.Run("get store error 500", func(t *testing.T) {
		f := happyFakes()
		f.cs.getErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handleGetConciergeSettings(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 500)
	})
	t.Run("put 200 — self, always (caller-derived, no username param)", func(t *testing.T) {
		f := happyFakes()
		rec := httptest.NewRecorder()
		f.server(true).handlePutConciergeSettings(rec, req(http.MethodPut, q, `{"system_prompt":"Be terse.","context_cache_ttl_seconds":120}`, nil))
		assertCode(t, rec, 200)
		if f.cs.putCall.partnerID != vCaller {
			t.Errorf("upsert partnerID = %q, want caller %q", f.cs.putCall.partnerID, vCaller)
		}
		if f.cs.putCall.systemPrompt != "Be terse." || f.cs.putCall.ttl != 120 {
			t.Errorf("got %+v", f.cs.putCall)
		}
	})
	t.Run("put invalid ttl 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handlePutConciergeSettings(rec, req(http.MethodPut, q, `{"system_prompt":"x","context_cache_ttl_seconds":99999}`, nil))
		assertCode(t, rec, 400)
	})
	t.Run("put invalid JSON 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handlePutConciergeSettings(rec, req(http.MethodPut, q, `not json`, nil))
		assertCode(t, rec, 400)
	})
	t.Run("put store error 500", func(t *testing.T) {
		f := happyFakes()
		f.cs.putErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handlePutConciergeSettings(rec, req(http.MethodPut, q, `{"system_prompt":"x"}`, nil))
		assertCode(t, rec, 500)
	})
}

// --- messages ---------------------------------------------------------------

func TestHandleMessages(t *testing.T) {
	t.Run("post 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handlePostMessage(rec, req(http.MethodPost, q, `{"body":"hi dana"}`, edgePaths("e1")))
		assertCode(t, rec, 200)
	})
	t.Run("list 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleListMessages(rec, req(http.MethodGet, q, "", edgePaths("e1")))
		assertCode(t, rec, 200)
	})
	t.Run("non-participant 403", func(t *testing.T) {
		f := happyFakes()
		f.net.edge = networkEdge{ID: "e1", WorkspaceID: "w1", IntroducerID: "someone", MemberID: "other"}
		rec := httptest.NewRecorder()
		f.server(true).handlePostMessage(rec, req(http.MethodPost, q, `{"body":"hi"}`, edgePaths("e1")))
		assertCode(t, rec, 403)
	})
}

// GET /v1/network/{edge_id}/messages gains ADR-0139 pagination (was previously unbounded).
func TestHandleListMessages_Pagination(t *testing.T) {
	messages := func(n int) []messageView {
		out := make([]messageView, n)
		for i := range out {
			out[i] = messageView{ID: fmt.Sprintf("m%d", i), AuthorUsername: fmt.Sprintf("u%d", i)}
		}
		return out
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		f := happyFakes()
		f.msg.list = messages(3)
		rec := httptest.NewRecorder()
		f.server(true).handleListMessages(rec, req(http.MethodGet, q+"&limit=2", "", edgePaths("e1")))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []messageView
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("messages = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		f := happyFakes()
		f.msg.list = messages(2)
		rec := httptest.NewRecorder()
		f.server(true).handleListMessages(rec, req(http.MethodGet, q+"&limit=5", "", edgePaths("e1")))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})
}

// --- nominations ------------------------------------------------------------

func TestHandleNominations(t *testing.T) {
	t.Run("nominate 200", func(t *testing.T) {
		f := happyFakes()
		f.net.edgeByMember.Tier = tierAssociate
		rec := httptest.NewRecorder()
		f.server(true).handleNominate(rec, req(http.MethodPost, q, `{"username":"dana","rationale":"great"}`, map[string]string{"slug": "sam"}))
		assertCode(t, rec, 200)
	})
	t.Run("nominate non-associate 409", func(t *testing.T) {
		f := happyFakes()
		f.net.edgeByMember.Tier = "contractor" // an edge that somehow isn't an associate
		rec := httptest.NewRecorder()
		f.server(true).handleNominate(rec, req(http.MethodPost, q, `{"username":"dana"}`, map[string]string{"slug": "sam"}))
		assertCode(t, rec, 409)
	})
	t.Run("list 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleListNominations(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 200)
	})
	t.Run("approve 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleApproveNomination(rec, req(http.MethodPost, q, "", nomPaths("nom1")))
		assertCode(t, rec, 200)
	})
	t.Run("decline 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleDeclineNomination(rec, req(http.MethodPost, q, "", nomPaths("nom1")))
		assertCode(t, rec, 200)
	})
	t.Run("approve already-resolved 409", func(t *testing.T) {
		f := happyFakes()
		f.nom.byID.Status = nominationApproved
		rec := httptest.NewRecorder()
		f.server(true).handleApproveNomination(rec, req(http.MethodPost, q, "", nomPaths("nom1")))
		assertCode(t, rec, 409)
	})
	t.Run("approve denied 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(false).handleApproveNomination(rec, req(http.MethodPost, q, "", nomPaths("nom1")))
		assertCode(t, rec, 403)
	})
	t.Run("decline already-resolved 409", func(t *testing.T) {
		f := happyFakes()
		f.nom.byID.Status = nominationDeclined
		rec := httptest.NewRecorder()
		f.server(true).handleDeclineNomination(rec, req(http.MethodPost, q, "", nomPaths("nom1")))
		assertCode(t, rec, 409)
	})
	t.Run("decline store error 500", func(t *testing.T) {
		f := happyFakes()
		f.nom.declineErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handleDeclineNomination(rec, req(http.MethodPost, q, "", nomPaths("nom1")))
		assertCode(t, rec, 500)
	})
	t.Run("nominate rationale too long 400", func(t *testing.T) {
		f := happyFakes()
		f.net.edgeByMember.Tier = tierAssociate
		longRationale := strings.Repeat("x", 3000)
		rec := httptest.NewRecorder()
		f.server(true).handleNominate(rec, req(http.MethodPost, q, `{"username":"dana","rationale":"`+longRationale+`"}`, map[string]string{"slug": "sam"}))
		assertCode(t, rec, 400)
	})
	t.Run("nominate owner lookup error 500", func(t *testing.T) {
		f := happyFakes()
		f.net.edgeByMember.Tier = tierAssociate
		f.net.ownerErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handleNominate(rec, req(http.MethodPost, q, `{"username":"dana","rationale":"good"}`, map[string]string{"slug": "sam"}))
		assertCode(t, rec, 500)
	})
	t.Run("nominate not in network 400", func(t *testing.T) {
		f := happyFakes()
		f.net.edgeByMemberErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		f.server(true).handleNominate(rec, req(http.MethodPost, q, `{"username":"dana","rationale":"good"}`, map[string]string{"slug": "sam"}))
		assertCode(t, rec, 400)
	})
	t.Run("nominate edge lookup error 500", func(t *testing.T) {
		f := happyFakes()
		f.net.edgeByMemberErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handleNominate(rec, req(http.MethodPost, q, `{"username":"dana","rationale":"good"}`, map[string]string{"slug": "sam"}))
		assertCode(t, rec, 500)
	})
	t.Run("nominate create error 500", func(t *testing.T) {
		f := happyFakes()
		f.net.edgeByMember.Tier = tierAssociate
		f.nom.createErr = errors.New("db down")
		rec := httptest.NewRecorder()
		f.server(true).handleNominate(rec, req(http.MethodPost, q, `{"username":"dana","rationale":"good"}`, map[string]string{"slug": "sam"}))
		assertCode(t, rec, 500)
	})
}

// GET /v1/nominations gains ADR-0139 pagination (was previously unbounded).
func TestHandleListNominations_Pagination(t *testing.T) {
	nominations := func(n int) []nominationView {
		out := make([]nominationView, n)
		for i := range out {
			out[i] = nominationView{ID: fmt.Sprintf("n%d", i), AssociateUsername: fmt.Sprintf("u%d", i)}
		}
		return out
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		f := happyFakes()
		f.nom.list = nominations(3)
		rec := httptest.NewRecorder()
		f.server(true).handleListNominations(rec, req(http.MethodGet, q+"&limit=2", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []nominationView
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("nominations = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		f := happyFakes()
		f.nom.list = nominations(2)
		rec := httptest.NewRecorder()
		f.server(true).handleListNominations(rec, req(http.MethodGet, q+"&limit=5", "", nil))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})
}

// --- invitations ------------------------------------------------------------

func TestHandleInvitations(t *testing.T) {
	slug := map[string]string{"slug": "sam"}
	t.Run("create from card 200 (bring on board)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleCreateInvitation(rec, req(http.MethodPost, q, `{"card_id":"card1"}`, slug))
		assertCode(t, rec, 200)
	})
	t.Run("create missing card id 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleCreateInvitation(rec, req(http.MethodPost, q, `{}`, slug))
		assertCode(t, rec, 400)
	})
	t.Run("create unknown card 404", func(t *testing.T) {
		f := happyFakes()
		f.card.byIDErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		f.server(true).handleCreateInvitation(rec, req(http.MethodPost, q, `{"card_id":"nope"}`, slug))
		assertCode(t, rec, 404)
	})
	t.Run("create already-converted card 409", func(t *testing.T) {
		f := happyFakes()
		f.card.byID.Status = cardStatusConverted
		rec := httptest.NewRecorder()
		f.server(true).handleCreateInvitation(rec, req(http.MethodPost, q, `{"card_id":"card1"}`, slug))
		assertCode(t, rec, 409)
	})
	t.Run("list 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleListInvitations(rec, req(http.MethodGet, q, "", slug))
		assertCode(t, rec, 200)
	})
	t.Run("list pagination: more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		f := happyFakes()
		f.inv.list = []invitationView{
			{ID: "inv1", Tier: tierAssociate}, {ID: "inv2", Tier: tierAssociate}, {ID: "inv3", Tier: tierAssociate},
		}
		rec := httptest.NewRecorder()
		f.server(true).handleListInvitations(rec, req(http.MethodGet, q+"&limit=2", "", slug))
		assertCode(t, rec, 200)
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
	})
	t.Run("list pagination: last page → no Link header", func(t *testing.T) {
		f := happyFakes()
		f.inv.list = []invitationView{{ID: "inv1", Tier: tierAssociate}, {ID: "inv2", Tier: tierAssociate}}
		rec := httptest.NewRecorder()
		f.server(true).handleListInvitations(rec, req(http.MethodGet, q+"&limit=5", "", slug))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})
	t.Run("revoke 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleRevokeInvitation(rec, req(http.MethodPost, q, "", map[string]string{"slug": "sam", "id": "inv1"}))
		assertCode(t, rec, 200)
	})
	t.Run("revoke nothing pending 409", func(t *testing.T) {
		f := happyFakes()
		f.inv.revoked = 0
		rec := httptest.NewRecorder()
		f.server(true).handleRevokeInvitation(rec, req(http.MethodPost, q, "", map[string]string{"slug": "sam", "id": "inv1"}))
		assertCode(t, rec, 409)
	})
	// The gateway supplies partner_id (the KC sub) on accept now (ADR-0120).
	acc := func(extra string) *http.Request {
		return httptest.NewRequest(http.MethodPost, "/v1/invitations/accept", stringReader(`{"token":"abc","partner_id":"5e0224f7-d822-471a-841c-ebfd6b63d87b","username":"dana"`+extra+`}`))
	}
	t.Run("accept 200 (gateway supplies sub as partner_id)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleAcceptInvitation(rec, acc(""))
		assertCode(t, rec, 200)
	})
	t.Run("accept missing partner_id 400 (ADR-0120)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleAcceptInvitation(rec, httptest.NewRequest(http.MethodPost, "/v1/invitations/accept", stringReader(`{"token":"abc","username":"dana"}`)))
		assertCode(t, rec, 400)
	})
	t.Run("accept missing username 400 (ADR-0069)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleAcceptInvitation(rec, httptest.NewRequest(http.MethodPost, "/v1/invitations/accept", stringReader(`{"token":"abc","partner_id":"5e0224f7-d822-471a-841c-ebfd6b63d87b"}`)))
		assertCode(t, rec, 400)
	})
	t.Run("accept malformed username 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		happyFakes().server(true).handleAcceptInvitation(rec, acc(`,"username":"Bad Name"`))
		assertCode(t, rec, 400)
	})
	t.Run("accept unknown token 404", func(t *testing.T) {
		f := happyFakes()
		f.inv.acceptErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		f.server(true).handleAcceptInvitation(rec, acc(""))
		assertCode(t, rec, 404)
	})
	t.Run("accept already-used 409", func(t *testing.T) {
		f := happyFakes()
		f.inv.acceptErr = errInviteNotAcceptable
		rec := httptest.NewRecorder()
		f.server(true).handleAcceptInvitation(rec, acc(""))
		assertCode(t, rec, 409)
	})
}

func TestIsPublicPathAccept(t *testing.T) {
	if !isPublicPath("/v1/internal/invitations/accept") {
		t.Error("accept path must be public (magic-link, ADR-0045)")
	}
	if isPublicPath("/v1/workspaces/sam/network") {
		t.Error("network path must not be public")
	}
}

// --- helpers ----------------------------------------------------------------

func assertCode(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d (body: %s)", rec.Code, want, rec.Body.String())
	}
}

func stringReader(s string) *strings.Reader { return strings.NewReader(s) }
