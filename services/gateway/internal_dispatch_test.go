package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/questions"
	"github.com/eyelock/collective/services/gateway/internal/review"
)

func dispatchServer(q questions.Store, rv review.Store) *server {
	signer, _ := auth.GenerateSigner(gwIssuer)
	return wireReviewParties(&server{
		logger:        discardLogger(),
		questions:     q,
		questionsDeps: questionsDepsFor(q),
		reviews:       rv,
		signer:        signer,
	}, rv)
}

// mintCallToken mints a valid dispatch call-token using the server's own signer.
func mintCallToken(s *server) string {
	tok, _ := s.signer.Mint(auth.CallTokenClaims{
		RequestID:       "req-test",
		CollectiveID:    vUUID,
		CallerPartnerID: vCaller,
		EngagementLevel: "question",
	}, internalDispatchAudience, 0)
	return tok
}

func postDispatch(s *server, bearer, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/internal/dispatch", strings.NewReader(body))
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	s.handleInternalDispatch(rec, r)
	return rec
}

func dispatchBody(kind, subjectID string) string {
	return `{"collective_id":"` + vUUID + `","caller_partner":"` + vCaller +
		`","kind":"` + kind + `","subject_id":"` + subjectID + `","text":"a reply"}`
}

func TestInternalDispatch_Auth(t *testing.T) {
	s := dispatchServer(&fakeQuestionStore{}, &fakeReviewStore{})

	t.Run("no token → 401", func(t *testing.T) {
		if rec := postDispatch(s, "", dispatchBody("question", vUUID)); rec.Code != http.StatusUnauthorized {
			t.Errorf("code = %d", rec.Code)
		}
	})
	t.Run("malformed token → 401", func(t *testing.T) {
		if rec := postDispatch(s, "not-a-jwt", dispatchBody("question", vUUID)); rec.Code != http.StatusUnauthorized {
			t.Errorf("code = %d", rec.Code)
		}
	})
	t.Run("valid call-token accepted (ADR-0028 path)", func(t *testing.T) {
		qs := &fakeQuestionStore{loadTarget: vCaller, loadAsker: vUUID, loadStatus: "open", answerAffected: 1}
		s2 := dispatchServer(qs, &fakeReviewStore{})
		tok := mintCallToken(s2)
		rec := postDispatch(s2, tok, dispatchBody("question", vUUID))
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 with valid call-token, got %d: %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("call-token wrong audience → 401", func(t *testing.T) {
		tok, _ := s.signer.Mint(auth.CallTokenClaims{
			RequestID:       "req-2",
			CollectiveID:    vUUID,
			CallerPartnerID: vCaller,
		}, "wrong:audience", 0)
		if rec := postDispatch(s, tok, dispatchBody("question", vUUID)); rec.Code != http.StatusUnauthorized {
			t.Errorf("wrong-audience call-token should fail, got %d", rec.Code)
		}
	})
	// TestInternalDispatch_IssuerMismatch guards against the GATEWAY_URL vs
	// GATEWAY_PUBLIC_URL misconfiguration described in ADR-0155: the notifier
	// and gateway must use the same issuer string.
	t.Run("issuer mismatch → 401", func(t *testing.T) {
		// Verify that VerifyCallToken rejects tokens with a wrong issuer even
		// when the key is correct (same-key, different-issuer scenario).
		tok, _ := s.signer.Mint(auth.CallTokenClaims{
			RequestID: "req-iss", CollectiveID: vUUID, CallerPartnerID: vCaller,
		}, internalDispatchAudience, 0)
		_, errMsg := auth.VerifyCallToken(tok, s.signer.PublicJWKS(), "http://wrong-issuer.example.com", internalDispatchAudience)
		if errMsg == "" {
			t.Error("VerifyCallToken: expected issuer mismatch to be rejected, got success")
		}

		// End-to-end: a token from a signer with a different issuer is rejected
		// at the handler (covers the wrong-key + wrong-issuer case).
		wrongSigner, _ := auth.GenerateSigner("http://wrong-issuer.example.com")
		tok2, _ := wrongSigner.Mint(auth.CallTokenClaims{
			RequestID: "req-iss2", CollectiveID: vUUID, CallerPartnerID: vCaller,
			EngagementLevel: "question",
		}, internalDispatchAudience, 0)
		if rec := postDispatch(s, tok2, dispatchBody("question", vUUID)); rec.Code != http.StatusUnauthorized {
			t.Errorf("wrong-issuer token should fail at handler, got %d", rec.Code)
		}
	})
}

func TestInternalDispatch_Validation(t *testing.T) {
	s := dispatchServer(&fakeQuestionStore{}, &fakeReviewStore{})
	tok := mintCallToken(s)
	cases := []struct{ name, body string }{
		{"bad json", `{`},
		{"bad collective_id", `{"collective_id":"x","caller_partner":"` + vCaller + `","kind":"question","subject_id":"` + vUUID + `","text":"t"}`},
		{"bad caller_partner", `{"collective_id":"` + vUUID + `","caller_partner":"x","kind":"question","subject_id":"` + vUUID + `","text":"t"}`},
		{"bad subject_id", `{"collective_id":"` + vUUID + `","caller_partner":"` + vCaller + `","kind":"question","subject_id":"x","text":"t"}`},
		{"empty text", `{"collective_id":"` + vUUID + `","caller_partner":"` + vCaller + `","kind":"question","subject_id":"` + vUUID + `","text":"  "}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if rec := postDispatch(s, tok, tc.body); rec.Code != http.StatusBadRequest {
				t.Errorf("code = %d, body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestInternalDispatch_Question(t *testing.T) {
	// The sender must be the question's target; an open question answered.
	q := &fakeQuestionStore{loadTarget: vCaller, loadAsker: "99999999-9999-9999-9999-999999999999", loadStatus: "open", answerAffected: 1}
	s := dispatchServer(q, &fakeReviewStore{})

	rec := postDispatch(s, mintCallToken(s), dispatchBody("question", vUUID))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp dispatchResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Status != "ok" {
		t.Errorf("status = %q", resp.Status)
	}
}

func TestInternalDispatch_Question_NotTarget(t *testing.T) {
	// Sender is not the target → forbidden (the core's authorization).
	q := &fakeQuestionStore{loadTarget: "88888888-8888-8888-8888-888888888888", loadStatus: "open"}
	s := dispatchServer(q, &fakeReviewStore{})
	if rec := postDispatch(s, mintCallToken(s), dispatchBody("question", vUUID)); rec.Code != http.StatusForbidden {
		t.Errorf("code = %d", rec.Code)
	}
}

func TestInternalDispatch_Review(t *testing.T) {
	// The sender is a participant (asker) of an open thread → turn posted.
	rv := &fakeReviewStore{loadTurnAsker: vCaller, loadTurnTarget: "99999999-9999-9999-9999-999999999999", loadTurnAgent: "agent-x", loadTurnStatus: "open"}
	s := dispatchServer(&fakeQuestionStore{}, rv)

	rec := postDispatch(s, mintCallToken(s), dispatchBody("review", vUUID))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body=%s", rec.Code, rec.Body.String())
	}
}

func TestInternalDispatch_Review_NonParticipant(t *testing.T) {
	rv := &fakeReviewStore{loadTurnAsker: "a", loadTurnTarget: "b", loadTurnStatus: "open"}
	s := dispatchServer(&fakeQuestionStore{}, rv)
	if rec := postDispatch(s, mintCallToken(s), dispatchBody("review", vUUID)); rec.Code != http.StatusForbidden {
		t.Errorf("code = %d", rec.Code)
	}
}

// wireForums wires fs as both s.forums (the store-interface calls
// binding_fanout.go/handlers_bindings.go/main.go still make directly, ADR-0179
// slice 8 item 11/12) and s.forumsDeps (the internal/forums.Deps the moved
// domain's own handlers/wrappers run through). Bindings uses the REAL
// forumsBindingsAdapter — bindings' own mirrorDiscussionViaBindings already
// nil-guards an unset s.bindings, so this stays safe with s.bindings unset.
func wireForums(s *server, fs *fakeForumStore) {
	s.forums = fs
	s.visibility = &fakeVisibility{}
	s.discussion = &forums.Adapter{Store: fs}
	s.forumsDeps = &forums.Deps{
		Store:      fs,
		Discussion: s.discussion,
		Logger:     s.logger,
		Bindings:   forumsBindingsAdapter{srv: s},
	}
}

func TestInternalDispatch_Discussion(t *testing.T) {
	// An open discussion exists → the inbound reply is recorded as a message.
	s := dispatchServer(&fakeQuestionStore{}, &fakeReviewStore{})
	fs := &fakeForumStore{postCtx: forums.DiscussionPostContext{ForumID: vUUID, Status: "open"}}
	wireForums(s, fs)

	rec := postDispatch(s, mintCallToken(s), dispatchBody("discussion", vUUID))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body=%s", rec.Code, rec.Body.String())
	}
}

// An emailed reply is held to the same access rule as a post from the web.
func TestInternalDispatch_Discussion_Access(t *testing.T) {
	tests := []struct {
		name, standing string
		participant    bool
		standingErr    error
		want           int
	}{
		{name: "participating associate", standing: "associate", participant: true, want: http.StatusOK},
		{name: "associate outside the discussion", standing: "associate", want: http.StatusNotFound},
		{name: "no standing", standing: "none", participant: true, want: http.StatusNotFound},
		{name: "standing unreadable", standingErr: errors.New("down"), want: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := dispatchServer(&fakeQuestionStore{}, &fakeReviewStore{})
			wireForums(s, &fakeForumStore{postCtx: forums.DiscussionPostContext{ForumID: vUUID, Status: "open"}, participant: tt.participant})
			s.visibility = &fakeVisibility{standing: map[string]string{vCaller: tt.standing}, err: tt.standingErr}
			if rec := postDispatch(s, mintCallToken(s), dispatchBody("discussion", vUUID)); rec.Code != tt.want {
				t.Errorf("code = %d, want %d, body=%s", rec.Code, tt.want, rec.Body.String())
			}
		})
	}
}

func TestInternalDispatch_Discussion_Closed(t *testing.T) {
	s := dispatchServer(&fakeQuestionStore{}, &fakeReviewStore{})
	fs := &fakeForumStore{postCtx: forums.DiscussionPostContext{ForumID: vUUID, Status: "resolved"}}
	wireForums(s, fs)
	if rec := postDispatch(s, mintCallToken(s), dispatchBody("discussion", vUUID)); rec.Code != http.StatusConflict {
		t.Errorf("code = %d, want 409", rec.Code)
	}
}

func TestInternalDispatch_UnknownKind(t *testing.T) {
	s := dispatchServer(&fakeQuestionStore{}, &fakeReviewStore{})
	if rec := postDispatch(s, mintCallToken(s), dispatchBody("consultancy", vUUID)); rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d", rec.Code)
	}
}

func TestInternalDispatch_DiscussionWithProvenance(t *testing.T) {
	// Provenance fields are persisted alongside the reply; the handler still
	// returns 200. The db UPDATE is best-effort so we wire s.db = nil and
	// confirm the handler does not panic.
	s := dispatchServer(&fakeQuestionStore{}, &fakeReviewStore{})
	fs := &fakeForumStore{postCtx: forums.DiscussionPostContext{ForumID: vUUID, Status: "open"}}
	wireForums(s, fs)

	body := `{"collective_id":"` + vUUID + `","caller_partner":"` + vCaller +
		`","kind":"discussion","subject_id":"` + vUUID + `","text":"a reply",` +
		`"provenance":{"external_message_id":"msg-1","external_parent_id":"msg-0",` +
		`"external_message_ref":"msg-0","adapter_type":"email","raw_payload":"From: x@y\r\n"}}`
	rec := postDispatch(s, mintCallToken(s), body)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPostDiscussionReplyWithProvenance_Propagates(t *testing.T) {
	fs := &fakeForumStore{postCtx: forums.DiscussionPostContext{ForumID: vUUID, Status: "open"}}
	s := &server{logger: discardLogger()}
	wireForums(s, fs)
	attrs := map[string]string{"external_message_id": "mid-1", "external_parent_id": "mid-0"}
	code, reason := s.postDiscussionReplyWithProvenance(context.Background(), vUUID, vCaller, vUUID, "reply", attrs)
	if code != 0 {
		t.Errorf("code=%d reason=%s", code, reason)
	}
}

func TestPostDiscussionReplyWithProvenance_NoAttrs(t *testing.T) {
	fs := &fakeForumStore{postCtx: forums.DiscussionPostContext{ForumID: vUUID, Status: "open"}}
	s := &server{logger: discardLogger()}
	wireForums(s, fs)
	code, _ := s.postDiscussionReplyWithProvenance(context.Background(), vUUID, vCaller, vUUID, "reply", nil)
	if code != 0 {
		t.Errorf("expected ok, code=%d", code)
	}
}

// TestDispatchStatus covers the two branches in dispatchStatus. Moved here
// (from forum_pure_test.go, ADR-0179 Tier 2 slice 8) — dispatchStatus is this
// file's own helper (internal_dispatch.go), not part of the forums domain
// that test file otherwise covered.
func TestDispatchStatus(t *testing.T) {
	if got := dispatchStatus(500); got != "error" {
		t.Errorf("dispatchStatus(500) = %q, want error", got)
	}
	if got := dispatchStatus(503); got != "error" {
		t.Errorf("dispatchStatus(503) = %q, want error", got)
	}
	if got := dispatchStatus(403); got != "denied" {
		t.Errorf("dispatchStatus(403) = %q, want denied", got)
	}
}
