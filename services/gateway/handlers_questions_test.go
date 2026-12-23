// handlers_questions_test.go — TestHandleInbox spans questions.Store +
// review.Store + consultancy.Store in one response (handleInbox,
// handlers_questions.go); it stays here rather than moving to any one
// domain's package because handleInbox itself deliberately stays flat
// (DOMAINS.md/#428).
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/questions"
	"github.com/eyelock/collective/services/gateway/internal/review"
)

func inboxServer(q questions.Store, rs review.Store, res collective.Resolver) *server {
	// Consultancy inbox defaults to an empty fake here; its error path is
	// covered in consultancy_store_test.go (TestHandleInbox_Consultancy).
	return &server{logger: discardLogger(), collectives: res, questions: q, reviews: rs, consultancy: &fakeConsultancyStore{}, visibility: &fakeVisibility{}}
}

func TestHandleInbox(t *testing.T) {
	do := func(q questions.Store, rs review.Store, res collective.Resolver, callerID string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		inboxServer(q, rs, res).handleInbox(rec, ctxReq(http.MethodGet, "/v1/inbox", "", callerID, vSlug, nil))
		return rec
	}

	t.Run("no caller identity → 500", func(t *testing.T) {
		if rec := do(&fakeQuestionStore{}, &fakeReviewStore{}, happyResolver(), ""); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		if rec := do(&fakeQuestionStore{}, &fakeReviewStore{}, fakeResolver{err: errors.New("x")}, vCaller); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("question store error → 500", func(t *testing.T) {
		if rec := do(&fakeQuestionStore{inboxErr: errors.New("boom")}, &fakeReviewStore{}, happyResolver(), vCaller); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("review store error → 500", func(t *testing.T) {
		if rec := do(&fakeQuestionStore{}, &fakeReviewStore{inboxErr: errors.New("boom")}, happyResolver(), vCaller); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 with questions + reviews", func(t *testing.T) {
		q := &fakeQuestionStore{inbox: []questions.QuestionView{{ID: "q1"}}}
		rs := &fakeReviewStore{inbox: []review.ReviewThreadSummary{{ID: "t1"}}}
		rec := do(q, rs, happyResolver(), vCaller)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body struct {
			Caller    string                       `json:"caller"`
			Questions []questions.QuestionView     `json:"questions"`
			Reviews   []review.ReviewThreadSummary `json:"reviews"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body.Caller != vCaller || len(body.Questions) != 1 || len(body.Reviews) != 1 {
			t.Errorf("unexpected inbox body: %s", rec.Body.String())
		}
	})
}

// The caller's own open questions are listed only when include=all asks for them.
func TestHandleInbox_includeAllAsksForOwnQuestions(t *testing.T) {
	for path, want := range map[string]bool{"/v1/inbox": false, "/v1/inbox?include=all": true} {
		q := &fakeQuestionStore{}
		rec := httptest.NewRecorder()
		inboxServer(q, &fakeReviewStore{}, happyResolver()).handleInbox(rec, ctxReq(http.MethodGet, path, "", vCaller, vSlug, nil))
		if rec.Code != http.StatusOK || q.includeAsked != want {
			t.Errorf("%s: status %d, includeAsked %v, want %v", path, rec.Code, q.includeAsked, want)
		}
	}
}
