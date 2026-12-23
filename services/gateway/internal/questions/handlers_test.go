package questions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// --- fake Store --------------------------------------------------------------

type fakeStore struct {
	get    []QuestionView
	getErr error

	loadTarget, loadAsker, loadAgent, loadStatus string
	loadErr                                      error

	answerAffected int64
	answerErr      error

	submitErr error
	submitted *Insert

	inbox    []QuestionView
	inboxErr error

	answeredCount int64
	answeredErr   error
}

func (f *fakeStore) GetQuestion(_ context.Context, _, _ string) ([]QuestionView, error) {
	return f.get, f.getErr
}
func (f *fakeStore) ListInboxQuestions(_ context.Context, _, _ string, _ bool) ([]QuestionView, error) {
	return f.inbox, f.inboxErr
}
func (f *fakeStore) LoadQuestionForAnswer(_ context.Context, _, _ string) (target, asker, agentID, status string, err error) {
	return f.loadTarget, f.loadAsker, f.loadAgent, f.loadStatus, f.loadErr
}
func (f *fakeStore) AnswerQuestion(_ context.Context, _, _, _, _ string, _ []byte) (int64, error) {
	return f.answerAffected, f.answerErr
}
func (f *fakeStore) CountAnsweredByPartner(_ context.Context, _, _ string) (int64, error) {
	return f.answeredCount, f.answeredErr
}
func (f *fakeStore) SubmitQuestion(_ context.Context, q Insert, _ []byte) error {
	f.submitted = &q
	return f.submitErr
}

type happyResolver struct{}

func (happyResolver) Resolve(_ context.Context, _ string) (string, error) { return "c-uuid", nil }

type fakeResolver struct{ err error }

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return "", f.err }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testDeps(store Store) *Deps {
	return &Deps{Logger: discardLogger(), Collectives: happyResolver{}, Store: store}
}

const vCaller = "11111111-1111-1111-1111-111111111111"
const vSlug = "c0"
const vUUID = "22222222-2222-2222-2222-222222222222"
const otherParty = "99999999-9999-9999-9999-999999999999"

func ctxReq(method, target, body, partnerID, collectiveSlug string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", "")
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}

// --- HandleGetQuestion -------------------------------------------------------

func TestHandleGetQuestion(t *testing.T) {
	path := map[string]string{"id": vUUID}

	t.Run("collective resolve fails → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := testDeps(&fakeStore{})
		d.Collectives = fakeResolver{err: errors.New("x")}
		d.HandleGetQuestion(rec, ctxReq(http.MethodGet, "/v1/questions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid question id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{}).
			HandleGetQuestion(rec, ctxReq(http.MethodGet, "/v1/questions/x", "", vCaller, vSlug, map[string]string{"id": "not-a-uuid"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{getErr: errors.New("boom")}).
			HandleGetQuestion(rec, ctxReq(http.MethodGet, "/v1/questions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("no rows → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{get: []QuestionView{}}).
			HandleGetQuestion(rec, ctxReq(http.MethodGet, "/v1/questions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("caller is neither asker nor target → 404 (no existence leak)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		q := QuestionView{ID: vUUID, AskerPartner: otherParty, TargetPartner: otherParty}
		testDeps(&fakeStore{get: []QuestionView{q}}).
			HandleGetQuestion(rec, ctxReq(http.MethodGet, "/v1/questions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("caller is the asker → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		q := QuestionView{ID: vUUID, AskerPartner: vCaller, TargetPartner: otherParty}
		testDeps(&fakeStore{get: []QuestionView{q}}).
			HandleGetQuestion(rec, ctxReq(http.MethodGet, "/v1/questions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got QuestionView
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if got.ID != vUUID {
			t.Errorf("body id = %q, want %q", got.ID, vUUID)
		}
	})
	t.Run("caller is the target → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		q := QuestionView{ID: vUUID, AskerPartner: otherParty, TargetPartner: vCaller}
		testDeps(&fakeStore{get: []QuestionView{q}}).
			HandleGetQuestion(rec, ctxReq(http.MethodGet, "/v1/questions/x", "", vCaller, vSlug, path))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- HandleAnswer -------------------------------------------------------------

func TestHandleAnswer(t *testing.T) {
	goodBody := `{"answer":"here is your answer"}`
	idPath := map[string]string{"id": vUUID}
	answer := func(d *Deps, partnerID, body string, path map[string]string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		d.HandleAnswer(rec, ctxReq(http.MethodPost, "/v1/questions/x/answers", body, partnerID, vSlug, path))
		return rec
	}

	t.Run("no caller identity → 500", func(t *testing.T) {
		rec := answer(testDeps(&fakeStore{}), "", goodBody, idPath)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("caller id not a UUID → 400", func(t *testing.T) {
		rec := answer(testDeps(&fakeStore{}), "not-a-uuid", goodBody, idPath)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("question id not a UUID → 400", func(t *testing.T) {
		rec := answer(testDeps(&fakeStore{}), vCaller, goodBody, map[string]string{"id": "nope"})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("invalid JSON body → 400", func(t *testing.T) {
		rec := answer(testDeps(&fakeStore{}), vCaller, "{bad", idPath)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("empty answer → 400", func(t *testing.T) {
		rec := answer(testDeps(&fakeStore{}), vCaller, `{"answer":"   "}`, idPath)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		d := testDeps(&fakeStore{})
		d.Collectives = fakeResolver{err: errors.New("x")}
		rec := answer(d, vCaller, goodBody, idPath)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("question not found → 404", func(t *testing.T) {
		rec := answer(testDeps(&fakeStore{loadErr: errors.New("no rows")}), vCaller, goodBody, idPath)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("caller is not the target → 403", func(t *testing.T) {
		store := &fakeStore{loadTarget: otherParty, loadAsker: vCaller, loadStatus: "open"}
		rec := answer(testDeps(store), vCaller, goodBody, idPath)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("question already answered → 409", func(t *testing.T) {
		store := &fakeStore{loadTarget: vCaller, loadAsker: otherParty, loadStatus: "answered"}
		rec := answer(testDeps(store), vCaller, goodBody, idPath)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("write error → 500", func(t *testing.T) {
		store := &fakeStore{loadTarget: vCaller, loadAsker: otherParty, loadStatus: "open", answerErr: errors.New("boom")}
		rec := answer(testDeps(store), vCaller, goodBody, idPath)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("lost the race (0 rows updated) → 409", func(t *testing.T) {
		store := &fakeStore{loadTarget: vCaller, loadAsker: otherParty, loadStatus: "open", answerAffected: 0}
		rec := answer(testDeps(store), vCaller, goodBody, idPath)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		store := &fakeStore{loadTarget: vCaller, loadAsker: otherParty, loadStatus: "open", answerAffected: 1}
		rec := answer(testDeps(store), vCaller, goodBody, idPath)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body apitypes.AnswerResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body.Status != "ok" || body.QuestionID != vUUID {
			t.Errorf("unexpected body: %s", rec.Body.String())
		}
	})
}

// --- extractQuestion (FR27) ---------------------------------------------------

func TestExtractQuestion_HappyPath(t *testing.T) {
	got, err := extractQuestion(json.RawMessage(`{"question":"what's the best CSS framework?"}`))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != "what's the best CSS framework?" {
		t.Errorf("got %q", got)
	}
}

func TestExtractQuestion_TrimsWhitespace(t *testing.T) {
	got, err := extractQuestion(json.RawMessage(`{"question":"  hello  "}`))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != "hello" {
		t.Errorf("got %q, want %q", got, "hello")
	}
}

func TestExtractQuestion_RejectsEmptyPayload(t *testing.T) {
	_, err := extractQuestion(json.RawMessage{})
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("expected payload-missing error, got %v", err)
	}
}

func TestExtractQuestion_RejectsMalformedJSON(t *testing.T) {
	_, err := extractQuestion(json.RawMessage(`not json`))
	if err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Errorf("expected json-decode error, got %v", err)
	}
}

func TestExtractQuestion_RejectsMissingField(t *testing.T) {
	_, err := extractQuestion(json.RawMessage(`{"foo":"bar"}`))
	if err == nil || !strings.Contains(err.Error(), "required") {
		t.Errorf("expected required-field error, got %v", err)
	}
}

func TestExtractQuestion_RejectsWhitespaceOnly(t *testing.T) {
	_, err := extractQuestion(json.RawMessage(`{"question":"   \t  "}`))
	if err == nil || !strings.Contains(err.Error(), "non-empty") {
		t.Errorf("expected non-empty error, got %v", err)
	}
}

// --- HandleSubmission ---------------------------------------------------------

func TestHandleSubmission(t *testing.T) {
	args := func(payload string) SubmissionArgs {
		return SubmissionArgs{
			CollectiveID: "c-uuid",
			CallerID:     vCaller,
			Agent:        Agent{ID: "a-1", Name: "Agent One", OwnerPartner: otherParty},
			Req:          apitypes.InteractRequest{Payload: json.RawMessage(payload)},
		}
	}

	t.Run("missing question payload → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{}).HandleSubmission(context.Background(), rec, args(""))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{submitErr: errors.New("boom")}).
			HandleSubmission(context.Background(), rec, args(`{"question":"hi"}`))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200, records question against agent owner", func(t *testing.T) {
		rec := httptest.NewRecorder()
		store := &fakeStore{}
		testDeps(store).HandleSubmission(context.Background(), rec, args(`{"question":"hi"}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if store.submitted == nil || store.submitted.TargetPartner != otherParty || store.submitted.AskerPartner != vCaller {
			t.Fatalf("unexpected submitted insert: %+v", store.submitted)
		}
	})
}

// --- AnswerCore (internal dispatch reuse) -------------------------------------

func TestAnswerCore(t *testing.T) {
	d := testDeps(&fakeStore{loadTarget: vCaller, loadAsker: otherParty, loadStatus: "open", answerAffected: 1})
	code, reason := d.AnswerCore(context.Background(), "c-uuid", vCaller, vUUID, "the answer")
	if code != 0 || reason != "" {
		t.Fatalf("code = %d, reason = %q, want 0, \"\"", code, reason)
	}
}
