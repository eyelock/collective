package main

import (
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/svcclient"
)

// --- helpers used only in the new tests below ---

// agentsResp builds a fake /v1/agents registry response with the given (name, id) pairs.
func agentsResp(pairs ...string) string {
	type agent struct {
		Name    string `json:"name"`
		AgentID string `json:"agent_id"`
	}
	agents := make([]agent, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		agents = append(agents, agent{Name: pairs[i], AgentID: pairs[i+1]})
	}
	b, _ := json.Marshal(agents)
	return string(b)
}

// ownedAgentsResp builds a /v1/agents response from (name, id, owner) triples,
// all owner_scope=partner — for the owner-qualified resolution tests (ADR-0127).
func ownedAgentsResp(triples ...string) string {
	type agent struct {
		Name          string `json:"name"`
		AgentID       string `json:"agent_id"`
		OwnerUsername string `json:"owner_username"`
		OwnerScope    string `json:"owner_scope"`
	}
	agents := make([]agent, 0, len(triples)/3)
	for i := 0; i+2 < len(triples); i += 3 {
		agents = append(agents, agent{Name: triples[i], AgentID: triples[i+1], OwnerUsername: triples[i+2], OwnerScope: "partner"})
	}
	b, _ := json.Marshal(agents)
	return string(b)
}

// multipartBody builds a multipart/form-data body with one file field named "image".
func multipartBody(fieldName, filename, contentType, content string) (body string, boundary string) {
	var buf strings.Builder
	w := multipart.NewWriter(&buf)
	boundary = w.Boundary()
	h := make(map[string][]string)
	h["Content-Disposition"] = []string{`form-data; name="` + fieldName + `"; filename="` + filename + `"`}
	h["Content-Type"] = []string{contentType}
	pw, _ := w.CreatePart(h)
	_, _ = strings.NewReader(content).WriteTo(pw)
	_ = w.Close()
	return buf.String(), boundary
}

func TestParseConciergeResponse(t *testing.T) {
	t.Run("transport error", func(t *testing.T) {
		_, errMsg := parseConciergeResponse(nil, 0, errors.New("dial timeout"))
		if !strings.Contains(errMsg, "reach the Concierge") {
			t.Errorf("unexpected errMsg: %q", errMsg)
		}
	})
	t.Run("non-200 status", func(t *testing.T) {
		_, errMsg := parseConciergeResponse([]byte("{}"), http.StatusBadGateway, nil)
		if !strings.Contains(errMsg, "unavailable") {
			t.Errorf("unexpected errMsg: %q", errMsg)
		}
	})
	t.Run("402 credit exhausted surfaces reason", func(t *testing.T) {
		body := []byte(`{"status":"error","reason":"This collective's AI credits are exhausted — contact your administrator."}`)
		_, errMsg := parseConciergeResponse(body, http.StatusPaymentRequired, nil)
		if !strings.Contains(errMsg, "AI credits are exhausted") {
			t.Errorf("402 should surface the credit-exhausted message, got: %q", errMsg)
		}
	})
	t.Run("429 rate limit surfaces reason", func(t *testing.T) {
		body := []byte(`{"status":"error","reason":"Too many requests — try again shortly."}`)
		_, errMsg := parseConciergeResponse(body, http.StatusTooManyRequests, nil)
		if !strings.Contains(errMsg, "Too many requests") {
			t.Errorf("429 should surface the rate-limit message, got: %q", errMsg)
		}
	})
	t.Run("503 misconfigured key surfaces reason", func(t *testing.T) {
		body := []byte(`{"status":"error","reason":"The collective's AI provider is misconfigured — contact your administrator."}`)
		_, errMsg := parseConciergeResponse(body, http.StatusServiceUnavailable, nil)
		if !strings.Contains(errMsg, "misconfigured") {
			t.Errorf("503 should surface the misconfigured-key message, got: %q", errMsg)
		}
	})
	t.Run("known status falls back when body has no reason", func(t *testing.T) {
		_, errMsg := parseConciergeResponse([]byte(`{}`), http.StatusPaymentRequired, nil)
		if !strings.Contains(errMsg, "AI credits are exhausted") {
			t.Errorf("fallback should apply when body has no reason, got: %q", errMsg)
		}
	})
	t.Run("gateway runtime timeout", func(t *testing.T) {
		body := []byte(`{"status":"timeout","result":{"runtime_status":"timeout"}}`)
		_, errMsg := parseConciergeResponse(body, http.StatusOK, nil)
		if !strings.Contains(errMsg, "runtime is currently unavailable") {
			t.Errorf("unexpected errMsg: %q", errMsg)
		}
	})
	t.Run("success", func(t *testing.T) {
		body := []byte(`{"result":{"reply":"hello"}}`)
		reply, errMsg := parseConciergeResponse(body, http.StatusOK, nil)
		if reply != "hello" || errMsg != "" {
			t.Errorf("want reply=hello errMsg='', got reply=%q errMsg=%q", reply, errMsg)
		}
	})
	t.Run("ok status but empty reply", func(t *testing.T) {
		_, errMsg := parseConciergeResponse([]byte(`{"result":{}}`), http.StatusOK, nil)
		if !strings.Contains(errMsg, "nothing to say") {
			t.Errorf("unexpected errMsg: %q", errMsg)
		}
	})
}

func TestBuildConciergeRequest(t *testing.T) {
	t.Run("front-door uses chat endpoint", func(t *testing.T) {
		body, endpoint := buildConciergeRequest("", nil, "hello", "", "", "")
		if endpoint != "/v1/concierge/chat" {
			t.Errorf("want /v1/concierge/chat, got %s", endpoint)
		}
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if _, ok := m["messages"]; !ok {
			t.Error("chat body must include messages array")
		}
	})
	t.Run("front-door with image includes image field", func(t *testing.T) {
		body, endpoint := buildConciergeRequest("", nil, "look", "base64data", "image/png", "")
		if endpoint != "/v1/concierge/chat" {
			t.Errorf("want /v1/concierge/chat, got %s", endpoint)
		}
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		if _, ok := m["image"]; !ok {
			t.Error("body with attached image must include image field")
		}
	})
	t.Run("targeted agent uses broker endpoint", func(t *testing.T) {
		body, endpoint := buildConciergeRequest("agent-uuid", nil, "hello", "", "", "")
		if endpoint != "/v1/concierge/broker" {
			t.Errorf("want /v1/concierge/broker, got %s", endpoint)
		}
		if !strings.Contains(string(body), "agent-uuid") {
			t.Errorf("broker body must contain agent_id: %s", body)
		}
	})
	t.Run("conversation_id rides INSIDE the broker payload", func(t *testing.T) {
		// ADR-0078: the grouping key must be in payload (request_payload is
		// projected), never a top-level envelope field that the logger drops.
		body, _ := buildConciergeRequest("agent-uuid", nil, "hello", "", "", "conv-123")
		var m struct {
			ConversationID string `json:"conversation_id"`
			Payload        struct {
				ConversationID string `json:"conversation_id"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if m.Payload.ConversationID != "conv-123" {
			t.Errorf("conversation_id must be inside payload, got %q", m.Payload.ConversationID)
		}
		if m.ConversationID != "" {
			t.Error("conversation_id must NOT be a top-level envelope field on the broker body")
		}
	})
	t.Run("front-door passes conversation_id alongside the chat body", func(t *testing.T) {
		body, endpoint := buildConciergeRequest("", nil, "hi", "", "", "conv-xyz")
		if endpoint != "/v1/concierge/chat" {
			t.Errorf("want /v1/concierge/chat, got %s", endpoint)
		}
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if m["conversation_id"] != "conv-xyz" {
			t.Errorf("chat body must carry conversation_id for concierge injection, got %v", m["conversation_id"])
		}
	})
}

func TestReadAttachedImage(t *testing.T) {
	content := "fake-image-bytes"
	bodyStr, boundary := multipartBody("image", "photo.jpg", "image/jpeg", content)
	r := httptest.NewRequest(http.MethodPost, "/concierge/ask", strings.NewReader(bodyStr))
	r.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	_ = r.ParseMultipartForm(10 << 20)

	b64, mediaType, name := readAttachedImage(r)
	if b64 == "" {
		t.Fatal("expected base64 data, got empty string")
	}
	if mediaType != "image/jpeg" {
		t.Errorf("want image/jpeg, got %q", mediaType)
	}
	if name != "photo.jpg" {
		t.Errorf("want photo.jpg, got %q", name)
	}
}

func TestHandleConciergeAsk_atMentionSwitchesTargetAndSends(t *testing.T) {
	const agentID = "aaaaaaaa-0000-0000-0000-000000000001"
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK, agentsResp("tell-me-a-joke", agentID))
	con := newFake().on(http.MethodPost, "/v1/concierge/broker", http.StatusOK, `{"result":{"reply":"Why did the gopher?"}}`)
	s := newTestServer(t, reg, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask",
		"question=@tell-me-a-joke make me laugh", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if sess.ConciergeTarget != agentID {
		t.Errorf("target not set: %q", sess.ConciergeTarget)
	}
	last := con.lastTo(http.MethodPost, "/v1/concierge/broker")
	if last == nil || !strings.Contains(string(last.body), agentID) {
		t.Errorf("broker not called with agent_id: %v", last)
	}
	if !strings.Contains(rec.Body.String(), "Why did the gopher") {
		t.Errorf("reply not in response: %s", rec.Body.String())
	}
}

func TestHandleConciergeAsk_atMentionOnlyOpensDrawer(t *testing.T) {
	const agentID = "aaaaaaaa-0000-0000-0000-000000000002"
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK, agentsResp("tell-me-a-joke", agentID))
	con := newFake()
	s := newTestServer(t, reg, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask",
		"question=@tell-me-a-joke", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	if sess.ConciergeTarget != agentID {
		t.Errorf("target not set: %q", sess.ConciergeTarget)
	}
	// No message should have been sent — drawer opens but no broker call.
	if con.lastTo(http.MethodPost, "/v1/concierge/broker") != nil || con.lastTo(http.MethodPost, "/v1/concierge/chat") != nil {
		t.Error("bare @mention should not trigger a broker or chat call")
	}
	// Response should be the full drawer fragment (contains is-open marker), not just the thread.
	if !strings.Contains(rec.Body.String(), "col-concierge") {
		t.Errorf("expected drawer fragment in response: %s", rec.Body.String())
	}
}

// ADR-0127: @owner @agent resolves the named Partner's copy of a collision name.
func TestResolveAtMention_ownerQualified(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK,
		ownedAgentsResp("tell-me-a-joke", "j-dana", "dana", "tell-me-a-joke", "j-quillfox", "quillfox"))
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/concierge/ask", "", nil)

	t.Run("owner then agent", func(t *testing.T) {
		m := s.resolveAtMention(r, testSession(), "@quillfox @tell-me-a-joke make me laugh")
		if m.id != "j-quillfox" || m.owner != "quillfox" || m.rest != "make me laugh" {
			t.Fatalf("resolveAtMention = %+v, want quillfox's copy (j-quillfox)", m)
		}
	})
	t.Run("agent then owner (order-independent)", func(t *testing.T) {
		m := s.resolveAtMention(r, testSession(), "@tell-me-a-joke @dana go")
		if m.id != "j-dana" || m.owner != "dana" {
			t.Fatalf("resolveAtMention = %+v, want dana's copy (j-dana)", m)
		}
	})
}

// A bare collision name asks which owner — by name, never a UUID (ADR-0127, NFR no-UUIDs).
func TestResolveAtMention_ambiguousBareNameAsksOwner(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK,
		ownedAgentsResp("tell-me-a-joke", "j-dana", "dana", "tell-me-a-joke", "j-quillfox", "quillfox"))
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/concierge/ask", "", nil)

	m := s.resolveAtMention(r, testSession(), "@tell-me-a-joke go")
	if m.id != "" {
		t.Fatalf("ambiguous bare name must not resolve to an id, got %q", m.id)
	}
	if len(m.ambiguous) != 2 {
		t.Fatalf("want 2 candidate owners, got %v", m.ambiguous)
	}
	txt := disambiguationText(m.name, m.ambiguous)
	for _, want := range []string{"@dana @tell-me-a-joke", "@quillfox @tell-me-a-joke", "whose did you mean"} {
		if !strings.Contains(txt, want) {
			t.Errorf("disambiguation text missing %q: %s", want, txt)
		}
	}
	// No UUIDs in what the Partner sees.
	if strings.Contains(txt, "j-dana") || strings.Contains(txt, "j-quillfox") {
		t.Errorf("disambiguation text leaked an id: %s", txt)
	}
}

// An owner-only leading mention falls through to the conversational front door.
func TestResolveAtMention_ownerOnlyFallsThrough(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK,
		ownedAgentsResp("tell-me-a-joke", "j-quillfox", "quillfox"))
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/concierge/ask", "", nil)

	m := s.resolveAtMention(r, testSession(), "@quillfox what can you do")
	if m.id != "" || len(m.ambiguous) != 0 {
		t.Fatalf("owner-only mention should not resolve or disambiguate, got %+v", m)
	}
}

// Handler-level: an ambiguous bare name records a clarifying reply, brokers nothing.
func TestHandleConciergeAsk_ambiguousMentionAsksWhichOwner(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK,
		ownedAgentsResp("tell-me-a-joke", "j-dana", "dana", "tell-me-a-joke", "j-quillfox", "quillfox"))
	con := newFake()
	s := newTestServer(t, reg, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask",
		"question=@tell-me-a-joke go", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	if con.lastTo(http.MethodPost, "/v1/concierge/broker") != nil || con.lastTo(http.MethodPost, "/v1/concierge/chat") != nil {
		t.Error("ambiguous mention must not broker or chat")
	}
	if sess.ConciergeTarget != "" {
		t.Errorf("ambiguous mention must not set a target, got %q", sess.ConciergeTarget)
	}
	if !strings.Contains(rec.Body.String(), "whose did you mean") {
		t.Errorf("expected a disambiguation prompt: %s", rec.Body.String())
	}
}

// Handler-level: @owner @agent targets that Partner's copy and brokers it.
func TestHandleConciergeAsk_ownerQualifiedTargetsAndBrokers(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK,
		ownedAgentsResp("tell-me-a-joke", "j-dana", "dana", "tell-me-a-joke", "j-quillfox", "quillfox"))
	con := newFake().on(http.MethodPost, "/v1/concierge/broker", http.StatusOK, `{"result":{"reply":"Why did the gopher cross the road?"}}`)
	s := newTestServer(t, reg, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask",
		"question=@quillfox @tell-me-a-joke make me laugh", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if sess.ConciergeTarget != "j-quillfox" {
		t.Errorf("target should be quillfox's copy j-quillfox, got %q", sess.ConciergeTarget)
	}
	last := con.lastTo(http.MethodPost, "/v1/concierge/broker")
	if last == nil || !strings.Contains(string(last.body), "j-quillfox") {
		t.Errorf("broker should be called with quillfox's agent_id: %v", last)
	}
}

// NFR10: a denied (403) interaction must read like "no match" — never reveal access was refused.
func TestParseConciergeResponse_deniedReadsAsNoMatch(t *testing.T) {
	body := []byte(`{"status":"denied","reason":"agent restricted to owner","agent_name":"tell-me-a-secret"}`)
	reply, errMsg := parseConciergeResponse(body, http.StatusForbidden, nil)
	if reply != "" {
		t.Errorf("denied response must not yield a reply, got %q", reply)
	}
	if !strings.Contains(errMsg, "couldn't find a match") {
		t.Errorf("denied must read as no-match (NFR10), got %q", errMsg)
	}
	// The denial reason / agent name must not leak to the Partner.
	if strings.Contains(errMsg, "restricted") || strings.Contains(errMsg, "tell-me-a-secret") {
		t.Errorf("denial detail leaked: %q", errMsg)
	}
}

// ctxReqSession is ctxReq with a caller-controlled session, so a test can
// inspect the Concierge thread the handler mutates.
func ctxReqSession(method, target, body string, sess *session) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	ctx := context.WithValue(r.Context(), sessionCtxKey{}, sess)
	return r.WithContext(ctx)
}

func TestHandleConciergeAsk_brokersAndRecords(t *testing.T) {
	// Front-door mode (no ConciergeTarget) uses POST /v1/concierge/chat, not /v1/concierge/broker.
	con := newFake().on(http.MethodPost, "/v1/concierge/chat", http.StatusOK,
		`{"result":{"reply":"Browse the Discover page to see what's published."}}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=what can I do here", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Browse the Discover page") {
		t.Errorf("reply not rendered: %s", rec.Body.String())
	}
	if len(sess.Concierge) != 2 || sess.Concierge[0].Role != "you" || sess.Concierge[1].Role != "concierge" {
		t.Fatalf("thread not recorded as you+concierge: %+v", sess.Concierge)
	}
	if !sess.ConciergeOpen {
		t.Error("asking should open the drawer")
	}
	// POST /v1/concierge/chat must be hit with the question in the messages array.
	last := con.lastTo(http.MethodPost, "/v1/concierge/chat")
	if last == nil || !strings.Contains(string(last.body), "what can I do here") {
		t.Errorf("chat not called with question: %v", last)
	}
	// The seeded agent ID must NOT appear — /v1/concierge/chat owns routing internally.
	if strings.Contains(string(last.body), "10000000-0000-0000-0000-000000000004") {
		t.Errorf("chat body should not contain a seeded agent ID: %s", last.body)
	}
}

func TestHandleConciergeAsk_brokerErrorKeepsQuestion(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/chat", http.StatusBadGateway, `{}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=help", sess))

	if !strings.Contains(rec.Body.String(), "unavailable") {
		t.Errorf("expected an error banner, got: %s", rec.Body.String())
	}
	// The Partner's turn is kept even when the brokerage fails; no reply turn.
	if len(sess.Concierge) != 1 || sess.Concierge[0].Role != "you" {
		t.Fatalf("want the question retained, got: %+v", sess.Concierge)
	}
}

// EU AI Act Art. 50 (#378): every CONCIERGE turn must carry an AI declaration,
// including the front-door /v1/concierge/chat path which carries no safeguards envelope.
func TestHandleConciergeAsk_frontDoorCarriesAIDeclaration(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/chat", http.StatusOK,
		`{"result":{"reply":"Here is what the collective can do."}}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=what can I do", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	// The concierge turn must carry a non-nil Safeguards with an AIDeclaration.
	last := sess.Concierge[len(sess.Concierge)-1]
	if last.Role != "concierge" || last.Safeguards == nil || last.Safeguards.AIDeclaration == "" {
		t.Fatalf("front-door turn must carry AI disclosure (EU AI Act Art. 50): %+v", last)
	}
	// The declaration must be visible in the rendered fragment.
	if !strings.Contains(rec.Body.String(), "AI system") {
		t.Errorf("AI declaration not rendered in drawer fragment: %s", rec.Body.String())
	}
}

func TestHandleConciergeAsk_emptyQuestionNoBroker(t *testing.T) {
	con := newFake()
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=   ", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	if con.lastTo(http.MethodPost, "/v1/concierge/chat") != nil {
		t.Error("blank question should not hit the chat endpoint")
	}
	if con.lastTo(http.MethodPost, "/v1/concierge/broker") != nil {
		t.Error("blank question should not hit the broker")
	}
	if len(sess.Concierge) != 0 {
		t.Errorf("blank question should not record a turn: %+v", sess.Concierge)
	}
}

func TestHandleConciergeClear(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	sess := testSession()
	sess.Concierge = []conciergeTurn{{Role: "you", Text: "hi"}, {Role: "concierge", Text: "hello"}}

	rec := httptest.NewRecorder()
	s.handleConciergeClear(rec, ctxReqSession(http.MethodPost, "/concierge/clear", "", sess))

	if len(sess.Concierge) != 0 {
		t.Errorf("clear should empty the thread, got %+v", sess.Concierge)
	}
}

func TestHandleConciergeToggle(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeToggle(rec, ctxReqSession(http.MethodPost, "/concierge/toggle", "", sess))
	if !sess.ConciergeOpen {
		t.Error("first toggle should open")
	}
	if !strings.Contains(rec.Body.String(), "is-open") {
		t.Errorf("open drawer should carry is-open: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.handleConciergeToggle(rec, ctxReqSession(http.MethodPost, "/concierge/toggle", "", sess))
	if sess.ConciergeOpen {
		t.Error("second toggle should close")
	}
}

func TestHandleConciergeAsk_targetedAgentUsesBroker(t *testing.T) {
	const agentID = "10000000-0000-0000-0000-000000000001"
	con := newFake().on(http.MethodPost, "/v1/concierge/broker", http.StatusOK,
		`{"result":{"reply":"Here's your joke!"}}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()
	sess.ConciergeTarget = agentID
	sess.ConciergeTargetName = "tell-me-a-joke"

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=tell me a joke", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Targeted path must go through /v1/concierge/broker with the agent_id, not /v1/concierge/chat.
	last := con.lastTo(http.MethodPost, "/v1/concierge/broker")
	if last == nil || !strings.Contains(string(last.body), agentID) {
		t.Errorf("targeted agent should broker with agent_id: %v", last)
	}
	if con.lastTo(http.MethodPost, "/v1/concierge/chat") != nil {
		t.Error("targeted agent should NOT use /v1/concierge/chat")
	}
}

func TestBuildChatMessages(t *testing.T) {
	t.Run("single question with no history", func(t *testing.T) {
		msgs := buildChatMessages(nil, "hello")
		if len(msgs) != 1 || msgs[0].Role != "user" || msgs[0].Content != "hello" {
			t.Errorf("unexpected: %+v", msgs)
		}
	})

	t.Run("alternating history is preserved", func(t *testing.T) {
		prior := []conciergeTurn{
			{Role: "you", Text: "hi"},
			{Role: "concierge", Text: "hello"},
		}
		msgs := buildChatMessages(prior, "how are you?")
		if len(msgs) != 3 {
			t.Fatalf("want 3 msgs, got %d: %+v", len(msgs), msgs)
		}
		if msgs[0].Role != "user" || msgs[1].Role != "assistant" || msgs[2].Role != "user" {
			t.Errorf("unexpected roles: %+v", msgs)
		}
		if msgs[2].Content != "how are you?" {
			t.Errorf("last turn content wrong: %q", msgs[2].Content)
		}
	})

	t.Run("orphaned trailing user turn is merged with new question", func(t *testing.T) {
		prior := []conciergeTurn{
			{Role: "you", Text: "failed request"},
		}
		msgs := buildChatMessages(prior, "try again")
		if len(msgs) != 1 || msgs[0].Role != "user" {
			t.Fatalf("want 1 user msg, got %+v", msgs)
		}
		if !strings.Contains(msgs[0].Content, "failed request") || !strings.Contains(msgs[0].Content, "try again") {
			t.Errorf("merged content wrong: %q", msgs[0].Content)
		}
	})

	t.Run("history is trimmed to maxConciergeHistory", func(t *testing.T) {
		prior := make([]conciergeTurn, maxConciergeHistory+4)
		for i := range prior {
			if i%2 == 0 {
				prior[i] = conciergeTurn{Role: "you", Text: "q"}
			} else {
				prior[i] = conciergeTurn{Role: "concierge", Text: "a"}
			}
		}
		msgs := buildChatMessages(prior, "now")
		// trimmed prior (maxConciergeHistory) + question
		if len(msgs) > maxConciergeHistory+1 {
			t.Errorf("too many messages after trim: %d", len(msgs))
		}
	})
}

func TestComposeConciergePrompt(t *testing.T) {
	if got := composeConciergePrompt("", nil, "hello"); got != "hello" {
		t.Errorf("no history should pass the question through, got %q", got)
	}
	prior := []conciergeTurn{{Role: "you", Text: "who can help with flowers"}, {Role: "concierge", Text: "Dev's agent"}}
	got := composeConciergePrompt("", prior, "and floristry?")
	for _, want := range []string{"Partner: who can help with flowers", "Concierge: Dev's agent", "and floristry?"} {
		if !strings.Contains(got, want) {
			t.Errorf("composed prompt missing %q: %s", want, got)
		}
	}
}

func TestParseConciergeReply(t *testing.T) {
	cases := map[string]string{
		`{"result":{"reply":"hi there"}}`:                 "hi there",
		`{"result":{"guidance":"fallback str"}}`:          "fallback str", // non-meta content field
		`{"result":{"error":"unknown agent: concierge"}}`: "",             // meta field must not leak as a reply
		`{"result":{"model":"claude","tokens":"x"}}`:      "",             // meta fields skipped
		`{"result":{}}`: "",
		`not json`:      "",
		`{"status":"timeout","result":{"error":"partner runtime unavailable","runtime_status":"timeout"}}`: "", // runtime_status must not leak
		`{"status":"error","result":{"error":"broker error","runtime_status":"error"}}`:                    "", // same for error status
		// #468: say-it-better's response_field nests a draft plus a softer and
		// firmer variant instead of a plain string — every variant must render,
		// labeled, rather than the reply reading as empty.
		`{"result":{"draft":{"draft":"Here's a draft.","softer":"A gentler take.","firmer":"A firmer take."}}}`: "**Draft:** Here's a draft.\n\n**Softer:** A gentler take.\n\n**Firmer:** A firmer take.",
		`{"result":{"draft":["Here's a draft.","A gentler take."]}}`:                                            "Here's a draft.\n\nA gentler take.",
	}
	for body, want := range cases {
		if got := parseConciergeReply([]byte(body)); got != want {
			t.Errorf("parseConciergeReply(%s) = %q, want %q", body, got, want)
		}
	}
}

func TestHandleConciergeAsk_runtimeUnavailableShowsFriendlyError(t *testing.T) {
	// Gateway returns HTTP 200 but top-level status is "timeout" — simulates a
	// targeted agent whose runtime is unreachable.
	const agentID = "10000000-0000-0000-0000-000000000001"
	con := newFake().on(http.MethodPost, "/v1/concierge/broker", http.StatusOK,
		`{"status":"timeout","result":{"error":"partner runtime unavailable","runtime_status":"timeout"}}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()
	sess.ConciergeTarget = agentID
	sess.ConciergeTargetName = "some-agent"

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=hello", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "runtime is currently unavailable") {
		t.Errorf("expected friendly runtime-unavailable message, got: %s", body)
	}
	// Raw "timeout" must not appear as a reply in the thread.
	if strings.Contains(body, ">timeout<") {
		t.Errorf("raw status word leaked into response: %s", body)
	}
	// No concierge reply turn should be recorded.
	for _, turn := range sess.Concierge {
		if turn.Role == "concierge" {
			t.Errorf("no reply turn should be recorded for a runtime-unavailable response: %+v", sess.Concierge)
		}
	}
}

// --- ADR-0168 discovery consent gate ----------------------------------------

func TestHandleConciergeAsk_frontDoorConfirmationPausesInsteadOfReplying(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/chat", http.StatusOK,
		`{"result":{"confirmation":{"confirmation_id":"conf-1","agent_name":"tell-me-a-joke","agent_owner_username":"kai","teaser":"tells a joke on request"}}}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=tell me a joke", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(sess.Concierge) != 2 {
		t.Fatalf("want 2 turns (you + pending card), got %d: %+v", len(sess.Concierge), sess.Concierge)
	}
	card := sess.Concierge[1]
	if card.Confirmation == nil {
		t.Fatalf("expected a pending Confirmation turn, got %+v", card)
	}
	if card.Confirmation.ID != "conf-1" || card.Confirmation.AgentName != "tell-me-a-joke" || card.Confirmation.AgentOwnerUsername != "kai" {
		t.Errorf("card fields wrong: %+v", card.Confirmation)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "tell-me-a-joke") || !strings.Contains(body, "Continue") || !strings.Contains(body, "Not now") {
		t.Errorf("expected a rendered confirm card, got: %s", body)
	}
}

func TestHandleConciergeConfirm_HappyPath(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/concierge/confirmations/conf-1/confirm", http.StatusOK,
		`{"status":"ok","agent_name":"tell-me-a-joke","owner_username":"kai","result":{"joke":"why did the chicken cross the road"}}`)
	s := newTestServer(t, nil, gw, nil)
	sess := testSession()
	sess.Concierge = []conciergeTurn{
		{Role: "you", Text: "tell me a joke"},
		{Role: "concierge", Confirmation: &conciergeConfirmation{ID: "conf-1", AgentName: "tell-me-a-joke", AgentOwnerUsername: "kai"}},
	}

	rec := httptest.NewRecorder()
	req := ctxReqSession(http.MethodPost, "/concierge/confirmations/conf-1/confirm", "", sess)
	req.SetPathValue("id", "conf-1")
	s.handleConciergeConfirm(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if sess.Concierge[1].Confirmation.Decided != "confirmed" {
		t.Errorf("card should be marked confirmed, got %+v", sess.Concierge[1].Confirmation)
	}
	if len(sess.Concierge) != 3 {
		t.Fatalf("want a real reply turn appended, got %d turns: %+v", len(sess.Concierge), sess.Concierge)
	}
	reply := sess.Concierge[2]
	if reply.AgentName != "tell-me-a-joke" || reply.AgentOwnerUsername != "kai" || !strings.Contains(reply.Text, "chicken") {
		t.Errorf("reply turn wrong: %+v", reply)
	}
}

func TestHandleConciergeDecline_HappyPath(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/concierge/confirmations/conf-1/decline", http.StatusOK,
		`{"status":"declined"}`)
	s := newTestServer(t, nil, gw, nil)
	sess := testSession()
	sess.Concierge = []conciergeTurn{
		{Role: "concierge", Confirmation: &conciergeConfirmation{ID: "conf-1", AgentName: "tell-me-a-joke"}},
	}

	rec := httptest.NewRecorder()
	req := ctxReqSession(http.MethodPost, "/concierge/confirmations/conf-1/decline", "", sess)
	req.SetPathValue("id", "conf-1")
	s.handleConciergeDecline(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if sess.Concierge[0].Confirmation.Decided != "declined" {
		t.Errorf("card should be marked declined, got %+v", sess.Concierge[0].Confirmation)
	}
	if len(sess.Concierge) != 1 {
		t.Errorf("decline must never append a reply turn (agent never ran), got %+v", sess.Concierge)
	}
	if !strings.Contains(rec.Body.String(), "You chose not to continue") {
		t.Errorf("expected the declined trace to render, got: %s", rec.Body.String())
	}
}

func TestHandleConciergeConfirm_GatewayErrorShowsFriendlyMessage(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/concierge/confirmations/conf-1/confirm", http.StatusConflict,
		`{"status":"denied","reason":"confirmation is no longer pending"}`)
	s := newTestServer(t, nil, gw, nil)
	sess := testSession()
	sess.Concierge = []conciergeTurn{
		{Role: "concierge", Confirmation: &conciergeConfirmation{ID: "conf-1", AgentName: "tell-me-a-joke"}},
	}

	rec := httptest.NewRecorder()
	req := ctxReqSession(http.MethodPost, "/concierge/confirmations/conf-1/confirm", "", sess)
	req.SetPathValue("id", "conf-1")
	s.handleConciergeConfirm(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "can no longer be actioned") {
		t.Errorf("expected a friendly expired/conflict message, got: %s", rec.Body.String())
	}
}

func TestParseConciergeAgent(t *testing.T) {
	t.Run("top-level shape (targeted /v1/concierge/broker)", func(t *testing.T) {
		name, owner := parseConciergeAgent([]byte(`{"status":"ok","agent_name":"tell-me-a-joke","owner_username":"kai","result":{"joke":"x"}}`))
		if name != "tell-me-a-joke" || owner != "kai" {
			t.Errorf("got name=%q owner=%q", name, owner)
		}
	})
	t.Run("nested shape (front-door /v1/concierge/chat)", func(t *testing.T) {
		name, owner := parseConciergeAgent([]byte(`{"result":{"reply":"hi","agent_name":"tell-me-a-joke","owner_username":"noor"}}`))
		if name != "tell-me-a-joke" || owner != "noor" {
			t.Errorf("got name=%q owner=%q", name, owner)
		}
	})
	t.Run("absent when the Concierge answered as itself", func(t *testing.T) {
		name, owner := parseConciergeAgent([]byte(`{"result":{"reply":"Browse Discover."}}`))
		if name != "" || owner != "" {
			t.Errorf("want empty, got name=%q owner=%q", name, owner)
		}
	})
	t.Run("owner empty for a collective-owned agent", func(t *testing.T) {
		name, owner := parseConciergeAgent([]byte(`{"result":{"reply":"hi","agent_name":"onboarding-guide"}}`))
		if name != "onboarding-guide" || owner != "" {
			t.Errorf("got name=%q owner=%q", name, owner)
		}
	})
}

// TestHandleConciergeAsk_frontDoorAttributesAgent covers the gap a live
// screenshot surfaced: an ordinary front-door reply (no gate, no @mention —
// e.g. the Partner's own agent, or any agent already confirmed earlier in
// the conversation) must still be attributed, not just the targeted and
// confirmed paths #467 originally covered. And since agent names are NOT
// unique across Partners (ADR-0095 — every Partner in the seed has their own
// "tell-me-a-joke"), the label must say WHOSE, or "which one was it" is
// still unanswerable — the second gap the same screenshot surfaced.
func TestHandleConciergeAsk_frontDoorAttributesAgent(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/chat", http.StatusOK,
		`{"result":{"reply":"Why do programmers prefer dark mode?","agent_name":"tell-me-a-joke","owner_username":"kai"}}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=tell me a joke", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(sess.Concierge) != 2 || sess.Concierge[1].AgentName != "tell-me-a-joke" || sess.Concierge[1].AgentOwnerUsername != "kai" {
		t.Fatalf("want the front-door reply attributed to kai's tell-me-a-joke, got %+v", sess.Concierge)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "tell-me-a-joke") || !strings.Contains(body, "kai") {
		t.Errorf("expected the rendered label to show agent AND owner, got: %s", body)
	}
}

func TestParseConciergeConfirmation(t *testing.T) {
	t.Run("absent for an ordinary reply", func(t *testing.T) {
		if c := parseConciergeConfirmation([]byte(`{"result":{"reply":"hi"}}`)); c != nil {
			t.Errorf("want nil, got %+v", c)
		}
	})
	t.Run("parses the pending shape", func(t *testing.T) {
		c := parseConciergeConfirmation([]byte(`{"result":{"confirmation":{"confirmation_id":"c1","agent_name":"joker","agent_owner_username":"kai","teaser":"tells jokes"}}}`))
		if c == nil || c.ID != "c1" || c.AgentName != "joker" || c.AgentOwnerUsername != "kai" || c.Teaser != "tells jokes" {
			t.Errorf("parsed wrong: %+v", c)
		}
	})
}

func TestParseConciergeDiffCard(t *testing.T) {
	t.Run("absent for an ordinary reply", func(t *testing.T) {
		if dc := parseConciergeDiffCard([]byte(`{"result":{"reply":"hi"}}`)); dc != nil {
			t.Errorf("want nil, got %+v", dc)
		}
	})
	t.Run("absent for a hand-off confirmation card", func(t *testing.T) {
		if dc := parseConciergeDiffCard([]byte(`{"result":{"confirmation":{"confirmation_id":"c1"}}}`)); dc != nil {
			t.Errorf("want nil, got %+v", dc)
		}
	})
	t.Run("parses the pending diff-card shape", func(t *testing.T) {
		dc := parseConciergeDiffCard([]byte(`{"result":{"diff_card":{"tool":"update_my_profile","title":"Update your profile?","fields":[{"name":"bio","from":"old bio","to":"new bio"}],"confirm_token":"tok-1"}}}`))
		if dc == nil || dc.Tool != "update_my_profile" || dc.Title != "Update your profile?" || dc.ConfirmToken != "tok-1" {
			t.Fatalf("parsed wrong: %+v", dc)
		}
		if len(dc.Fields) != 1 || dc.Fields[0].Name != "bio" {
			t.Fatalf("fields wrong: %+v", dc.Fields)
		}
		field := dc.Fields[0]
		if !strings.Contains(string(field.FromHTML), "old") || !strings.Contains(string(field.FromHTML), "bio") {
			t.Errorf("FromHTML should contain the unchanged+removed words, got: %s", field.FromHTML)
		}
		if !strings.Contains(string(field.ToHTML), "new") || !strings.Contains(string(field.ToHTML), "bio") {
			t.Errorf("ToHTML should contain the unchanged+added words, got: %s", field.ToHTML)
		}
		if !strings.Contains(string(field.FromHTML), `class="diff-del"`) {
			t.Errorf("FromHTML should highlight the removed word, got: %s", field.FromHTML)
		}
		if !strings.Contains(string(field.ToHTML), `class="diff-add"`) {
			t.Errorf("ToHTML should highlight the added word, got: %s", field.ToHTML)
		}
	})
}

func TestHandleConciergeAsk_frontDoorDiffCardPausesInsteadOfReplying(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/chat", http.StatusOK,
		`{"result":{"diff_card":{"tool":"update_my_profile","title":"Update your profile?","fields":[{"name":"bio","from":"old","to":"new"}],"confirm_token":"tok-1"}}}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=update my bio", sess))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(sess.Concierge) != 2 {
		t.Fatalf("want 2 turns (you + pending card), got %d: %+v", len(sess.Concierge), sess.Concierge)
	}
	card := sess.Concierge[1]
	if card.DiffCard == nil {
		t.Fatalf("expected a pending DiffCard turn, got %+v", card)
	}
	if card.DiffCard.Tool != "update_my_profile" || card.DiffCard.ConfirmToken != "tok-1" {
		t.Errorf("card fields wrong: %+v", card.DiffCard)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Update your profile?") || !strings.Contains(body, "Confirm") || !strings.Contains(body, "Discard") {
		t.Errorf("expected a rendered diff card, got: %s", body)
	}
}

func TestHandleConciergeToolConfirm_HappyPath(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/tools/confirm", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()
	sess.Concierge = []conciergeTurn{
		{Role: "you", Text: "update my bio"},
		{Role: "concierge", DiffCard: &conciergeDiffCard{Tool: "update_my_profile", ConfirmToken: "tok-1"}},
	}

	rec := httptest.NewRecorder()
	req := ctxReqSession(http.MethodPost, "/concierge/tool-confirm", "tool=update_my_profile&confirm_token=tok-1", sess)
	s.handleConciergeToolConfirm(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if sess.Concierge[1].DiffCard.Decided != "confirmed" {
		t.Errorf("card should be marked confirmed, got %+v", sess.Concierge[1].DiffCard)
	}
	if len(sess.Concierge) != 3 {
		t.Fatalf("want a reply turn appended, got %d turns: %+v", len(sess.Concierge), sess.Concierge)
	}
	if !strings.Contains(sess.Concierge[2].Text, "saved") {
		t.Errorf("reply turn wrong: %+v", sess.Concierge[2])
	}
}

func TestHandleConciergeToolDiscard_HappyPath(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/tools/discard", http.StatusOK, `{"status":"discarded"}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()
	sess.Concierge = []conciergeTurn{
		{Role: "concierge", DiffCard: &conciergeDiffCard{Tool: "update_my_profile", ConfirmToken: "tok-1"}},
	}

	rec := httptest.NewRecorder()
	req := ctxReqSession(http.MethodPost, "/concierge/tool-discard", "tool=update_my_profile&confirm_token=tok-1", sess)
	s.handleConciergeToolDiscard(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if sess.Concierge[0].DiffCard.Decided != "discarded" {
		t.Errorf("card should be marked discarded, got %+v", sess.Concierge[0].DiffCard)
	}
	if len(sess.Concierge) != 1 {
		t.Errorf("discard must never append a reply turn (nothing was written), got %+v", sess.Concierge)
	}
	if !strings.Contains(rec.Body.String(), "Discarded") {
		t.Errorf("expected the discarded trace to render, got: %s", rec.Body.String())
	}
}

func TestHandleConciergeToolConfirm_ConciergeErrorShowsFriendlyMessage(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/tools/confirm", http.StatusBadRequest,
		`{"status":"error","reason":"unknown or missing tool/confirm_token"}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()
	sess.Concierge = []conciergeTurn{
		{Role: "concierge", DiffCard: &conciergeDiffCard{Tool: "update_my_profile", ConfirmToken: "tok-1"}},
	}

	rec := httptest.NewRecorder()
	req := ctxReqSession(http.MethodPost, "/concierge/tool-confirm", "tool=update_my_profile&confirm_token=tok-1", sess)
	s.handleConciergeToolConfirm(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "can no longer be actioned") {
		t.Errorf("expected a friendly error message, got: %s", rec.Body.String())
	}
}

// flakyFirstAgentList fails the first GET /v1/agents with a transport error, then
// answers normally — the cold first call of a session (#522).
type flakyFirstAgentList struct {
	*fakeCaller
	failed bool
}

func (f *flakyFirstAgentList) CallResp(ctx context.Context, method, path string, body []byte, id svcclient.Identity) (svcclient.Response, error) {
	if method == http.MethodGet && strings.HasPrefix(path, "/v1/agents") && !f.failed {
		f.failed = true
		return svcclient.Response{}, errors.New("connection reset by peer")
	}
	return f.fakeCaller.CallResp(ctx, method, path, body, id)
}

// #522: a transient registry error on the first /v1/agents read must not make a
// valid @mention fall through to the front door.
func TestResolveAtMention_retriesTransientAgentListError(t *testing.T) {
	old := mentionRetryDelay
	mentionRetryDelay = time.Millisecond
	t.Cleanup(func() { mentionRetryDelay = old })

	reg := &flakyFirstAgentList{fakeCaller: newFake().on(http.MethodGet, "/v1/agents", http.StatusOK,
		ownedAgentsResp("say-it-better", "sib-1", "dana"))}
	s := newTestServer(t, reg.fakeCaller, nil, nil)
	s.registry = reg
	r := ctxReq(http.MethodPost, "/concierge/ask", "", nil)

	m := s.resolveAtMention(r, testSession(), "@say-it-better tighten this")
	if m.id != "sib-1" || m.rest != "tighten this" {
		t.Fatalf("resolveAtMention = %+v, want sib-1 resolved on retry", m)
	}
	if !reg.failed {
		t.Fatal("test did not exercise the failing first call")
	}
}

// A registry that keeps failing still falls through (unresolved), after one retry.
func TestResolveAtMention_persistentAgentListErrorFallsThrough(t *testing.T) {
	old := mentionRetryDelay
	mentionRetryDelay = time.Millisecond
	t.Cleanup(func() { mentionRetryDelay = old })

	reg := newFake().onErr(http.MethodGet, "/v1/agents", errors.New("down"))
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/concierge/ask", "", nil)

	if m := s.resolveAtMention(r, testSession(), "@say-it-better hi"); m.id != "" {
		t.Fatalf("want unresolved, got %+v", m)
	}
	if n := len(reg.seen); n != 2 {
		t.Fatalf("want exactly 2 agent-list attempts, got %d", n)
	}
}
