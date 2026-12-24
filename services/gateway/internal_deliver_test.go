package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/adapters/channels"
	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

// deliverServer wires a gateway with the real delivery registry (email + slack
// factories) so the handler exercises NewXAdapterFromCreds end to end.
func deliverServer(pi integrations.Store) *server {
	signer, _ := auth.GenerateSigner(gwIssuer)
	reg := channels.NewRegistry()
	reg.Register("email", func(c map[string]string) channels.ChannelAdapter { return channels.NewEmailAdapterFromCreds(c, nil) })
	reg.Register("slack", func(c map[string]string) channels.ChannelAdapter { return channels.NewSlackAdapterFromCreds(c, nil) })
	return &server{
		logger:              discardLogger(),
		signer:              signer,
		partnerIntegrations: pi,
		delivery:            reg,
	}
}

func mintDeliverToken(s *server) string {
	tok, _ := s.signer.Mint(auth.CallTokenClaims{RequestID: "req-d", CollectiveID: vUUID}, internalDeliverAudience, 0)
	return tok
}

func postDeliver(s *server, bearer, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/internal/deliver", strings.NewReader(body))
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	s.handleInternalDeliver(rec, r)
	return rec
}

func deliverBody(adapter, address string) string {
	return `{"collective_id":"` + vUUID + `","integration_id":"` + vUUID + `","adapter":"` + adapter +
		`","address":"` + address + `","type":"question_received","subject_id":"` + vUUID +
		`","preview":"hi","recipient_name":"Kai","collective_slug":"c0","deep_link":"http://web/inbox"}`
}

func TestInternalDeliver_Auth(t *testing.T) {
	s := deliverServer(&fakePartnerIntegrationStore{})
	t.Run("no token → 401", func(t *testing.T) {
		if rec := postDeliver(s, "", deliverBody("slack", "C1")); rec.Code != http.StatusUnauthorized {
			t.Errorf("code = %d", rec.Code)
		}
	})
	t.Run("wrong audience → 401", func(t *testing.T) {
		tok, _ := s.signer.Mint(auth.CallTokenClaims{CollectiveID: vUUID}, internalDispatchAudience, 0)
		if rec := postDeliver(s, tok, deliverBody("slack", "C1")); rec.Code != http.StatusUnauthorized {
			t.Errorf("code = %d", rec.Code)
		}
	})
}

func TestInternalDeliver_Validation(t *testing.T) {
	s := deliverServer(&fakePartnerIntegrationStore{})
	tok := mintDeliverToken(s)
	cases := []struct{ name, body string }{
		{"bad json", `{`},
		{"bad integration_id", `{"collective_id":"` + vUUID + `","integration_id":"x","adapter":"slack","address":"C1"}`},
		{"missing adapter", `{"collective_id":"` + vUUID + `","integration_id":"` + vUUID + `","adapter":"","address":"C1"}`},
		{"missing address", `{"collective_id":"` + vUUID + `","integration_id":"` + vUUID + `","adapter":"slack","address":""}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if rec := postDeliver(s, tok, tc.body); rec.Code != http.StatusBadRequest {
				t.Errorf("code = %d, body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestInternalDeliver_CollectiveMismatch(t *testing.T) {
	s := deliverServer(&fakePartnerIntegrationStore{})
	body := `{"collective_id":"` + vCaller + `","integration_id":"` + vUUID + `","adapter":"slack","address":"C1"}`
	if rec := postDeliver(s, mintDeliverToken(s), body); rec.Code != http.StatusForbidden {
		t.Errorf("code = %d, want 403", rec.Code)
	}
}

func TestInternalDeliver_CarrierGone(t *testing.T) {
	// A vanished carrier is a permanent failure (re-enroll), not a retry.
	s := deliverServer(&fakePartnerIntegrationStore{credsErr: pgx.ErrNoRows})
	rec := postDeliver(s, mintDeliverToken(s), deliverBody("slack", "C1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	var resp deliverResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Status != channels.StatusPermanentFailure {
		t.Errorf("status = %q, want permanent_failure", resp.Status)
	}
}

func TestInternalDeliver_CarrierOwnerDeactivated(t *testing.T) {
	// Retrying cannot help while the owner is deactivated (ADR-0144).
	s := deliverServer(&fakePartnerIntegrationStore{credsErr: integrations.ErrOwnerDeactivated})
	rec := postDeliver(s, mintDeliverToken(s), deliverBody("slack", "C1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	var resp deliverResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Status != channels.StatusPermanentFailure {
		t.Errorf("status = %q, want permanent_failure", resp.Status)
	}
}

func TestInternalDeliver_UnknownAdapter(t *testing.T) {
	s := deliverServer(&fakePartnerIntegrationStore{credsResult: map[string]string{"bot_token": "x"}})
	rec := postDeliver(s, mintDeliverToken(s), deliverBody("telegram", "C1"))
	var resp deliverResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusOK || resp.Status != channels.StatusPermanentFailure {
		t.Errorf("code=%d status=%q, want 200 permanent_failure", rec.Code, resp.Status)
	}
}

func TestInternalDeliver_SlackSuccess(t *testing.T) {
	// Real slack factory + client against a fake chat.postMessage; verifies
	// the route's creds reach the adapter and the OK verdict is returned.
	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer slackSrv.Close()
	pi := &fakePartnerIntegrationStore{credsResult: map[string]string{"api_base": slackSrv.URL, "bot_token": "xoxb-route"}}
	s := deliverServer(pi)

	rec := postDeliver(s, mintDeliverToken(s), deliverBody("slack", "C12345"))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp deliverResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Status != channels.StatusOK {
		t.Errorf("status = %q, want ok", resp.Status)
	}
	if pi.lastCredsID != vUUID {
		t.Errorf("resolved creds for %q, want %q", pi.lastCredsID, vUUID)
	}
}

// capturingAdapter records what the handler asks a channel to deliver.
type capturingAdapter struct{ got *channels.DeliveryRequest }

func (capturingAdapter) Type() string { return "capture" }

func (c capturingAdapter) Deliver(_ context.Context, d channels.DeliveryRequest) (string, error) {
	*c.got = d
	return channels.StatusOK, nil
}

// A member is sent the reply token for that thread; anyone else is sent none.
func TestInternalDeliver_ReplyToken(t *testing.T) {
	s := deliverServer(&fakePartnerIntegrationStore{})
	var got channels.DeliveryRequest
	s.delivery.Register("capture", func(map[string]string) channels.ChannelAdapter { return capturingAdapter{&got} })

	body := strings.TrimSuffix(deliverBody("capture", "k@x.io"), "}")
	postDeliver(s, mintDeliverToken(s), body+`,"recipient_id":"`+vCaller+`"}`)
	if !s.signer.VerifyReplyToken(got.ReplyToken, vUUID, vCaller, vUUID) {
		t.Errorf("member's token %q does not verify", got.ReplyToken)
	}
	postDeliver(s, mintDeliverToken(s), body+`}`)
	if got.ReplyToken != "" {
		t.Errorf("a recipient who is not a member was sent token %q", got.ReplyToken)
	}
}
