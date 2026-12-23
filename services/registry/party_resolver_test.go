package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/libs/auth"
)

// The central party resolver (ADR-0084). The per-kind SQL (not-found,
// cross-collective denial against the real interactions/review/consultancy/
// role_assignments tables) is exercised by the e2e SQL layer; here we table-test
// the kind-dispatch + membership semantics through the seam, and the internal
// read's call-token guard.

func TestValidBindContextKind(t *testing.T) {
	for _, k := range []string{partyKindCollaboration, partyKindProject, partyKindReview, partyKindConsultancy, "agent"} {
		if !validBindContextKind(k) {
			t.Errorf("kind %q should be bindable", k)
		}
	}
	for _, k := range []string{"", "forum", "discussion", "AGENT", "collaboration "} {
		if validBindContextKind(k) {
			t.Errorf("kind %q should NOT be bindable", k)
		}
	}
}

// 'discussion' is a party kind (ADR-0087) but stays non-bindable: the party
// vocabulary and the store-bindability vocabulary are separate decisions.
func TestIsPartyKind(t *testing.T) {
	for _, k := range []string{partyKindCollaboration, partyKindProject, partyKindReview, partyKindConsultancy, partyKindDiscussion} {
		if !isPartyKind(k) {
			t.Errorf("kind %q should be a party kind", k)
		}
	}
	for _, k := range []string{"", "agent", "skill", "forum", "DISCUSSION"} {
		if isPartyKind(k) {
			t.Errorf("kind %q should NOT be a party kind", k)
		}
	}
}

// IsParty is Parties + containment: a real party is admitted; a non-party, an
// absent context, and an unknown kind all deny without error.
func TestFakePartyResolver_IsParty(t *testing.T) {
	r := fakePartyResolver{parties: map[string][]string{
		"collaboration/ask-1": {"p-asker", "p-owner"},
		"review/rev-1":        {"p-asker", "p-target"},
		"consultancy/con-1":   {"p-provider", "p-client"},
		"project/proj-1":      {"p-a", "p-b", "p-c"},
	}}
	cases := []struct {
		kind, id, who string
		want          bool
	}{
		{"collaboration", "ask-1", "p-asker", true},
		{"collaboration", "ask-1", "p-owner", true},
		{"collaboration", "ask-1", "p-stranger", false},
		{"review", "rev-1", "p-target", true},
		{"consultancy", "con-1", "p-client", true},
		{"consultancy", "con-1", "p-provider", true},
		{"project", "proj-1", "p-c", true},            // a project admits every member
		{"project", "proj-1", "p-x", false},           // a non-member
		{"collaboration", "absent", "p-asker", false}, // absent context → deny
		{"agent", "ag-1", "p-asker", false},           // not a party kind → deny
	}
	for _, c := range cases {
		got, err := r.IsParty(context.Background(), "c0", c.kind, c.id, c.who)
		if err != nil {
			t.Fatalf("IsParty(%s/%s,%s) err: %v", c.kind, c.id, c.who, err)
		}
		if got != c.want {
			t.Errorf("IsParty(%s/%s,%s) = %v, want %v", c.kind, c.id, c.who, got, c.want)
		}
	}
}

func TestFakePartyResolver_ErrorPropagates(t *testing.T) {
	r := fakePartyResolver{err: errors.New("db down")}
	if _, err := r.IsParty(context.Background(), "c0", "review", "rev-1", "p"); err == nil {
		t.Fatal("expected error to propagate")
	}
}

// --- internal parties read --------------------------------------------------

// fakeCallTokens fakes the call-token verifier. ok controls acceptance; claims is
// what a successful verify yields (notably CollectiveID — the tenant scope).
type fakeCallTokens struct {
	ok         bool
	gotAud     string
	collective string
	caller     string // caller_partner_id; "p-caller" when empty
}

func (f *fakeCallTokens) VerifyCallToken(_ *http.Request, _, audience string) (auth.CallTokenClaims, bool) {
	f.gotAud = audience
	if !f.ok {
		return auth.CallTokenClaims{}, false
	}
	caller := f.caller
	if caller == "" {
		caller = "p-caller"
	}
	return auth.CallTokenClaims{CollectiveID: f.collective, CallerPartnerID: caller}, true
}

func internalServer(parties map[string][]string, ct *fakeCallTokens) *server {
	return &server{
		logger:     discardLogger(),
		parties:    fakePartyResolver{parties: parties},
		callTokens: ct,
	}
}

func internalReq(kind, id string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/v1/internal/contexts/"+kind+"/"+id+"/parties", nil)
	r.Header.Set("Authorization", "Bearer tok")
	r.SetPathValue("kind", kind)
	r.SetPathValue("id", id)
	return r
}

func TestInternalParties_ValidTokenResolves(t *testing.T) {
	ct := &fakeCallTokens{ok: true, collective: "c-uuid"}
	s := internalServer(map[string][]string{"review/rev-1": {"p-asker", "p-target"}}, ct)
	rec := httptest.NewRecorder()
	s.handleInternalParties(rec, internalReq("review", "rev-1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if ct.gotAud != internalPartiesAudience {
		t.Errorf("audience = %q, want %q", ct.gotAud, internalPartiesAudience)
	}
}

func TestInternalParties_NoTokenDenied(t *testing.T) {
	s := internalServer(nil, &fakeCallTokens{ok: false})
	rec := httptest.NewRecorder()
	s.handleInternalParties(rec, internalReq("review", "rev-1"))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code=%d, want 401", rec.Code)
	}
}

func TestInternalParties_NilVerifierFailsClosed(t *testing.T) {
	s := &server{logger: discardLogger(), parties: fakePartyResolver{}}
	rec := httptest.NewRecorder()
	s.handleInternalParties(rec, internalReq("review", "rev-1"))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code=%d, want 401 (fail closed)", rec.Code)
	}
}

func TestInternalParties_AbsentContextIs404(t *testing.T) {
	ct := &fakeCallTokens{ok: true, collective: "c-uuid"}
	s := internalServer(map[string][]string{}, ct) // no contexts
	rec := httptest.NewRecorder()
	s.handleInternalParties(rec, internalReq("consultancy", "con-x"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("absent context = %d, want 404", rec.Code)
	}
}

// The token's collective scopes the resolve (ADR-0014): the resolver is keyed only
// by what the verified token asserts, never a caller-supplied collective param.
func TestInternalParties_ResolvesWithinTokenCollective(t *testing.T) {
	ct := &fakeCallTokens{ok: true, collective: "c-uuid"}
	s := internalServer(map[string][]string{"project/proj-1": {"p-a"}}, ct)
	rec := httptest.NewRecorder()
	s.handleInternalParties(rec, internalReq("project", "proj-1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d, want 200", rec.Code)
	}
}
