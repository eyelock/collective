package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/auth"
)

func TestViewAgent(t *testing.T) {
	for name, tc := range map[string]struct {
		agent      Agent
		withConfig bool
		wantKeys   bool
		wantHosted bool
	}{
		"manager":                  {Agent{SystemPrompt: "p", RuntimeURL: "https://r.example"}, true, true, true},
		"manager, nothing set":     {Agent{}, true, true, false},
		"not a manager, hosted":    {Agent{SystemPrompt: "p", RuntimeURL: "https://r.example"}, false, false, true},
		"not a manager, not local": {Agent{SystemPrompt: "p"}, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(viewAgent(tc.agent, tc.withConfig))
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"system_prompt", "runtime_url"} {
				if _, ok := got[key]; ok != tc.wantKeys {
					t.Errorf("%s present = %v, want %v: %s", key, ok, tc.wantKeys, raw)
				}
			}
			if got["hosted"] != tc.wantHosted {
				t.Errorf("hosted = %v, want %v", got["hosted"], tc.wantHosted)
			}
		})
	}
}

func TestManagesAgent(t *testing.T) {
	const (
		owner = "00000000-0000-0000-0000-000000000001"
		other = "00000000-0000-0000-0000-000000000002"
	)
	owned := Agent{ID: "a1", OwnerScope: "partner", OwnerPartner: owner}
	collective := Agent{ID: "a2", OwnerScope: "collective"}
	// holds answers yes to exactly one permission at one scope.
	holds := func(permission, scopeType, scopeID string) *fakeRBAC {
		return &fakeRBAC{hasFn: func(p, st, sid string) (bool, error) {
			return p == permission && st == scopeType && sid == scopeID, nil
		}}
	}
	nothing := &fakeRBAC{}
	for name, tc := range map[string]struct {
		caller   string
		agent    Agent
		standing string
		rbac     *fakeRBAC
		want     bool
	}{
		"owner":                          {owner, owned, "partner", nothing, true},
		"owner who is now an associate":  {owner, owned, "associate", nothing, false},
		"owner who is now former":        {owner, owned, "former", nothing, false},
		"another partner":                {other, owned, "partner", nothing, false},
		"holds agent:edit there":         {other, owned, "partner", holds("agent:edit", "workspace", "w1"), true},
		"holds agent:edit elsewhere":     {other, owned, "partner", holds("agent:edit", "workspace", "w2"), false},
		"associate with agent:edit":      {other, owned, "associate", holds("agent:edit", "workspace", "w1"), false},
		"collective admin":               {other, collective, "partner", holds("agent:manage_collective", ScopeCollective, "c1"), true},
		"collective agent, not an admin": {other, collective, "partner", holds("agent:edit", "workspace", "w1"), false},
		"permission lookup fails":        {other, owned, "partner", &fakeRBAC{hasAllowed: true, hasErr: errors.New("down")}, false},
		"no caller":                      {"", collective, "partner", &fakeRBAC{hasAllowed: true}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := &server{
				logger:     discardLogger(),
				visibility: &fakeVisibilityDB{standing: map[string]string{tc.caller: tc.standing}},
				rbac:       tc.rbac,
				workspaces: &fakeWorkspaceStore{agentScope: "partner", scopeWsID: "w1"},
			}
			if got := s.managesAgent(context.Background(), "c1", tc.caller, tc.agent); got != tc.want {
				t.Errorf("managesAgent = %v, want %v", got, tc.want)
			}
		})
	}
}

// The internal read hands out the prompt and runtime address, so it must refuse
// everything but a call-token minted for it.
func TestHandleInternalAgentAccessRefuses(t *testing.T) {
	a, signer := callTokenFixture(t)
	s := &server{logger: discardLogger(), callTokens: a}
	mint := func(audience string) string {
		tok, err := signer.Mint(auth.CallTokenClaims{
			RequestID: "r1", CollectiveID: "c-uuid", CallerPartnerID: "p-1",
		}, audience, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	member, err := signer.MintMemberToken(auth.MemberTokenClaims{PartnerID: "p-1", CollectiveID: "c-uuid"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for name, header := range map[string]string{
		"no token":                           "",
		"a member's token":                   "Bearer " + member,
		"not a token":                        "Bearer nonsense",
		"call-token for the parties read":    "Bearer " + mint(internalPartiesAudience),
		"call-token for the visibility read": "Bearer " + mint(internalVisibilityAudience),
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/internal/agents/x/access", nil)
			r.Header.Set("Authorization", header)
			w := httptest.NewRecorder()
			s.handleInternalAgentAccess(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401: %s", w.Code, w.Body)
			}
		})
	}
}

// caller puts a verified identity on the request, as the middleware would.
func asCaller(r *http.Request, caller string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ctxKeyPartnerID, caller))
}

func TestShareSubjectFor(t *testing.T) {
	const member = "00000000-0000-0000-0000-000000000001"
	for name, tc := range map[string]struct {
		caller     string
		visibility *fakeVisibilityDB
		want       string
		wantOK     bool
	}{
		"partner":          {member, &fakeVisibilityDB{}, "", true},
		"associate":        {member, &fakeVisibilityDB{standing: map[string]string{member: "associate"}}, "partner:" + member, true},
		"former":           {member, &fakeVisibilityDB{standing: map[string]string{member: "former"}}, "partner:" + member, true},
		"no identity":      {"", &fakeVisibilityDB{}, "", true},
		"standing unknown": {member, &fakeVisibilityDB{err: errors.New("down")}, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := &server{logger: discardLogger(), visibility: tc.visibility}
			w := httptest.NewRecorder()
			got, ok := s.shareSubjectFor(w, asCaller(httptest.NewRequest(http.MethodGet, "/", nil), tc.caller), "c1")
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("= %q, %v; want %q, %v", got, ok, tc.want, tc.wantOK)
			}
			if !ok && w.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", w.Code)
			}
		})
	}
}

// A partner sees every agent without a lookup; an unreadable standing shows none.
func TestAgentVisibleWithoutLookup(t *testing.T) {
	const member = "00000000-0000-0000-0000-000000000001"
	r := asCaller(httptest.NewRequest(http.MethodGet, "/", nil), member)
	s := &server{logger: discardLogger(), visibility: &fakeVisibilityDB{}}
	if visible, ok := s.agentVisible(httptest.NewRecorder(), r, "c1", "a1"); !visible || !ok {
		t.Errorf("partner = %v, %v; want visible", visible, ok)
	}
	s.visibility = &fakeVisibilityDB{err: errors.New("down")}
	if visible, ok := s.agentVisible(httptest.NewRecorder(), r, "c1", "a1"); visible || ok {
		t.Errorf("standing unknown = %v, %v; want refused", visible, ok)
	}
}

func TestSharedWithSubject(t *testing.T) {
	got := sharedWithSubject("$1", "a.id", "$4")
	for _, want := range []string{"($4 = '' OR EXISTS", "pr.status = 'active'", "ps.collective_id = $1", "ps.agent_id = a.id", "ps.subject = $4"} {
		if !strings.Contains(got, want) {
			t.Errorf("predicate %q is missing %q", got, want)
		}
	}
}

func TestManagesAgentLookupFailures(t *testing.T) {
	const caller = "00000000-0000-0000-0000-000000000002"
	agent := Agent{ID: "a1", OwnerScope: "partner"}
	for name, s := range map[string]*server{
		"standing": {visibility: &fakeVisibilityDB{err: errors.New("down")}},
		"agent scope": {visibility: &fakeVisibilityDB{}, rbac: &fakeRBAC{hasAllowed: true},
			workspaces: &fakeWorkspaceStore{scopeErr: errors.New("down")}},
	} {
		t.Run(name, func(t *testing.T) {
			s.logger = discardLogger()
			if s.managesAgent(context.Background(), "c1", caller, agent) {
				t.Error("a failed lookup must not grant")
			}
		})
	}
}

func TestHandleInternalAgentAccessRejects(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000009"
	for name, tc := range map[string]struct {
		tokens     callTokenVerifier
		agentID    string
		wantStatus int
	}{
		"no verifier":             {nil, id, http.StatusUnauthorized},
		"agent id is not a UUID":  {&fakeCallTokens{ok: true}, "x", http.StatusBadRequest},
		"call-token names nobody": {&fakeCallTokens{ok: true, caller: "not-a-uuid"}, id, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			s := &server{logger: discardLogger(), callTokens: tc.tokens}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.SetPathValue("id", tc.agentID)
			w := httptest.NewRecorder()
			s.handleInternalAgentAccess(w, r)
			if w.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d: %s", w.Code, tc.wantStatus, w.Body)
			}
		})
	}
}

// A deactivated owner manages nothing: a run they queued does not start. An
// unreadable state refuses too.
func TestManagesAgentDeactivatedOwner(t *testing.T) {
	const owner = "00000000-0000-0000-0000-000000000002"
	agent := Agent{ID: "a1", OwnerScope: "partner", OwnerPartner: owner}
	for name, visibility := range map[string]*fakeVisibilityDB{
		"deactivated": {deactivated: map[string]bool{owner: true}},
		"unreadable":  {deactErr: errors.New("down")},
	} {
		s := &server{logger: discardLogger(), visibility: visibility, rbac: &fakeRBAC{hasAllowed: true}}
		if s.managesAgent(context.Background(), "c1", owner, agent) {
			t.Errorf("%s owner must not manage the agent", name)
		}
	}
}

func TestMemberAccess(t *testing.T) {
	const owner = "o1"
	for name, tc := range map[string]struct {
		rows []ACLRow
		want string
	}{
		"no grant":                {nil, accessNobody},
		"collective":              {[]ACLRow{{"collective", "full"}}, accessEveryone},
		"open":                    {[]ACLRow{{"open", "full"}}, accessEveryone},
		"collective deny":         {[]ACLRow{{"collective", "denied"}, {"open", "full"}}, accessNobody},
		"collective probe only":   {[]ACLRow{{"collective", "bounded"}}, accessNobody},
		"one named member":        {[]ACLRow{{"partner:m1", "full"}}, accessNamedMembers},
		"named over a deny":       {[]ACLRow{{"collective", "denied"}, {"partner:m1", "full"}}, accessNamedMembers},
		"a named deny only":       {[]ACLRow{{"partner:m1", "denied"}}, accessNobody},
		"the owner's own grant":   {[]ACLRow{{"partner:" + owner, "full"}}, accessNobody},
		"everyone but one denied": {[]ACLRow{{"partner:m1", "denied"}, {"collective", "full"}}, accessEveryone},
	} {
		if got := memberAccess(tc.rows, owner); got != tc.want {
			t.Errorf("%s: access = %q, want %q", name, got, tc.want)
		}
	}
}
