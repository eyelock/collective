package recognition

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/questions"
)

const (
	vCaller = "11111111-1111-1111-1111-111111111111"
	vSlug   = "c0"
	vUUID   = "22222222-2222-2222-2222-222222222222"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func ctxReq(partnerID, collectiveSlug string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/v1/me/recognition", nil)
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", "test-user")
	return r.WithContext(ctx)
}

// fakeResolver fakes collective.Resolver.
type fakeResolver struct {
	id  string
	err error
}

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.id, nil
}

// fakeQuestions fakes questions.Store, narrowed to what HandleRecognition
// uses (CountAnsweredByPartner); the rest are unused no-ops required only to
// satisfy the interface.
type fakeQuestions struct {
	count int64
	err   error
}

func (fakeQuestions) GetQuestion(_ context.Context, _, _ string) ([]questions.QuestionView, error) {
	return nil, nil
}
func (fakeQuestions) ListInboxQuestions(_ context.Context, _, _ string, _ bool) ([]questions.QuestionView, error) {
	return nil, nil
}
func (fakeQuestions) LoadQuestionForAnswer(_ context.Context, _, _ string) (target, asker, agentID, status string, err error) {
	return "", "", "", "", nil
}
func (fakeQuestions) AnswerQuestion(_ context.Context, _, _, _, _ string, _ []byte) (int64, error) {
	return 0, nil
}
func (fakeQuestions) SubmitQuestion(_ context.Context, _ questions.Insert, _ []byte) error {
	return nil
}
func (f fakeQuestions) CountAnsweredByPartner(_ context.Context, _, _ string) (int64, error) {
	return f.count, f.err
}

// fakeReviews fakes the package's own narrow Reviews seam.
type fakeReviews struct {
	reviews []Review
	err     error
}

func (f fakeReviews) ListReviews(_ context.Context, _, _, _ string, _, _ int) ([]Review, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.reviews, nil
}

// unreachableDB is a real *pgxpool.Pool pointed at a port nothing listens on,
// so onboarding.Progress's QueryRow fails fast (connection refused) and its
// documented fail-soft behaviour (return 0) exercises the HandleRecognition
// success path without a live database.
func unreachableDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/nope")
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestHandleRecognition(t *testing.T) {
	t.Run("no caller identity → 500", func(t *testing.T) {
		d := &Deps{Logger: discardLogger()}
		rec := httptest.NewRecorder()
		d.HandleRecognition(rec, ctxReq("", vSlug))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("collective resolve fails → 401", func(t *testing.T) {
		d := &Deps{Collectives: fakeResolver{err: errors.New("unknown collective")}, Logger: discardLogger()}
		rec := httptest.NewRecorder()
		d.HandleRecognition(rec, ctxReq(vCaller, vSlug))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("questions count fails → 500", func(t *testing.T) {
		d := &Deps{
			Collectives: fakeResolver{id: vUUID},
			Questions:   fakeQuestions{err: errors.New("db down")},
			Logger:      discardLogger(),
		}
		rec := httptest.NewRecorder()
		d.HandleRecognition(rec, ctxReq(vCaller, vSlug))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "query failed") {
			t.Errorf("body = %q, want a query-failed reason", rec.Body.String())
		}
	})

	t.Run("reviews list fails → 500", func(t *testing.T) {
		d := &Deps{
			Collectives: fakeResolver{id: vUUID},
			Questions:   fakeQuestions{count: 3},
			Reviews:     fakeReviews{err: errors.New("db down")},
			Logger:      discardLogger(),
		}
		rec := httptest.NewRecorder()
		d.HandleRecognition(rec, ctxReq(vCaller, vSlug))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "query failed") {
			t.Errorf("body = %q, want a query-failed reason", rec.Body.String())
		}
	})

	t.Run("happy path → 200 with computed counts", func(t *testing.T) {
		d := &Deps{
			Collectives: fakeResolver{id: vUUID},
			Questions:   fakeQuestions{count: 5},
			Reviews: fakeReviews{reviews: []Review{
				{Status: "open"}, {Status: "resolved"}, {Status: "resolved"},
			}},
			DB:     unreachableDB(t),
			Logger: discardLogger(),
		}
		rec := httptest.NewRecorder()
		d.HandleRecognition(rec, ctxReq(vCaller, vSlug))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, want := range []string{`"answered_questions":5`, `"reviews_participated":3`, `"reviews_resolved":2`, `"onboarding_level":0`} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q: %s", want, body)
			}
		}
	})
}

func TestReviewStats(t *testing.T) {
	cases := []struct {
		name            string
		reviews         []Review
		wantParticipate int
		wantResolved    int
	}{
		{"none", nil, 0, 0},
		{"all open", []Review{{Status: "open"}, {Status: "open"}}, 2, 0},
		{"mixed", []Review{{Status: "open"}, {Status: "resolved"}, {Status: "expired"}, {Status: "resolved"}}, 4, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, r := reviewStats(c.reviews)
			if p != c.wantParticipate || r != c.wantResolved {
				t.Errorf("participated=%d resolved=%d, want %d/%d", p, r, c.wantParticipate, c.wantResolved)
			}
		})
	}
}
