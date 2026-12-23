package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

type fakeInviteAcceptor struct {
	desc         *inviteDescriptor
	descStatus   int
	descErr      error
	res          *memberAcceptResult
	status       int
	err          error
	gotPartnerID string
	gotUser      string
	gotDisplay   string
}

func (f *fakeInviteAcceptor) DescribeInvitation(context.Context, string) (*inviteDescriptor, int, error) {
	return f.desc, f.descStatus, f.descErr
}

func (f *fakeInviteAcceptor) AcceptInvitation(_ context.Context, _, partnerID, username, displayName string) (*memberAcceptResult, int, error) {
	f.gotPartnerID = partnerID
	f.gotUser = username
	f.gotDisplay = displayName
	return f.res, f.status, f.err
}

// fakeIdP is an identityProvider stub (ADR-0120, promoted to the seam name by
// ADR-0163 S1): records the create call and can simulate conflicts/failures;
// tracks whether a rollback delete was issued. Shared with
// handlers_member_offboard_test.go.
type fakeIdP struct {
	createID   string
	createErr  error
	createStat int
	deleted    bool
	disableErr error
	enableErr  error
	deleteErr  error
}

func (f *fakeIdP) Configured() bool { return true }
func (f *fakeIdP) DisableUser(context.Context, string, string) error {
	return f.disableErr
}
func (f *fakeIdP) EnableUser(context.Context, string, string) error {
	return f.enableErr
}
func (f *fakeIdP) CreateUser(context.Context, string, string, string, string, string, string) (kcCreateResult, error) {
	return kcCreateResult{UserID: f.createID, Status: f.createStat}, f.createErr
}
func (f *fakeIdP) DeleteUser(context.Context, string, string) error {
	f.deleted = true
	return f.deleteErr
}

func acceptServer(a inviteAcceptor, kc identityProvider) *server {
	signer, _ := auth.GenerateSigner("http://gateway.local")
	return &server{logger: discardLogger(), signer: signer, invites: a, kc: kc}
}

// TestRegistryClientAcceptInvitation_Success drives the real registryClient
// against a stub registry — covers the success path (status read, body decode,
// the deferred Body.Close) including the supplied partner_id (ADR-0120).
func TestRegistryClientAcceptInvitation_Success(t *testing.T) {
	var gotPartnerID string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/internal/invitations/accept" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotPartnerID = body["partner_id"]
		_ = json.NewEncoder(w).Encode(memberAcceptResult{
			PartnerID: "sub-123", Username: "dana", CollectiveID: "c-uuid", CollectiveSlug: "c0", Tier: "partner",
		})
	}))
	defer ts.Close()

	rc := &registryClient{baseURL: ts.URL, http: ts.Client()}
	res, status, err := rc.AcceptInvitation(context.Background(), "raw-token", "sub-123", "dana", "Dana Lee")
	if err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if gotPartnerID != "sub-123" {
		t.Errorf("registry got partner_id=%q, want sub-123 (the KC sub)", gotPartnerID)
	}
	if res == nil || res.PartnerID != "sub-123" || res.Tier != "partner" {
		t.Fatalf("result = %+v", res)
	}
}

// TestRegistryClientDescribeInvitation drives the real registryClient describe
// method against a stub registry (the seam tests use the fake).
func TestRegistryClientDescribeInvitation(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/invitations/describe" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(inviteDescriptor{Tier: "partner", Email: "a@b.io", CollectiveSlug: "c0"})
	}))
	defer ts.Close()
	rc := &registryClient{baseURL: ts.URL, http: ts.Client()}
	d, status, err := rc.DescribeInvitation(context.Background(), "raw")
	if err != nil || status != http.StatusOK {
		t.Fatalf("describe: status=%d err=%v", status, err)
	}
	if d == nil || d.Tier != "partner" || d.Email != "a@b.io" || d.CollectiveSlug != "c0" {
		t.Fatalf("descriptor = %+v", d)
	}
}

func TestHandleAcceptInvitation(t *testing.T) {
	newHappy := func() *fakeInviteAcceptor {
		return &fakeInviteAcceptor{
			desc:       &inviteDescriptor{Tier: "partner", Email: "dana@example.com", CollectiveSlug: "c0"},
			descStatus: 200,
			res:        &memberAcceptResult{PartnerID: "sub-123", Username: "dana", CollectiveID: "c-uuid", CollectiveSlug: "c0", Tier: "partner"},
			status:     200,
		}
	}
	body := `{"token":"raw-abc","username":"dana","display_name":"Dana Lee","password":"hunter2hunter"}`

	t.Run("creates KC user, provisions with sub as partner_id, NO member token", func(t *testing.T) {
		happy := newHappy()
		kc := &fakeIdP{createID: "sub-123", createStat: 201}
		s := acceptServer(happy, kc)
		rec := httptest.NewRecorder()
		s.handleAcceptInvitation(rec, httptest.NewRequest(http.MethodPost, "/v1/invitations/accept", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		// The KC user's id is supplied to the registry as partner_id.
		if happy.gotPartnerID != "sub-123" {
			t.Errorf("registry got partner_id=%q, want the KC sub sub-123", happy.gotPartnerID)
		}
		if happy.gotUser != "dana" || happy.gotDisplay != "Dana Lee" {
			t.Errorf("forwarded user=%q display=%q", happy.gotUser, happy.gotDisplay)
		}
		// No member token in the response — the invitee logs in via OIDC.
		var resp map[string]any
		mustJSON(t, rec, &resp)
		if _, hasToken := resp["token"]; hasToken {
			t.Error("response must NOT carry a member token anymore (ADR-0120)")
		}
		if resp["tier"] != "partner" {
			t.Errorf("tier = %v, want partner", resp["tier"])
		}
	})

	t.Run("missing password → 400", func(t *testing.T) {
		s := acceptServer(newHappy(), &fakeIdP{})
		rec := httptest.NewRecorder()
		s.handleAcceptInvitation(rec, httptest.NewRequest(http.MethodPost, "/v1/invitations/accept", strings.NewReader(`{"token":"x","username":"dana"}`)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})

	t.Run("KC username/email conflict → 409", func(t *testing.T) {
		kc := &fakeIdP{createStat: http.StatusConflict, createErr: errAgentNotFound}
		s := acceptServer(newHappy(), kc)
		rec := httptest.NewRecorder()
		s.handleAcceptInvitation(rec, httptest.NewRequest(http.MethodPost, "/v1/invitations/accept", strings.NewReader(body)))
		if rec.Code != http.StatusConflict {
			t.Fatalf("code = %d, want 409", rec.Code)
		}
	})

	t.Run("registry accept failure rolls back the KC user", func(t *testing.T) {
		happy := newHappy()
		happy.status = 409
		happy.err = errAgentNotFound
		kc := &fakeIdP{createID: "sub-123", createStat: 201}
		s := acceptServer(happy, kc)
		rec := httptest.NewRecorder()
		s.handleAcceptInvitation(rec, httptest.NewRequest(http.MethodPost, "/v1/invitations/accept", strings.NewReader(body)))
		if rec.Code != http.StatusConflict {
			t.Fatalf("code = %d, want 409", rec.Code)
		}
		if !kc.deleted {
			t.Error("expected the KC user to be rolled back (deleted) after registry failure")
		}
	})

	t.Run("describe 404 is mirrored, no KC user created", func(t *testing.T) {
		d := &fakeInviteAcceptor{descStatus: 404, descErr: errAgentNotFound}
		kc := &fakeIdP{}
		s := acceptServer(d, kc)
		rec := httptest.NewRecorder()
		s.handleAcceptInvitation(rec, httptest.NewRequest(http.MethodPost, "/v1/invitations/accept", strings.NewReader(body)))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
		if kc.deleted {
			t.Error("no rollback should occur when nothing was created")
		}
	})
}

// The middleware admits a collective-issued member token once enabled, stamping
// the same partner identity a Keycloak JWT would (ADR-0045).
func TestMiddlewareAcceptsMemberToken(t *testing.T) {
	signer, _ := auth.GenerateSigner("http://gateway.local")
	a := &Authenticator{logger: discardLogger(), members: admitAll}
	a.EnableMemberTokens(signer.PublicJWKS(), signer.Issuer())

	tok, _ := signer.MintMemberToken(auth.MemberTokenClaims{
		PartnerID: "p-member", CollectiveID: "c-uuid", CollectiveSlug: "c0", Tier: "contractor", Username: "devi",
	}, 0)

	var gotPartner, gotCollective, gotUsername string
	h := a.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		gotPartner = authctx.PartnerID(r.Context())
		gotCollective = authctx.CollectiveSlug(r.Context())
		gotUsername = authctx.Username(r.Context())
	}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/inbox", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	h.ServeHTTP(rec, req)

	if gotPartner != "p-member" {
		t.Errorf("partner = %q, want p-member", gotPartner)
	}
	if gotCollective != "c0" {
		t.Errorf("collective slug = %q, want c0", gotCollective)
	}
	// ADR-0150 — the member-token path stamps username into context too, the
	// same as the Keycloak JWT path, so a platform-model-admin check works
	// regardless of which auth path the caller came in on.
	if gotUsername != "devi" {
		t.Errorf("username = %q, want devi", gotUsername)
	}
}

func TestMiddlewareRejectsGarbageWhenMemberEnabled(t *testing.T) {
	signer, _ := auth.GenerateSigner("http://gateway.local")
	a := &Authenticator{logger: discardLogger()}
	a.EnableMemberTokens(signer.PublicJWKS(), signer.Issuer())

	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/inbox", nil)
	req.Header.Set("Authorization", "Bearer not.a.real.token")
	h.ServeHTTP(rec, req)

	if served || rec.Code != http.StatusUnauthorized {
		t.Fatalf("garbage token: served=%v code=%d, want 401", served, rec.Code)
	}
}

func mustJSON(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decode body: %v (%s)", err, rec.Body.String())
	}
}

// TestTokenFromContext covers the tokenFromContext helper (was 0%).
func TestTokenFromContext(t *testing.T) {
	// Empty context → empty string.
	if got := authctx.Token(context.Background()); got != "" {
		t.Errorf("authctx.Token(empty) = %q, want empty", got)
	}
	// Context stamped by middleware → returns the token.
	ctx := authctx.WithToken(context.Background(), "bearer-xyz")
	if got := authctx.Token(ctx); got != "bearer-xyz" {
		t.Errorf("authctx.Token(stamped) = %q, want bearer-xyz", got)
	}
}

// TestMiddleware_NoInnerNoMember exercises the path where both a.inner and
// a.memberKeys are nil (e.g. startup without OIDC configured) and a valid-
// looking Bearer header is supplied — the middleware must return 401.
func TestMiddleware_NoInnerNoMember(t *testing.T) {
	a := &Authenticator{logger: discardLogger()} // inner == nil, memberKeys == nil
	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/inbox", nil)
	req.Header.Set("Authorization", "Bearer some.valid.looking.token")
	h.ServeHTTP(rec, req)

	if served || rec.Code != http.StatusUnauthorized {
		t.Errorf("no-inner/no-member: served=%v code=%d, want 401+unserved", served, rec.Code)
	}
	var body struct{ Reason string }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if !strings.Contains(body.Reason, "invalid token") {
		t.Errorf("reason = %q, want contains 'invalid token'", body.Reason)
	}
}

// TestMiddleware_MissingAuthHeader covers the missing-Authorization header path.
func TestMiddleware_MissingAuthHeader(t *testing.T) {
	a := &Authenticator{logger: discardLogger()}
	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/inbox", nil) // no Authorization header
	h.ServeHTTP(rec, req)

	if served || rec.Code != http.StatusUnauthorized {
		t.Errorf("missing header: served=%v code=%d, want 401", served, rec.Code)
	}
}
