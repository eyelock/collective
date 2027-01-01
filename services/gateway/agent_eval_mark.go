// What an agent eval run tested, and whether that is still the agent
// (ADR-0177 §1). A run keeps a copy; the "out of date" mark is worked out from
// it when the run is read, by content, and is never stored.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// agentAnsweredWith is what an answer was made from.
type agentAnsweredWith struct {
	Prompt string
	// Runtime: the Partner's own runtime answered, and Model says nothing.
	Runtime bool
	Model   pricedModel
}

// agentEvalTested is a run's copy of what it tests. The skills are
// skill_versions, the grading model vendor and model, and the runner and payer
// their own columns.
type agentEvalTested struct {
	Prompt string `json:"prompt"`
	// Model is the model asked to answer; nil on a Partner's own runtime.
	Model *pricedModel `json:"model"`
	Cases []evalCase   `json:"cases"`
}

// runSource is what a stored run holds for its mark. It is not sent out.
type runSource struct {
	// tested is nil on a run from before the copy was kept.
	tested         *agentEvalTested
	partnerRuntime bool
	runBy          string
	payer          string
}

func (r runSource) answerModel() *pricedModel {
	if r.tested == nil {
		return nil
	}
	return r.tested.Model
}

// decodeTested reads agent_evals.tested; NULL stays nil.
func decodeTested(raw []byte) (*agentEvalTested, error) {
	if raw == nil {
		return nil, nil
	}
	var out agentEvalTested
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// testedAtStart is the copy a run is queued with.
func testedAtStart(sc agentEvalScope, models agentEvalModels, doc evals.EvalsDoc) agentEvalTested {
	t := agentEvalTested{Prompt: sc.Agent.SystemPrompt, Cases: doc.Evals}
	if r := models.answer; r != nil {
		t.Model = &pricedModel{Vendor: r.Vendor, Model: r.Model}
	}
	return t
}

// testedRecord follows a run's copy while its cases are answered.
type testedRecord struct {
	tested         *agentEvalTested
	partnerRuntime bool
	// answered: an answer the copy describes is already kept.
	answered bool
}

// errAgentEvalAgentMoved stops a run from grading two agents as one.
var errAgentEvalAgentMoved = errors.New("agent prompt or model changed during the run")

// noteAnsweredWith holds the copy to what the answers were made from. The agent
// may have changed while the run was queued, so the first answer corrects the
// copy; a later one that differs stops the run.
func (s *server) noteAnsweredWith(ctx context.Context, runID string, saw *agentAnsweredWith, record *testedRecord) error {
	if saw == nil || record.tested == nil {
		return nil
	}
	same := saw.Prompt == record.tested.Prompt && saw.Runtime == record.partnerRuntime &&
		(saw.Runtime || record.tested.Model != nil && *record.tested.Model == saw.Model)
	switch {
	case same:
	case record.answered:
		return errAgentEvalAgentMoved
	default:
		record.tested.Prompt, record.tested.Model = saw.Prompt, &saw.Model
		if saw.Runtime {
			record.tested.Model = nil
		}
		record.partnerRuntime = saw.Runtime
		if err := s.agentEvals.SetAgentEvalTested(ctx, runID, *record.tested, record.partnerRuntime); err != nil {
			return fmt.Errorf("record what was tested: %w", err)
		}
	}
	record.answered = true
	return nil
}

// The mark's states, and the parts it names.
const (
	markCurrent   = "current"
	markOutOfDate = "out_of_date"
	markNotKnown  = "not_known"

	partPrompt = "prompt"
	partSkills = "skills"
	partModel  = "model"
	partCases  = "cases"

	noteNotKnownTested = "not known what was tested"
	noteRuntimeUnknown = "changes on the agent's own runtime are not known"
)

// agentRunMark says whether a run still describes the agent.
type agentRunMark struct {
	State string `json:"state"` // current | out_of_date | not_known
	// Changed names each part that differs now: prompt, skills, model, cases.
	Changed []string `json:"changed,omitempty"`
	// Skills names the skills that differ.
	Skills []string `json:"skills,omitempty"`
	Note   string   `json:"note,omitempty"`
}

// agentNow is the agent as it is when a run is read. A part that could not be
// read is left out of the comparison and makes the mark say nothing.
type agentNow struct {
	prompt  string
	runtime bool
	// skills is nil when the gateway loads none.
	skills []skillRuntimeRow
	cases  []evalCase
	// model is the model that would answer the runner now.
	model func(payer, runBy string) pricedModel
	err   error
}

// agentAsItIs reads the agent once for all the runs of a request.
func (s *server) agentAsItIs(ctx context.Context, sc agentEvalScope) agentNow {
	now := agentNow{prompt: sc.Agent.SystemPrompt, runtime: sc.Agent.RuntimeURL != ""}
	ctx = withEnabledSkillsMemo(ctx)
	suite, found, err := s.agentEvals.GetAgentEvalSuite(ctx, sc.AgentID, sc.CollectiveID)
	if err == nil && found {
		var doc evals.EvalsDoc
		if err = json.Unmarshal(suite.Evals, &doc); err == nil {
			now.cases = doc.Evals
		}
	}
	if err == nil && !now.runtime && s.skillRuntime != nil {
		now.skills, err = s.enabledSkills(ctx, sc.AgentID)
		if err == nil && now.skills == nil {
			now.skills = []skillRuntimeRow{}
		}
	}
	if err != nil {
		s.logger.Error("agent-eval: read the agent for the out of date mark failed", "err", err, "agent", sc.AgentID)
		now.err = err
		return now
	}
	models := map[string]pricedModel{}
	now.model = func(payer, runBy string) pricedModel {
		holder := evalKeyHolder(payer, runBy)
		m, ok := models[holder]
		if !ok {
			r := s.resolveLLM(ctx, sc.Agent, sc.CollectiveID, holder, "")
			m = pricedModel{Vendor: r.Vendor, Model: r.Model}
			models[holder] = m
		}
		return m
	}
	return now
}

// mark compares what a run tested with the agent now. A run still going has
// none.
func (n agentNow) mark(status string, run runSource, ran []agentEvalSkillVersion) *agentRunMark {
	if !evals.IsTerminal(status) {
		return nil
	}
	if run.tested == nil {
		return &agentRunMark{State: markNotKnown, Note: noteNotKnownTested}
	}
	if n.err != nil {
		return nil
	}
	m := &agentRunMark{State: markCurrent}
	if n.prompt != run.tested.Prompt {
		m.Changed = append(m.Changed, partPrompt)
	}
	// skill_versions is nil when the run never loaded them.
	if !n.runtime && !run.partnerRuntime && n.skills != nil && ran != nil {
		if m.Skills = changedSkills(ran, n.skills); len(m.Skills) > 0 {
			m.Changed = append(m.Changed, partSkills)
		}
	}
	switch {
	case n.runtime != run.partnerRuntime:
		m.Changed = append(m.Changed, partModel)
	case !n.runtime && run.tested.Model != nil && *run.tested.Model != n.model(run.payer, run.runBy):
		m.Changed = append(m.Changed, partModel)
	}
	if !sameCases(run.tested.Cases, n.cases) {
		m.Changed = append(m.Changed, partCases)
	}
	if len(m.Changed) > 0 {
		m.State = markOutOfDate
	}
	if n.runtime || run.partnerRuntime {
		m.Note = noteRuntimeUnknown
	}
	return m
}

// changedSkills names the skills added, removed or holding something else.
func changedSkills(ran []agentEvalSkillVersion, now []skillRuntimeRow) []string {
	type skill struct{ name, hash string }
	left := map[skill]int{}
	for _, v := range ran {
		left[skill{v.Name, v.ContentHash}]++
	}
	var names []string
	for _, sk := range now {
		k := skill{sk.Name, sk.ContentHash}
		if left[k] > 0 {
			left[k]--
			continue
		}
		names = append(names, sk.Name)
	}
	for k, n := range left {
		if n > 0 {
			names = append(names, k.name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// sameCases compares two suites' cases by content, whatever their order.
func sameCases(a, b []evalCase) bool {
	canonical := func(cs []evalCase) []string {
		out := make([]string, 0, len(cs))
		for _, c := range cs {
			raw, _ := json.Marshal(c)
			out = append(out, string(raw))
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(canonical(a), canonical(b))
}

// warnOtherGraders marks each graded run whose grading model is not that of the
// graded run before it. runs are newest first.
func warnOtherGraders(runs []agentRunListItem) {
	newer := -1
	for i, r := range runs {
		if !r.graded() {
			continue
		}
		if newer >= 0 && (runs[newer].Vendor != r.Vendor || runs[newer].Model != r.Model) {
			runs[newer].GraderWarning = fmt.Sprintf("graded by %s %s, the run before it by %s %s: compare their results with care",
				runs[newer].Vendor, runs[newer].Model, r.Vendor, r.Model)
		}
		newer = i
	}
}

// graded reports whether a model graded any of the run.
func (r agentRunListItem) graded() bool {
	if r.Model == "" {
		return false
	}
	return r.tested == nil || slices.ContainsFunc(r.tested.Cases, func(c evalCase) bool { return len(c.Assertions) > 0 })
}
