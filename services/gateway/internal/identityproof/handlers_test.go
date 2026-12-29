package identityproof

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyelock/collective/adapters/channels"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

const (
	member = "11111111-1111-1111-1111-111111111111"
	linkID = "22222222-2222-2222-2222-222222222222"
	integ  = "33333333-3333-3333-3333-333333333333"
)

type resolver struct{}

func (resolver) Resolve(context.Context, string) (string, error) { return "c-uuid", nil }

type fakeStore struct {
	link      Link
	notFound  bool
	sender    string
	outcome   Outcome
	issueErr  error
	err       error
	issued    []Challenge
	cancelled []string
	confirmed []string // code, sender
}

func (s *fakeStore) Link(context.Context, string, string, string) (Link, bool, error) {
	return s.link, !s.notFound, s.err
}
func (s *fakeStore) NotificationSender(context.Context, string) (string, error) { return s.sender, nil }
func (s *fakeStore) Issue(_ context.Context, c Challenge) (string, time.Time, error) {
	if s.issueErr != nil {
		return "", time.Time{}, s.issueErr
	}
	s.issued = append(s.issued, c)
	return "challenge", time.Unix(0, 0), nil
}
func (s *fakeStore) Cancel(_ context.Context, _, id string) error {
	s.cancelled = append(s.cancelled, id)
	return nil
}
func (s *fakeStore) Confirm(_ context.Context, _, _, _, code, sender string) (Outcome, error) {
	s.confirmed = []string{code, sender}
	return s.outcome, nil
}

type fakeIntegrations struct {
	integration Integration
	missing     bool
	creds       map[string]string
}

func (f fakeIntegrations) Lookup(context.Context, string, string) (Integration, bool, error) {
	return f.integration, !f.missing, nil
}
func (f fakeIntegrations) Credentials(context.Context, string) (map[string]string, error) {
	return f.creds, nil
}

type fakeSender struct {
	status string
	err    func(code string) error
	sent   []channels.DeliveryRequest
}

func (s *fakeSender) Dispatch(_ context.Context, _ string, _ map[string]string, d channels.DeliveryRequest) (string, error) {
	s.sent = append(s.sent, d)
	if s.err != nil {
		return channels.StatusRetry, s.err(d.Preview)
	}
	if s.status != "" {
		return s.status, nil
	}
	return channels.StatusOK, nil
}

type handlerTest struct {
	store  *fakeStore
	sender *fakeSender
	log    strings.Builder
	deps   *Deps
}

func newHandlerTest(link Link, in fakeIntegrations) *handlerTest {
	h := &handlerTest{store: &fakeStore{link: link}, sender: &fakeSender{}}
	h.deps = &Deps{
		Logger:      slog.New(slog.NewTextHandler(&h.log, nil)),
		Collectives: resolver{}, Store: h.store, Integrations: in, Sender: h.sender, WebURL: "https://web.invalid",
	}
	return h
}

func call(handler http.HandlerFunc, id, body string) (int, map[string]string) {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r = r.WithContext(authctx.WithIdentity(r.Context(), member, "c0", "", "ann"))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	handler(w, r)
	out := map[string]string{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func slackLink() Link {
	return Link{Adapter: "slack", Address: "U012ABC", IntegrationID: integ, Username: "ann"}
}

func owned(kind string, creds map[string]string) fakeIntegrations {
	return fakeIntegrations{integration: Integration{Kind: kind, CollectiveOwned: true}, creds: creds}
}

func TestHandleStartProof_Code(t *testing.T) {
	h := newHandlerTest(slackLink(), owned("slack", nil))
	status, out := call(h.deps.HandleStartProof, linkID, "")
	if status != http.StatusOK || out["method"] != "code" || out["line"] != "" || out["expires_at"] == "" {
		t.Fatalf("answer %d %v", status, out)
	}
	code := h.store.issued[0].Code
	msg := h.sender.sent[0]
	if msg.Address != "U012ABC" || msg.CollectiveSlug != "c0" || !strings.Contains(msg.Preview, code) || !strings.Contains(msg.Preview, "Member ann") {
		t.Errorf("message %+v", msg)
	}
	if msg.ReplyTo != "" || msg.ReplyToken != "" || msg.SubjectID != "" {
		t.Errorf("the message can be replied to: %+v", msg)
	}
	for _, v := range out {
		if strings.Contains(v, code) {
			t.Errorf("the answer carries the code: %v", out)
		}
	}
	if strings.Contains(h.log.String(), code) {
		t.Errorf("the code is logged: %s", h.log.String())
	}
}

func TestHandleStartProof_UnsentCodeIsCancelledAndNotLogged(t *testing.T) {
	h := newHandlerTest(slackLink(), owned("slack", nil))
	// A server may quote what it refuses.
	h.sender.err = func(message string) error { return errors.New("refused: " + message) }
	status, _ := call(h.deps.HandleStartProof, linkID, "")
	if status != http.StatusBadGateway || len(h.store.cancelled) != 1 {
		t.Fatalf("status %d, cancelled %v", status, h.store.cancelled)
	}
	if strings.Contains(h.log.String(), h.store.issued[0].Code) || !strings.Contains(h.log.String(), "[code]") {
		t.Errorf("log: %s", h.log.String())
	}
	h.sender.err, h.sender.status = nil, channels.StatusPermanentFailure
	if status, _ := call(h.deps.HandleStartProof, linkID, ""); status != http.StatusBadGateway {
		t.Errorf("status %d for a permanent failure", status)
	}
}

func TestHandleStartProof_Comment(t *testing.T) {
	for _, kind := range []string{"github", "jira"} {
		h := newHandlerTest(Link{Adapter: kind, Address: "ann", IntegrationID: integ, Username: "ann"},
			owned(kind, map[string]string{"webhook_secret": "s"}))
		status, out := call(h.deps.HandleStartProof, linkID, "")
		if status != http.StatusOK || out["method"] != "comment" || out["line"] != Line("ann", h.store.issued[0].Code) {
			t.Fatalf("%s: answer %d %v", kind, status, out)
		}
		if len(h.sender.sent) != 0 {
			t.Errorf("%s: a message was sent", kind)
		}
	}
}

func TestHandleStartProof_Email(t *testing.T) {
	link := Link{Adapter: "email", Address: "ann@example.invalid", Username: "ann"}
	h := newHandlerTest(link, fakeIntegrations{creds: map[string]string{"smtp_host": "h"}})
	status, out := call(h.deps.HandleStartProof, linkID, "")
	if status != http.StatusConflict || !strings.Contains(out["reason"], "no notification sender") || len(h.store.issued) != 0 {
		t.Fatalf("no sender: %d %v", status, out)
	}
	h.store.sender = integ
	if status, out = call(h.deps.HandleStartProof, linkID, ""); status != http.StatusOK || len(h.sender.sent) != 1 {
		t.Fatalf("answer %d %v", status, out)
	}
	for _, bad := range []string{"not-an-address", "a@example.invalid, b@example.invalid", "Ann <ann@example.invalid>", "a@example.invalid\r\nBcc: b@x"} {
		h.store.link.Address = bad
		if status, _ := call(h.deps.HandleStartProof, linkID, ""); status != http.StatusBadRequest {
			t.Errorf("%q: status %d", bad, status)
		}
	}
}

func TestHandleStartProof_Refusals(t *testing.T) {
	secret := map[string]string{"webhook_secret": "s"}
	github := Link{Adapter: "github", Address: "ann", IntegrationID: integ}
	for name, tc := range map[string]struct {
		link   Link
		in     fakeIntegrations
		reason string
	}{
		"a channel id":       {Link{Adapter: "slack", Address: "C012ABC", IntegrationID: integ}, owned("slack", nil), "not a name or a channel"},
		"a name":             {Link{Adapter: "slack", Address: "@ann", IntegrationID: integ}, owned("slack", nil), "not a name or a channel"},
		"no integration":     {Link{Adapter: "github", Address: "ann"}, owned("github", secret), "names no integration"},
		"a gone integration": {github, fakeIntegrations{missing: true}, "not available"},
		"another kind":       {github, owned("jira", secret), "not available"},
		"another's own":      {github, fakeIntegrations{integration: Integration{Kind: "github", OwnerPartnerID: "someone"}, creds: secret}, "not available"},
		"no webhook secret":  {github, owned("github", map[string]string{}), "no webhook secret"},
		"an unknown kind":    {Link{Adapter: "carrier-pigeon"}, fakeIntegrations{}, "cannot be proven"},
	} {
		h := newHandlerTest(tc.link, tc.in)
		status, out := call(h.deps.HandleStartProof, linkID, "")
		if status != http.StatusBadRequest || !strings.Contains(out["reason"], tc.reason) || len(h.store.issued) != 0 {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
}

func TestHandleStartProof_LimitAndOwnership(t *testing.T) {
	h := newHandlerTest(slackLink(), owned("slack", nil))
	h.store.issueErr = ErrTooMany
	if status, _ := call(h.deps.HandleStartProof, linkID, ""); status != http.StatusTooManyRequests {
		t.Errorf("limit: %d", status)
	}
	h.store.issueErr = errors.New("down")
	if status, _ := call(h.deps.HandleStartProof, linkID, ""); status != http.StatusInternalServerError {
		t.Errorf("store failure: %d", status)
	}
	h.store.link.Proven = true
	if status, _ := call(h.deps.HandleStartProof, linkID, ""); status != http.StatusConflict {
		t.Errorf("proven: %d", status)
	}
	h.store.notFound = true
	for _, id := range []string{linkID, "not-a-uuid"} {
		if status, _ := call(h.deps.HandleStartProof, id, ""); status != http.StatusNotFound {
			t.Errorf("%s: %d", id, status)
		}
	}
	h.store.err = errors.New("down")
	if status, _ := call(h.deps.HandleConfirmProof, linkID, `{"code":"x"}`); status != http.StatusInternalServerError {
		t.Errorf("link read failure: %d", status)
	}
	if len(h.sender.sent) != 0 {
		t.Errorf("sent %d messages", len(h.sender.sent))
	}
}

func TestHandleConfirmProof(t *testing.T) {
	for _, tc := range []struct {
		outcome Outcome
		status  int
		reason  string
	}{
		{Proven, http.StatusOK, ""},
		{Held, http.StatusConflict, "already proven by another member"},
		{Wrong, http.StatusBadRequest, "wrong code"},
		{Gone, http.StatusBadRequest, "no code is waiting"},
	} {
		h := newHandlerTest(slackLink(), owned("slack", nil))
		h.store.outcome = tc.outcome
		status, out := call(h.deps.HandleConfirmProof, linkID, `{"code":" abcd2345 "}`)
		if status != tc.status || !strings.Contains(out["reason"], tc.reason) {
			t.Errorf("outcome %d: %d %v", tc.outcome, status, out)
		}
		if h.store.confirmed[0] != "ABCD2345" || h.store.confirmed[1] != "" {
			t.Errorf("confirmed with %v", h.store.confirmed)
		}
	}

	email := newHandlerTest(Link{Adapter: "email", Address: "a@example.invalid"}, fakeIntegrations{})
	if status, _ := call(email.deps.HandleConfirmProof, linkID, `{"code":"x"}`); status != http.StatusConflict {
		t.Errorf("no sender: %d", status)
	}
	email.store.sender, email.store.outcome = integ, Proven
	if status, _ := call(email.deps.HandleConfirmProof, linkID, `{"code":"x"}`); status != http.StatusOK || email.store.confirmed[1] != integ {
		t.Errorf("email: %d, confirmed %v", status, email.store.confirmed)
	}
	for _, body := range []string{``, `{}`, `{"code":" "}`, `{"code":"` + strings.Repeat("a", 2000) + `"}`} {
		if status, _ := call(email.deps.HandleConfirmProof, linkID, body); status != http.StatusBadRequest {
			t.Errorf("body %.20q: %d", body, status)
		}
	}
}
