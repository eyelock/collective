// review_wrapper_test.go — unit coverage for review_wrapper.go's composition-
// root glue: the thin forwarding handler methods (handleResolveReview,
// handleListReviews, handleGetReview, handleConsultancyIntent) not already
// exercised elsewhere. Reuses fakeReviewStore/reviewServer from
// review_fakes_test.go. Mirrors consultancy_wrapper_test.go's identical shape.
package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/review"
)

const otherReviewPartner = "99999999-9999-9999-9999-999999999999"

func TestHandleResolveReview_Forwards(t *testing.T) {
	rs := &fakeReviewStore{
		loadResAsker: vCaller, loadResTarget: otherReviewPartner, loadResName: "joke", loadResStatus: "open",
		resolveAffected: 1,
	}
	srv := reviewServer(rs, happyResolver())

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/reviews/"+vUUID+"/resolve", "", vCaller, vSlug, map[string]string{"id": vUUID})
	srv.handleResolveReview(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleListReviews_Forwards(t *testing.T) {
	rs := &fakeReviewStore{list: []review.ReviewThreadSummary{{ID: "t1"}}}
	srv := reviewServer(rs, happyResolver())

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/reviews", "", vCaller, vSlug, nil)
	srv.handleListReviews(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleGetReview_Forwards(t *testing.T) {
	rs := &fakeReviewStore{get: review.ReviewThreadSummary{ID: vUUID, AskerPartner: vCaller, TargetPartner: otherReviewPartner}}
	srv := reviewServer(rs, happyResolver())

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/reviews/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	srv.handleGetReview(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleConsultancyIntent_Forwards(t *testing.T) {
	rs := &fakeReviewStore{intentID: "intent1"}
	srv := reviewServer(rs, happyResolver())

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/consultancies", `{"use_case":"general guidance"}`, vCaller, vSlug, nil)
	srv.handleConsultancyIntent(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}
