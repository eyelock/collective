package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// runGold runs one Gold check whose target last passed at 100%.
func runGold(t *testing.T, gold *fakeGoldStore, suite string, fail func(evalModelCall) bool) *fakeSilverStore {
	t.Helper()
	st := &fakeSilverStore{evals: json.RawMessage(suite), evalsOK: true}
	s := silverServer(st, &fakeEvalJobs{})
	s.llm = evalModel(t, fail)
	s.gold = gold
	s.evalLoader = fakeEvalLoader{ok: true, data: evalSkillData{
		ID: vUUID, Name: "greeter", Body: failSkillBody, RuntimeMode: "sovereign",
		Frontmatter: json.RawMessage(`{"description":"greets people"}`),
		Evals:       json.RawMessage(suite), ContentHash: failTestHash,
	}}
	if err := s.runSilver(context.Background(), SilverEvalArgs{
		RunID: "run-1", SkillID: vUUID, CollectiveID: "c-uuid", CollectiveSlug: "c0", CallerID: vCaller,
		AppliedThreshold: 0.8, RunKind: "gold", GoldTargetID: "t1", GoldContentHash: failTestHash,
		TargetVendor: failTestVendor, TargetModel: failTestModel,
	}); err != nil {
		t.Fatalf("runSilver: %v", err)
	}
	if len(st.completed) != 1 {
		t.Fatalf("want one completed run, got %+v", st.completed)
	}
	return st
}

func passedBefore() *fakeGoldStore {
	return &fakeGoldStore{prevFound: true, prevRate: 1, prevStatus: "passed"}
}

func TestGoldRun_UnansweredCallsAreNotAResult(t *testing.T) {
	cases := []struct {
		name string
		fail func(evalModelCall) bool
	}{
		{"every call", func(evalModelCall) bool { return true }},
		{"one case of two", func(c evalModelCall) bool { return c.isCase() && strings.Contains(c.body, failCaseTwo) }},
		{"only the baseline", func(c evalModelCall) bool { return c.isCase() && !c.withSkill }},
		{"only the trigger judge", func(c evalModelCall) bool { return c.trigger }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gold := passedBefore()
			st := runGold(t, gold, failSuite, tc.fail)
			if got := st.completed[0].status; got != "error" {
				t.Errorf("status = %q, want error", got)
			}
			if len(gold.notified) != 0 {
				t.Errorf("notified %v, want no notice", gold.notified)
			}
			if len(gold.marked) != 0 {
				t.Errorf("target %v was marked as run", gold.marked)
			}
			if len(gold.retried) != 1 || gold.retried[0] != goldUnansweredRetry {
				t.Errorf("retried = %v, want one retry after %v", gold.retried, goldUnansweredRetry)
			}
		})
	}
}

func TestGoldRun_AnsweredAndWorseStillNotifies(t *testing.T) {
	const worse = `{"evals":[{"id":1,"prompt":"` + failCaseOne + `","checks":[{"type":"contains","claim":"no such words"}]}]}`
	gold := passedBefore()
	st := runGold(t, gold, worse, func(evalModelCall) bool { return false })
	if got := st.completed[0].status; got != "failed" {
		t.Errorf("status = %q, want failed", got)
	}
	if len(gold.notified) != 1 || gold.notified[0] != "skill.gold.regressed" {
		t.Errorf("notified = %v, want a regression notice", gold.notified)
	}
	if len(gold.marked) != 1 || len(gold.retried) != 0 {
		t.Errorf("marked = %v, retried = %v, want the run counted", gold.marked, gold.retried)
	}
	// The run is stored before the lookup, so the lookup must leave it out.
	if gold.comparedTo != "run-1" {
		t.Errorf("lookup left out %q, want run-1", gold.comparedTo)
	}
}

func TestGoldRun_RetrySchedulingFailureSendsNoNotice(t *testing.T) {
	gold := passedBefore()
	gold.retryErr = errors.New("db down")
	runGold(t, gold, failSuite, func(evalModelCall) bool { return true })
	if len(gold.notified) != 0 || len(gold.marked) != 0 {
		t.Errorf("notified = %v, marked = %v, want neither", gold.notified, gold.marked)
	}
}
