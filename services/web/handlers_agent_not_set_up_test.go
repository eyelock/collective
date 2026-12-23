package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseConciergeResponse_AgentNotSetUpShowsGatewayReason(t *testing.T) {
	body := []byte(`{"status":"error","reason":"This agent is not set up yet.","result":{"error":"This agent is not set up yet."}}`)
	reply, errMsg := parseConciergeResponse(body, http.StatusOK, nil)
	if reply != "" || errMsg != "This agent is not set up yet." {
		t.Errorf("reply = %q, errMsg = %q", reply, errMsg)
	}
}

func TestParseConciergeResponse_OutageKeepsItsMessage(t *testing.T) {
	body := []byte(`{"status":"error","result":{"error":"partner runtime unavailable"}}`)
	_, errMsg := parseConciergeResponse(body, http.StatusOK, nil)
	if errMsg != "That agent's runtime is currently unavailable — try again shortly." {
		t.Errorf("errMsg = %q", errMsg)
	}
}

func TestHandleConciergeConfirm_AgentNotSetUpShowsGatewayReason(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/concierge/confirmations/conf-1/confirm", http.StatusOK,
		`{"status":"error","reason":"This agent is not set up yet.","agent_name":"release-notes","result":{"error":"This agent is not set up yet."}}`)
	s := newTestServer(t, nil, gw, nil)
	sess := testSession()
	sess.Concierge = []conciergeTurn{{Role: "concierge", Confirmation: &conciergeConfirmation{ID: "conf-1", AgentName: "release-notes"}}}

	rec := httptest.NewRecorder()
	req := ctxReqSession(http.MethodPost, "/concierge/confirmations/conf-1/confirm", "", sess)
	req.SetPathValue("id", "conf-1")
	s.handleConciergeConfirm(rec, req)

	if !strings.Contains(rec.Body.String(), "This agent is not set up yet.") {
		t.Errorf("expected the gateway's reason in the thread, got: %s", rec.Body.String())
	}
}
