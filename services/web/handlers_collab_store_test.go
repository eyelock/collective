package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The Store section on an ask (ADR-0079 slice 2): a party sees the bound store's
// items + referenced items; the OWNER additionally gets bind/reference controls.
// Binding keys on the PUBLIC interaction id (the ask's outbox_id == the raw id).

const csAsk = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
const csAgent = "10000000-0000-0000-0000-000000000001"

// ownerAskBody — an ask where the test session (alice = tPartner) is the OWNER.
func ownerAskBody() string {
	return `{
		"id":"` + csAsk + `","asker_partner":"99999999-9999-9999-9999-999999999999","asker_username":"sam",
		"owner_partner":"` + tPartner + `","owner_username":"alice","agent_id":"` + csAgent + `",
		"agent_name":"tomatoes","question":"Why?","answer":"Water.","status":"ok","occurred_at":"2026-06-01T00:00:00Z"
	}`
}

func storeSectionFakes(t *testing.T) (*fakeCaller, *fakeCaller) {
	t.Helper()
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/agents/"+csAgent+"/safeguards", http.StatusOK, `{}`)
	gw.on(http.MethodGet, "/v1/interactions/"+csAsk, http.StatusOK, ownerAskBody())
	gw.on(http.MethodGet, "/v1/collab/ask/"+csAsk+"/transitions", http.StatusOK, `{"transitions":[]}`)
	return reg, gw
}

func TestAskDetail_StoreSection_OwnerSeesPayloadAndControls(t *testing.T) {
	reg, gw := storeSectionFakes(t)
	// The party-visible context payload: one bound store with a file + a referenced link.
	reg.on(http.MethodGet, "/v1/contexts/collaboration/"+csAsk+"/stores", http.StatusOK, `{
		"stores":[{"store_id":"s1","name":"Store A","backend":"native","items":[
			{"item_id":"i1","store_id":"s1","kind":"file","title":"Blueprint"}]}],
		"items":[{"item_id":"i9","store_id":"s1","kind":"link","title":"Spec site","url":"https://e.x"}]
	}`)
	// The owner's own stores (for the bind picker) + their items.
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK,
		`{"stores":[{"store_id":"s1","name":"Store A","backend":"native"}]}`)
	reg.on(http.MethodGet, "/v1/stores/s1/items", http.StatusOK,
		`{"items":[{"item_id":"i1","title":"Blueprint"}]}`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/ask/"+csAsk, "", nil).Context(), testSession(), "ask:"+csAsk)
	if !d.HasStore() {
		t.Fatalf("owner should see the Store section payload")
	}
	if !d.HasStoreBind() {
		t.Fatalf("owner should get the bind controls")
	}
	if d.StoreBind.ContextID != csAsk || d.StoreBind.ContextKind != "collaboration" {
		t.Errorf("bind must key on the public interaction id (%s/collaboration), got %s/%s", csAsk, d.StoreBind.ContextID, d.StoreBind.ContextKind)
	}

	rec := httptest.NewRecorder()
	s.render(rec, "collab.html", CollabDetailPage{basePage: basePage{Title: d.Title, Me: testSession(), Section: "home"}, Detail: d})
	body := rec.Body.String()
	for _, want := range []string{"🗃 Store", "Store A", "Blueprint", "Spec site", "Share a store", "Reference one item", "/collab/ask/" + csAsk + "/store/bind"} {
		if !strings.Contains(body, want) {
			t.Errorf("rendered ask page missing %q", want)
		}
	}
}

func TestAskDetail_StoreSection_NonPartyNoSection(t *testing.T) {
	reg, gw := storeSectionFakes(t)
	// Make the test session the ASKER (still a party) but the context read 404s
	// (registry silent denial) → no Store section, no leak.
	gw.on(http.MethodGet, "/v1/interactions/"+csAsk, http.StatusOK, `{
		"id":"`+csAsk+`","asker_partner":"`+tPartner+`","asker_username":"alice",
		"owner_partner":"99999999-9999-9999-9999-999999999999","owner_username":"sam","agent_id":"`+csAgent+`",
		"agent_name":"tomatoes","question":"Why?","answer":"Water.","status":"ok","occurred_at":"2026-06-01T00:00:00Z"
	}`)
	reg.on(http.MethodGet, "/v1/contexts/collaboration/"+csAsk+"/stores", http.StatusNotFound, `{"status":"error"}`)

	s := newTestServer(t, reg, gw, nil)
	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/collab/ask/"+csAsk, "", nil).Context(), testSession(), "ask:"+csAsk)
	if d.HasStore() {
		t.Errorf("a denied context read must yield no Store section")
	}
	if d.HasStoreBind() {
		t.Errorf("the asker (non-owner) must not get bind controls")
	}
}

// The third medium chip (🗃 store): the home stream marks an ask row's "store"
// medium when its outbox_id is among the viewer's store-touched contexts, read
// once from /v1/me/store-contexts. The chip renders on the home page.
func TestHome_StoreChip_MarksAndRenders(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/projects", http.StatusOK, `{"projects":[]}`)
	// One ask the viewer owns, whose outbox_id is store-touched.
	reg.on(http.MethodGet, "/v1/me/store-contexts", http.StatusOK,
		`{"contexts":[{"context_kind":"collaboration","context_id":"ask-77"}]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/inbox", http.StatusOK, `{"questions":[],"reviews":[],"consultancy":[]}`)
	gw.on(http.MethodGet, "/v1/me/discussions", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
	gw.on(http.MethodGet, "/v1/me/interactions", http.StatusOK, `[
		{"id":"ask-77","owner_partner":"`+tPartner+`","asker_partner":"99999999-9999-9999-9999-999999999999","asker_username":"sam","agent_name":"tomatoes","question":"Why?","answer":"Water.","status":"ok","occurred_at":"2026-06-05T12:00:00Z"}
	]`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleHome(rec, ctxReq(http.MethodGet, "/?show=yours", "", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "🗃 Store") {
		t.Errorf("home should render the store chip")
	}
	// The store medium icon should appear on the ask row whose context is touched.
	if !strings.Contains(body, "🗃") {
		t.Errorf("the store-touched ask row should carry the 🗃 medium icon")
	}

	// Filtering ?medium=store keeps the touched ask row.
	rec2 := httptest.NewRecorder()
	s.handleHome(rec2, ctxReq(http.MethodGet, "/?show=yours&medium=store", "", nil))
	if !strings.Contains(rec2.Body.String(), "Why?") && !strings.Contains(rec2.Body.String(), "sam asked") {
		t.Errorf("medium=store should keep the store-touched ask row")
	}
}

func TestCollabStoreBind_PostsToRegistryWithContext(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/stores/s1/bindings", http.StatusOK, `{"status":"ok","binding_id":"b1"}`)
	s := newTestServer(t, reg, nil, nil)

	form := "store_id=s1&grain=store&context_kind=collaboration&context_id=" + csAsk
	rec := httptest.NewRecorder()
	s.handleCollabStoreBind(rec, ctxReq(http.MethodPost, "/collab/ask/"+csAsk+"/store/bind", form,
		map[string]string{"kind": "ask", "id": csAsk}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d, want 303", rec.Code)
	}
	c := reg.lastTo(http.MethodPost, "/v1/stores/s1/bindings")
	if c == nil {
		t.Fatalf("expected POST to the registry binding endpoint")
	}
	for _, want := range []string{`"context_id":"` + csAsk + `"`, `"context_kind":"collaboration"`, `"grain":"store"`} {
		if !strings.Contains(string(c.body), want) {
			t.Errorf("bind body missing %q: %s", want, c.body)
		}
	}
	// Redirect lands back on the readable ask URL.
	if loc := rec.Header().Get("Location"); loc != "/collab/ask/"+csAsk {
		t.Errorf("bind should redirect back to the ask, got %q", loc)
	}
}
