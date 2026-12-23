package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/questions"
)

// fakeQuestionStore is the shared questions.Store fake for package main's
// tests that exercise handleInbox (cross-domain aggregator, unmoved) and the
// handleInteract "question" / internal-dispatch "question" call sites that
// still live in package main.
type fakeQuestionStore struct {
	get    []questions.QuestionView
	getErr error

	loadTarget, loadAsker, loadAgent, loadStatus string
	loadErr                                      error

	answerAffected int64
	answerErr      error

	submitErr error
	submitted *questions.Insert

	inbox    []questions.QuestionView
	inboxErr error
	// includeAsked records what the last inbox read asked for.
	includeAsked bool

	answered     []questions.QuestionView
	answeredList error

	answeredCount int64
	answeredErr   error
}

func (f *fakeQuestionStore) GetQuestion(_ context.Context, _, _ string) ([]questions.QuestionView, error) {
	return f.get, f.getErr
}
func (f *fakeQuestionStore) ListInboxQuestions(_ context.Context, _, _ string, includeAsked bool) ([]questions.QuestionView, error) {
	f.includeAsked = includeAsked
	return f.inbox, f.inboxErr
}
func (f *fakeQuestionStore) ListAnsweredQuestions(_ context.Context, _, _ string) ([]questions.QuestionView, error) {
	return f.answered, f.answeredList
}
func (f *fakeQuestionStore) LoadQuestionForAnswer(_ context.Context, _, _ string) (target, asker, agentID, status string, err error) {
	return f.loadTarget, f.loadAsker, f.loadAgent, f.loadStatus, f.loadErr
}
func (f *fakeQuestionStore) AnswerQuestion(_ context.Context, _, _, _, _ string, _ []byte) (int64, error) {
	return f.answerAffected, f.answerErr
}
func (f *fakeQuestionStore) CountAnsweredByPartner(_ context.Context, _, _ string) (int64, error) {
	return f.answeredCount, f.answeredErr
}
func (f *fakeQuestionStore) SubmitQuestion(_ context.Context, q questions.Insert, _ []byte) error {
	f.submitted = &q
	return f.submitErr
}

// questionsDepsFor builds a *questions.Deps wired to the fake store, for test
// helpers that need to exercise the "question" engagement-level dispatch
// (handleInteract) or the internal-dispatch AnswerCore reuse.
func questionsDepsFor(q questions.Store) *questions.Deps {
	return &questions.Deps{Store: q, Collectives: happyResolver(), Logger: discardLogger()}
}
