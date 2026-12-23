package interactions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// --- fake Store -------------------------------------------------------------

type fakeStore struct {
	list    []AssistantInteractionView
	listErr error

	get    []AssistantInteractionView
	getErr error

	conv    []AssistantInteractionView
	convErr error
}

func (f *fakeStore) ListAssistantForPartner(_ context.Context, _, _ string, _ int) ([]AssistantInteractionView, error) {
	return f.list, f.listErr
}
func (f *fakeStore) GetAssistantInteraction(_ context.Context, _, _ string) ([]AssistantInteractionView, error) {
	return f.get, f.getErr
}
func (f *fakeStore) ListAssistantForConversation(_ context.Context, _, _ string) ([]AssistantInteractionView, error) {
	return f.conv, f.convErr
}

// storeParties answers the resolver seam (ADR-0089) from the asker/owner
// pairs the fake store carries, so handler tests keep declaring parties once
// — on the store fake — as they did before the consolidation.
type storeParties struct{ fs *fakeStore }

func (p storeParties) IsParty(_ context.Context, _, kind, _, partnerID string) (bool, error) {
	if kind != "collaboration" || partnerID == "" {
		return false, nil
	}
	for _, v := range append(append([]AssistantInteractionView{}, p.fs.get...), p.fs.conv...) {
		if v.AskerPartner == partnerID || v.OwnerPartner == partnerID {
			return true, nil
		}
	}
	return false, nil
}

type happyResolver struct{}

func (happyResolver) Resolve(_ context.Context, _ string) (string, error) { return "c-uuid", nil }

type fakeResolver struct{ err error }

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return "", f.err }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testDeps(store Store) *Deps {
	d := &Deps{Logger: discardLogger(), Collectives: happyResolver{}, Store: store}
	if f, ok := store.(*fakeStore); ok {
		d.Parties = storeParties{fs: f}
	}
	return d
}

const vCaller = "11111111-1111-1111-1111-111111111111"
const vSlug = "c0"
const vUUID = "22222222-2222-2222-2222-222222222222"

const otherParty = "99999999-9999-9999-9999-999999999999"

func ctxReq(method, target, body, partnerID, collectiveSlug string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	_ = body
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", "")
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}

// --- HandleMyInteractions ----------------------------------------------------

func TestHandleMyInteractions(t *testing.T) {
	t.Run("no caller identity → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{}).
			HandleMyInteractions(rec, ctxReq(http.MethodGet, "/v1/me/interactions", "", "", vSlug, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := testDeps(&fakeStore{})
		d.Collectives = fakeResolver{err: errors.New("x")}
		d.HandleMyInteractions(rec, ctxReq(http.MethodGet, "/v1/me/interactions", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{listErr: errors.New("boom")}).
			HandleMyInteractions(rec, ctxReq(http.MethodGet, "/v1/me/interactions", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("owner sees their agent's ask; asker sees their own; both perspectives flow through", func(t *testing.T) {
		// Two rows the store returns for me: one where I'm the owner (my agent
		// answered), one where I'm the asker. The WHERE clause does the scoping;
		// the handler just passes the list through.
		ownerSide := AssistantInteractionView{ID: vUUID, OwnerPartner: vCaller, AskerPartner: otherParty,
			AskerUsername: "sam", OwnerUsername: "kai", AgentName: "tell-me-a-joke", Question: "a joke?", Answer: "ha", Status: "ok"}
		askerSide := AssistantInteractionView{ID: otherParty, OwnerPartner: otherParty, AskerPartner: vCaller,
			AskerUsername: "kai", OwnerUsername: "priya", AgentName: "tomatoes", Question: "tomatoes?", Answer: "rest", Status: "ok"}
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{list: []AssistantInteractionView{ownerSide, askerSide}}).
			HandleMyInteractions(rec, ctxReq(http.MethodGet, "/v1/me/interactions", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body []AssistantInteractionView
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if len(body) != 2 {
			t.Fatalf("got %d interactions, want 2", len(body))
		}
		if body[0].AskerUsername != "sam" || body[1].OwnerUsername != "priya" {
			t.Errorf("unexpected body: %s", rec.Body.String())
		}
	})
	t.Run("third party sees an empty list (WHERE-clause scoping, store returns none)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{list: []AssistantInteractionView{}}).
			HandleMyInteractions(rec, ctxReq(http.MethodGet, "/v1/me/interactions", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body []AssistantInteractionView
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if len(body) != 0 {
			t.Errorf("third party should see no interactions, got %d", len(body))
		}
	})
}

// --- HandleGetInteraction -----------------------------------------------------

func TestHandleGetInteraction(t *testing.T) {
	path := map[string]string{"id": vUUID}

	t.Run("collective resolve fails → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := testDeps(&fakeStore{})
		d.Collectives = fakeResolver{err: errors.New("x")}
		d.HandleGetInteraction(rec, ctxReq(http.MethodGet, "/v1/interactions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid interaction id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{}).
			HandleGetInteraction(rec, ctxReq(http.MethodGet, "/v1/interactions/x", "", vCaller, vSlug, map[string]string{"id": "not-a-uuid"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{getErr: errors.New("boom")}).
			HandleGetInteraction(rec, ctxReq(http.MethodGet, "/v1/interactions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("no rows → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{get: []AssistantInteractionView{}}).
			HandleGetInteraction(rec, ctxReq(http.MethodGet, "/v1/interactions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("caller is neither owner nor asker → 404 (no existence leak, NFR10)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		v := AssistantInteractionView{ID: vUUID, OwnerPartner: otherParty, AskerPartner: otherParty}
		testDeps(&fakeStore{get: []AssistantInteractionView{v}}).
			HandleGetInteraction(rec, ctxReq(http.MethodGet, "/v1/interactions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("caller is the owner → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		v := AssistantInteractionView{ID: vUUID, OwnerPartner: vCaller, AskerPartner: otherParty, AgentName: "tell-me-a-joke"}
		testDeps(&fakeStore{get: []AssistantInteractionView{v}}).
			HandleGetInteraction(rec, ctxReq(http.MethodGet, "/v1/interactions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got AssistantInteractionView
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if got.ID != vUUID {
			t.Errorf("body id = %q, want %q", got.ID, vUUID)
		}
	})
	t.Run("caller is the asker → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		v := AssistantInteractionView{ID: vUUID, OwnerPartner: otherParty, AskerPartner: vCaller}
		testDeps(&fakeStore{get: []AssistantInteractionView{v}}).
			HandleGetInteraction(rec, ctxReq(http.MethodGet, "/v1/interactions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- payload extraction (pure) -----------------------------------------------

func TestExtractAskAndReply(t *testing.T) {
	cases := []struct {
		name               string
		req, resp          string
		wantAsk, wantReply string
	}{
		{"query + answer (canned joke shape)", `{"query":"tell me a joke"}`, `{"answer":"why did the…","model":"x"}`, "tell me a joke", "why did the…"},
		{"question key + reply key (runtime path)", `{"question":"tomatoes?"}`, `{"reply":"try rest"}`, "tomatoes?", "try rest"},
		{"reply wins over answer when both present", `{"text":"hi"}`, `{"reply":"R","answer":"A"}`, "hi", "R"},
		{"meta-only response → empty answer", `{"input":"x"}`, `{"model":"m","tokens":3}`, "x", ""},
		{"custom response_field (e.g. joke) → fallback past meta", `{"query":"joke?"}`, `{"joke":"why did the…","model":"x","tokens":2}`, "joke?", "why did the…"},
		{"nil payloads → empty", ``, ``, "", ""},
		{"non-object payload → empty", `"just a string"`, `42`, "", ""},
		{"unrecognised ask key → empty", `{"foo":"bar"}`, `{"answer":"ok"}`, "", "ok"},
		// #468: a multi-variant response_field (say-it-better nests draft +
		// softer + firmer) must render every variant, not read as empty.
		{
			"nested variant object (say-it-better shape) → labeled sections",
			`{"query":"word this better"}`,
			`{"draft":{"draft":"Here's a draft.","softer":"A gentler take.","firmer":"A firmer take."},"model":"x"}`,
			"word this better",
			"Draft: Here's a draft.\n\nSofter: A gentler take.\n\nFirmer: A firmer take.",
		},
		{
			"nested variant array → joined",
			`{"query":"word this better"}`,
			`{"draft":["Here's a draft.","A gentler take."],"model":"x"}`,
			"word this better",
			"Here's a draft.\n\nA gentler take.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ExtractAsk([]byte(c.req)); got != c.wantAsk {
				t.Errorf("ExtractAsk = %q, want %q", got, c.wantAsk)
			}
			if got := ExtractReply([]byte(c.resp)); got != c.wantReply {
				t.Errorf("ExtractReply = %q, want %q", got, c.wantReply)
			}
		})
	}
}

// --- HandleGetConversation (ADR-0078) ----------------------------------------

func TestHandleGetConversation(t *testing.T) {
	path := map[string]string{"id": vUUID}

	t.Run("invalid conversation id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{}).
			HandleGetConversation(rec, ctxReq(http.MethodGet, "/v1/conversations/x", "", vCaller, vSlug, map[string]string{"id": "not-a-uuid"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{convErr: errors.New("boom")}).
			HandleGetConversation(rec, ctxReq(http.MethodGet, "/v1/conversations/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("no turns → 404 (no existence leak, NFR10)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{conv: []AssistantInteractionView{}}).
			HandleGetConversation(rec, ctxReq(http.MethodGet, "/v1/conversations/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("caller is party to no turn → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		turns := []AssistantInteractionView{
			{ID: "o1", OwnerPartner: otherParty, AskerPartner: otherParty},
			{ID: "o2", OwnerPartner: otherParty, AskerPartner: otherParty},
		}
		testDeps(&fakeStore{conv: turns}).
			HandleGetConversation(rec, ctxReq(http.MethodGet, "/v1/conversations/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("caller is a party to a turn → 200 with turns + first-turn title", func(t *testing.T) {
		rec := httptest.NewRecorder()
		turns := []AssistantInteractionView{
			{ID: "o1", OwnerPartner: vCaller, AskerPartner: otherParty, Question: "Tell me a joke", Status: "ok"},
			{ID: "o2", OwnerPartner: vCaller, AskerPartner: otherParty, Question: "And another?", Status: "ok"},
		}
		testDeps(&fakeStore{conv: turns}).
			HandleGetConversation(rec, ctxReq(http.MethodGet, "/v1/conversations/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body struct {
			ConversationID string                     `json:"conversation_id"`
			Title          string                     `json:"title"`
			Turns          []AssistantInteractionView `json:"turns"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body.ConversationID != vUUID {
			t.Errorf("conversation_id = %q, want %q", body.ConversationID, vUUID)
		}
		if body.Title != "Tell me a joke" {
			t.Errorf("title should be the FIRST turn's question, got %q", body.Title)
		}
		if len(body.Turns) != 2 {
			t.Errorf("want 2 turns, got %d", len(body.Turns))
		}
	})
}

// --- ExtractConversationID (pure) --------------------------------------------

func TestExtractConversationID(t *testing.T) {
	cases := []struct {
		name string
		req  string
		want string
	}{
		{"stamped inside payload", `{"question":"hi","conversation_id":"c-1"}`, "c-1"},
		{"unstamped ask → empty", `{"question":"hi"}`, ""},
		{"nil payload → empty", ``, ""},
		{"non-object → empty", `"str"`, ""},
		{"whitespace trimmed", `{"conversation_id":"  c-2  "}`, "c-2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ExtractConversationID([]byte(c.req)); got != c.want {
				t.Errorf("ExtractConversationID = %q, want %q", got, c.want)
			}
		})
	}
}
