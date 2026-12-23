package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A targeted "Ask this agent" turn goes to /v1/concierge/broker; the gateway's assistant
// safeguards envelope (passed through verbatim) must be SHOWN to the consumer in
// the drawer, not silently dropped (FR35–37 — Jo's promise is that the consumer
// sees the disclosures).
func TestHandleConciergeAsk_rendersSafeguardsFromBroker(t *testing.T) {
	con := newFake().on(http.MethodPost, "/v1/concierge/broker", http.StatusOK,
		`{"status":"ok","result":{"answer":"Drink water and rest."},`+
			`"safeguards":{"ai_declaration":"This response is from an AI agent operated by noor, not from noor directly.",`+
			`"guidance_disclaimer":"This is general guidance only.",`+
			`"escalation_path":{"description":"Request a consultancy engagement with noor."}}}`)
	s := newTestServer(t, nil, nil, nil)
	s.concierge = con
	sess := testSession()
	sess.ConciergeTarget = "ag-1"
	sess.ConciergeTargetName = "home-health-advisor"

	rec := httptest.NewRecorder()
	s.handleConciergeAsk(rec, ctxReqSession(http.MethodPost, "/concierge/ask", "question=tomato", sess))

	body := rec.Body.String()
	for _, want := range []string{
		"AI agent operated by noor", // declaration
		"general guidance only",     // disclaimer
		"consultancy engagement",    // escalation
	} {
		if !strings.Contains(body, want) {
			t.Errorf("consumer drawer must show safeguard %q; body = %s", want, body)
		}
	}
	last := sess.Concierge[len(sess.Concierge)-1]
	if last.Role != "concierge" || last.Safeguards == nil {
		t.Fatalf("reply turn should carry the safeguards envelope: %+v", last)
	}
}

func TestParseConciergeSafeguards(t *testing.T) {
	withSG := []byte(`{"result":{"answer":"x"},"safeguards":` +
		`{"ai_declaration":"AI","guidance_disclaimer":"","escalation_path":{"description":"esc"}}}`)
	sg := parseConciergeSafeguards(withSG)
	if sg == nil || sg.AIDeclaration != "AI" || sg.Escalation != "esc" {
		t.Fatalf("expected parsed safeguards, got %+v", sg)
	}
	// Front-door /v1/concierge/chat shape carries no safeguards key → nil; the handler
	// injects a static baseline declaration so the drawer still shows a disclosure.
	if parseConciergeSafeguards([]byte(`{"result":{"reply":"hi"}}`)) != nil {
		t.Error("absent safeguards key should yield nil")
	}
	// An all-empty envelope is treated as absent.
	if parseConciergeSafeguards([]byte(`{"safeguards":{}}`)) != nil {
		t.Error("empty safeguards envelope should yield nil")
	}
}
