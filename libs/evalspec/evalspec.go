// Package evalspec is the shared, in-process form of the agentskills.io
// evals.json validation ADR-0140 defined — extracted to libs/ so both
// services/gateway (the Silver eval engine, the original owner) and
// services/registry (ADR-0181 §Slice 4's foreign eval-suite interop, which
// validates an externally-fetched evals.json before staging/import) can call
// the exact same schema check. Neither service can import the other's
// package, and gateway's internal/ tree is unreachable from outside its own
// module root regardless — a shared libs package is the only seam that
// avoids a second, drifting reimplementation of "what is a valid eval case."
//
// This package owns validation and the near-miss field-rename mapping only.
// Grading (assertion/check execution, LLM-judge calls) stays exactly where
// it is in services/gateway/skill_silver.go — that needs the LLM dispatch
// seam and has no reason to move.
package evalspec

import (
	"encoding/json"
	"fmt"
	"strings"
)

// EvalCheck is a deterministic predicate run against an output, with no LLM
// call — the platform's form of agentskills.io "verification scripts".
type EvalCheck struct {
	Type  string `json:"type"`
	Claim string `json:"claim,omitempty"`
}

// EvalCase is one agentskills.io eval case. Assertions are LLM-judged
// strings; Checks are the deterministic platform extension. A case needs a
// unique id and at least one assertion or check.
type EvalCase struct {
	ID             int         `json:"id"`
	Prompt         string      `json:"prompt"`
	ExpectedOutput string      `json:"expected_output,omitempty"`
	Files          []string    `json:"files,omitempty"`
	Assertions     []string    `json:"assertions,omitempty"`
	Checks         []EvalCheck `json:"checks,omitempty"`
}

// EvalsDoc is the top-level evals.json document.
type EvalsDoc struct {
	SkillName string     `json:"skill_name,omitempty"`
	Evals     []EvalCase `json:"evals"`
}

// CaseError is a per-case validation failure.
type CaseError struct {
	Index   int    `json:"index"`
	CaseID  int    `json:"case_id"`
	Message string `json:"message"`
}

// Validate parses + validates an evals.json document. On any per-case error
// it returns the parsed doc (best-effort) and the list of errors; a hard
// JSON syntax error returns it as err. Every case needs a unique non-zero
// integer id and at least one assertion or check (ADR-0140 §3).
func Validate(raw []byte) (EvalsDoc, []CaseError, error) {
	var doc EvalsDoc
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		// Retry lenient: unknown fields are tolerated (forward-compat), only
		// true syntax errors are fatal.
		if err2 := json.Unmarshal(raw, &doc); err2 != nil {
			return EvalsDoc{}, nil, fmt.Errorf("not valid JSON: %w", err2)
		}
	}
	var errs []CaseError
	seen := map[int]bool{}
	if len(doc.Evals) == 0 {
		errs = append(errs, CaseError{Index: -1, Message: "needs at least one eval case"})
	}
	for i, c := range doc.Evals {
		if c.ID == 0 {
			errs = append(errs, CaseError{Index: i, CaseID: c.ID, Message: "every case needs a unique non-zero integer id"})
		} else if seen[c.ID] {
			errs = append(errs, CaseError{Index: i, CaseID: c.ID, Message: fmt.Sprintf("duplicate case id %d", c.ID)})
		}
		seen[c.ID] = true
		if strings.TrimSpace(c.Prompt) == "" {
			errs = append(errs, CaseError{Index: i, CaseID: c.ID, Message: "case needs a prompt"})
		}
		if len(c.Assertions) == 0 && len(c.Checks) == 0 {
			errs = append(errs, CaseError{Index: i, CaseID: c.ID, Message: "case needs at least one assertion or check"})
		}
	}
	return doc, errs, nil
}

// nearMissCase is the small set of recognized near-miss shapes ADR-0181
// §Slice 4 defines — a foreign suite that doesn't quite match the
// agentskills.io spec but is close enough for a deterministic field rename.
// Deliberately NOT an LLM-based interpretation step: this only ever parses
// text from an untrusted source, never executes or infers from it.
type nearMissCase struct {
	ID             int      `json:"id"`
	Prompt         string   `json:"prompt"`
	Input          string   `json:"input"`
	ExpectedOutput string   `json:"expected_output"`
	Expected       string   `json:"expected"`
	Assertions     []string `json:"assertions"`
	Criteria       []string `json:"criteria"`
}

type nearMissDoc struct {
	SkillName string         `json:"skill_name,omitempty"`
	Evals     []nearMissCase `json:"evals"`
}

// TranslateNearMiss attempts the recognized field-rename mapping (input →
// prompt, expected → expected_output, criteria → assertions) and re-validates
// the result. Returns ok=false when raw doesn't even parse as the near-miss
// shape (a top-level "evals" array of case-like objects) — that's the signal
// to fall back to "found but not translated," not silently drop it.
func TranslateNearMiss(raw []byte) (EvalsDoc, bool) {
	var nm nearMissDoc
	if err := json.Unmarshal(raw, &nm); err != nil || len(nm.Evals) == 0 {
		return EvalsDoc{}, false
	}
	doc := EvalsDoc{SkillName: nm.SkillName}
	for _, c := range nm.Evals {
		prompt := c.Prompt
		if prompt == "" {
			prompt = c.Input
		}
		expected := c.ExpectedOutput
		if expected == "" {
			expected = c.Expected
		}
		assertions := c.Assertions
		if len(assertions) == 0 {
			assertions = c.Criteria
		}
		doc.Evals = append(doc.Evals, EvalCase{
			ID: c.ID, Prompt: prompt, ExpectedOutput: expected, Assertions: assertions,
		})
	}
	remapped, errs, err := Validate(mustMarshal(doc))
	if err != nil || len(errs) > 0 {
		return EvalsDoc{}, false
	}
	return remapped, true
}

func mustMarshal(doc EvalsDoc) []byte {
	b, _ := json.Marshal(doc)
	return b
}
