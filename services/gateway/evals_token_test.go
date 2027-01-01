package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// The four actions, for a skill and for an agent: all an evals token opens.
var evalsTokenRoutes = []string{
	"GET /v1/agents/{id}/evals/estimate",
	"GET /v1/agents/{id}/evals/runs",
	"GET /v1/agents/{id}/evals/runs/{run_id}",
	"GET /v1/skills/{id}/evals/estimate",
	"GET /v1/skills/{id}/evals/runs",
	"GET /v1/skills/{id}/evals/runs/{run_id}",
	"POST /v1/agents/{id}/evals/runs",
	"POST /v1/skills/{id}/evals/runs",
}

// Routes that are not behind the sign-in check: public, or with a credential of
// their own. A new one has to be added here on purpose.
var ownCredentialRoutes = []string{
	"GET /health",
	"GET /schedule/feed/{token}",
	"GET /v1/.well-known/collective-configuration",
	"GET /v1/.well-known/jwks.json",
	"GET /v1/internal/email-notification-sender",
	"GET /v1/status",
	"POST /v1/inbound/{adapter}/events",
	"POST /v1/internal/deliver",
	"POST /v1/internal/dispatch",
	"POST /v1/internal/gold-sweep",
	"POST /v1/internal/release-announce",
	"POST /v1/internal/routing-candidate-sweep",
	"POST /v1/internal/shadow-scan-dispatch",
	"POST /v1/invitations/accept",
}

// Every gateway route is the eval wrapper's, behind the sign-in check (which
// refuses an evals token) or named above. e2e chapter 72 calls each one.
func TestEvalsToken_RouteTable(t *testing.T) {
	registration := regexp.MustCompile(`mux\.Handle(?:Func)?\("([^"]+)", (.*)\)\s*$`)
	var opened, other []string
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			m := registration.FindStringSubmatch(line)
			if m == nil {
				if strings.Contains(line, "mux.Handle") {
					t.Errorf("%s: a registration this test can't read: %s", f, line)
				}
				continue
			}
			switch route, h := m[1], m[2]; {
			case strings.HasPrefix(h, "srv.evalRoute(authn.Middleware, "):
				opened = append(opened, route)
			case strings.HasPrefix(h, "authn.Middleware("):
			// interactHandler is built as authn.Middleware(handleInteract).
			case h == "interactHandler":
			default:
				other = append(other, route)
			}
		}
	}
	sort.Strings(opened)
	sort.Strings(other)
	if !slices.Equal(opened, evalsTokenRoutes) {
		t.Errorf("routes an evals token opens = %q, want %q", opened, evalsTokenRoutes)
	}
	if !slices.Equal(other, ownCredentialRoutes) {
		t.Errorf("routes outside the sign-in check = %q, want %q", other, ownCredentialRoutes)
	}
}

const testEvalsToken = "cpt_0123456789abcdef0123456789abcdef"

type fakeEvalsTokens struct {
	owner evalsTokenOwner
	err   error
	asked []string
}

func (f *fakeEvalsTokens) CheckEvalsToken(_ context.Context, token string) (evalsTokenOwner, error) {
	f.asked = append(f.asked, token)
	return f.owner, f.err
}

// tokenServerFixture is a server whose sign-in check is the real one, for member
// sessions, with a checker that answers for testEvalsToken.
func tokenServerFixture(t *testing.T) (*server, *Authenticator, *fakeEvalsTokens, *bytes.Buffer) {
	t.Helper()
	signer, err := auth.GenerateSigner("http://evals-token-test.local")
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	authn := &Authenticator{logger: logger, members: admitAll}
	authn.EnableMemberTokens(signer.PublicJWKS(), signer.Issuer())
	checker := &fakeEvalsTokens{owner: evalsTokenOwner{
		TokenID: accessChild, TokenName: "ci", PartnerID: vCaller, Username: "dana",
		CollectiveID: "c-uuid", CollectiveSlug: vSlug,
	}}
	return &server{logger: logger, signer: signer, evalsTokens: checker}, authn, checker, logs
}

func bearerReq(method, path, token string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func TestEvalsToken_ActsAsItsMember(t *testing.T) {
	s, authn, checker, logs := tokenServerFixture(t)
	var partner, slug, session string
	var ref authctx.EvalsTokenRef
	h := withRequestLogging(s.logger, s.evalRoute(authn.Middleware, func(w http.ResponseWriter, r *http.Request) {
		partner, slug = authctx.PartnerID(r.Context()), authctx.CollectiveSlug(r.Context())
		session = authctx.Token(r.Context())
		ref, _ = authctx.EvalsToken(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	sent := bearerReq(http.MethodGet, "/v1/skills/x/evals/runs", testEvalsToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, sent)

	if rec.Code != http.StatusNoContent || partner != vCaller || slug != vSlug {
		t.Fatalf("status = %d, partner = %q, slug = %q: %s", rec.Code, partner, slug, rec.Body)
	}
	if ref != (authctx.EvalsTokenRef{ID: accessChild, Name: "ci"}) {
		t.Errorf("token ref = %+v", ref)
	}
	// The access token goes no further than the check, and the session made for
	// the member reaches neither the caller nor a log.
	if !slices.Equal(checker.asked, []string{testEvalsToken}) || session == "" || session == testEvalsToken {
		t.Errorf("asked %q, session made: %v", checker.asked, session != "")
	}
	var answer bytes.Buffer
	_ = rec.Result().Header.Write(&answer)
	answer.Write(rec.Body.Bytes())
	for _, secret := range []string{session, testEvalsToken} {
		if strings.Contains(answer.String(), secret) || strings.Contains(logs.String(), secret) {
			t.Errorf("a credential is in the answer or a log:\n%s\n%s", answer.String(), logs)
		}
	}
	if sent.Header.Get("Authorization") != "Bearer "+testEvalsToken {
		t.Error("the caller's request was rewritten")
	}
	var claims auth.MemberTokenClaims
	var why string
	if claims, why = auth.VerifyMemberToken(session, s.signer.PublicJWKS(), s.signer.Issuer()); why != "" || claims.PartnerID != vCaller {
		t.Errorf("session = %+v, %q", claims, why)
	}
}

func TestEvalsToken_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*server, *Authenticator, *fakeEvalsTokens)
		status int
	}{
		"revoked, ended or another scope": {func(_ *server, _ *Authenticator, c *fakeEvalsTokens) { c.err = errEvalsTokenRefused }, http.StatusUnauthorized},
		"registry down":                   {func(_ *server, _ *Authenticator, c *fakeEvalsTokens) { c.err = errors.New("dial") }, http.StatusServiceUnavailable},
		"a member no longer active": {func(_ *server, a *Authenticator, _ *fakeEvalsTokens) {
			a.members = func(context.Context, string, string) (bool, error) { return false, nil }
		}, http.StatusUnauthorized},
		"not wired": {func(s *server, _ *Authenticator, _ *fakeEvalsTokens) { s.evalsTokens = nil }, http.StatusServiceUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			s, authn, checker, logs := tokenServerFixture(t)
			tc.change(s, authn, checker)
			ran := false
			rec := httptest.NewRecorder()
			s.evalRoute(authn.Middleware, func(http.ResponseWriter, *http.Request) { ran = true }).
				ServeHTTP(rec, bearerReq(http.MethodPost, "/v1/skills/x/evals/runs", testEvalsToken))
			if rec.Code != tc.status || ran {
				t.Fatalf("status = %d, ran = %v: %s", rec.Code, ran, rec.Body)
			}
			if strings.Contains(logs.String()+rec.Body.String(), testEvalsToken) {
				t.Error("the token is in the answer or a log")
			}
		})
	}
}

// A request signed in as a member is not a token's, and every other route's
// sign-in check doesn't know the token.
func TestEvalsToken_OtherCredentials(t *testing.T) {
	s, authn, checker, _ := tokenServerFixture(t)
	session, err := s.signer.MintMemberToken(auth.MemberTokenClaims{PartnerID: vCaller, CollectiveID: "c-uuid", CollectiveSlug: vSlug}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var byToken, ran bool
	next := func(_ http.ResponseWriter, r *http.Request) {
		ran = true
		_, byToken = authctx.EvalsToken(r.Context())
	}
	s.evalRoute(authn.Middleware, next).ServeHTTP(httptest.NewRecorder(), bearerReq(http.MethodGet, "/x", session))
	if !ran || byToken || len(checker.asked) != 0 {
		t.Fatalf("a signed-in member: ran %v, by token %v, asked %d", ran, byToken, len(checker.asked))
	}
	ran = false
	rec := httptest.NewRecorder()
	authn.Middleware(http.HandlerFunc(next)).ServeHTTP(rec, bearerReq(http.MethodGet, "/x", testEvalsToken))
	if rec.Code != http.StatusUnauthorized || ran {
		t.Fatalf("the shared sign-in check took an evals token: %d", rec.Code)
	}
	if _, _, ok := authn.TryIdentify(bearerReq(http.MethodGet, "/v1/status", testEvalsToken)); ok {
		t.Fatal("the status route identified an evals token")
	}
}

func byEvalsToken(r *http.Request) *http.Request {
	return r.WithContext(authctx.WithEvalsToken(r.Context(), authctx.EvalsTokenRef{ID: accessChild, Name: "ci"}))
}

// A run started with a token states a maximum cost, and records the token.
func TestEvalsToken_RunsNeedAMaximumCost(t *testing.T) {
	llm, used := keyedModel(t, platformsKey)
	for _, tier := range []string{tierBronze, tierSilver} {
		for name, max := range map[string]string{"none": ``, "null": `,"max_cost_usd":null`, "stated": `,"max_cost_usd":1000`} {
			t.Run(tier+" "+name, func(t *testing.T) {
				s, silver, jobs := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, &fakeEvalSettings{})
				rows := &fakeSkillEvalStore{id: "e1"}
				s.skillEvals = rows
				code := estimateCode(s, vUUID, "tier="+tier)
				rec := httptest.NewRecorder()
				before := len(*used)
				s.handleEvalRunSubmit(rec, byEvalsToken(silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs?bypass=1",
					`{"tier":"`+tier+`","estimate_code":"`+code+`"`+max+`}`, vUUID)))
				if name != "stated" {
					if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), evalsTokenNeedsMax) {
						t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
					}
					if len(jobs.enqueued) != 0 || rows.row.Kind != "" || len(*used) != before {
						t.Fatalf("a refused run cost something")
					}
					return
				}
				if rec.Code >= 300 {
					t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
				}
				got := rows.row.Token
				if tier == tierSilver {
					got = silver.insertRow.Token
				}
				if got != (runToken{TokenID: accessChild, TokenName: "ci"}) {
					t.Errorf("token on the run = %+v", got)
				}
			})
		}
	}
	t.Run("agent", func(t *testing.T) {
		s, store, jobs, _ := pricedServer(t)
		_, est := getAgentEstimate(t, s, "")
		submit := func(max string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			s.handleSubmitAgentEvalRun(rec, byEvalsToken(ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs",
				`{"estimate_code":"`+est.Code+`"`+max+`}`, vCaller, vSlug, map[string]string{"id": vUUID})))
			return rec
		}
		if rec := submit(""); rec.Code != http.StatusBadRequest || len(jobs.enqueued) != 0 || len(store.inserted) != 0 {
			t.Fatalf("no maximum: %d %s", rec.Code, rec.Body)
		}
		if rec := submit(`,"max_cost_usd":1000`); rec.Code != http.StatusAccepted || store.inserted[0].Token.TokenName != "ci" {
			t.Fatalf("with a maximum: %d %s", rec.Code, rec.Body)
		}
	})
}

// With a token, a skill's runs are read only by a member who may run them.
func TestEvalsToken_ReadingRunsNeedsTheRightToRun(t *testing.T) {
	list := func(s *server) *http.Request {
		return silverReq(http.MethodGet, "/v1/skills/"+vUUID+"/evals/runs", "", vUUID)
	}
	for name, tc := range map[string]struct {
		grant   string
		byToken bool
		status  int
	}{
		"a reader, signed in":   {mayRead, false, http.StatusOK},
		"a reader's token":      {mayRead, true, http.StatusNotFound},
		"a writer's token":      {mayWrite, true, http.StatusOK},
		"no rights, with token": {"nothing", true, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			s := accessServer(t, tc.grant)
			s.silver = &fakeSilverStore{runOK: true, run: runDetail{RunID: accessChild, Status: evals.StatusFailed}}
			for _, handle := range []http.HandlerFunc{s.handleListRuns, s.handleGetRun} {
				r := list(s)
				r.SetPathValue("run_id", accessChild)
				if tc.byToken {
					r = byEvalsToken(r)
				}
				rec := httptest.NewRecorder()
				handle(rec, r)
				if rec.Code != tc.status {
					t.Errorf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
				}
			}
		})
	}
}

// The check sends the token in the body only, and takes no error text from the
// registry into its own.
func TestRegistryClientCheckEvalsToken(t *testing.T) {
	signer, err := auth.GenerateSigner("http://gateway.local")
	if err != nil {
		t.Fatal(err)
	}
	status, answer := http.StatusOK, `{"token_id":"t","partner_id":"p","collective_slug":"c0"}`
	var address, body, claimsSeen string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		address, body = r.URL.String(), string(raw)
		c, why := auth.VerifyCallToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), signer.PublicJWKS(), signer.Issuer(), internalEvalsTokenAudience)
		claimsSeen = c.CollectiveID + why
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer ts.Close()
	rc := &registryClient{baseURL: ts.URL, signer: signer, http: ts.Client()}

	owner, err := rc.CheckEvalsToken(context.Background(), testEvalsToken)
	if err != nil || owner.PartnerID != "p" {
		t.Fatalf("owner = %+v, %v", owner, err)
	}
	var sent map[string]string
	_ = json.Unmarshal([]byte(body), &sent)
	if address != "/v1/internal/evals-tokens/check" || sent["token"] != testEvalsToken || claimsSeen == "" {
		t.Errorf("address = %q, body = %q, call token = %q", address, body, claimsSeen)
	}

	for name, tc := range map[string]struct {
		status  int
		answer  string
		refused bool
	}{
		"refused":               {http.StatusNotFound, `{"reason":"no usable evals token"}`, true},
		"a registry without it": {http.StatusNotFound, `404 page not found`, false},
		"broken":                {http.StatusInternalServerError, testEvalsToken, false},
		"names no member":       {http.StatusOK, `{}`, false},
	} {
		status, answer = tc.status, tc.answer
		_, err := rc.CheckEvalsToken(context.Background(), testEvalsToken)
		if err == nil || errors.Is(err, errEvalsTokenRefused) != tc.refused || strings.Contains(err.Error(), testEvalsToken) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
