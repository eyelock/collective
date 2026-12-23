// Foreign eval-suite interop — slice 4 of S8b (ADR-0181). An externally
// imported skill's evals/evals.json (if it ships one, fetchExternalSkill
// already reads it) is mostly not actually "foreign": ADR-0140 adopted the
// agentskills.io shape as the platform's own canonical format, so a
// spec-conformant source needs validation, not translation. A small,
// explicit set of near-miss shapes get a deterministic field-rename mapping.
// Anything else is left untranslated and named, never silently dropped.
package main

import (
	"encoding/json"

	"github.com/eyelock/collective/libs/evalspec"
)

// foreignEvalsOutcome is what fetchExternalSkill's raw evals bytes (if any)
// resolved to.
type foreignEvalsOutcome struct {
	ValidJSON  json.RawMessage // nil unless a usable (validated or translated) suite was found
	Translated bool            // true when ValidJSON came from the near-miss mapping, not a direct pass
	CaseCount  int             // number of eval-like entries found in raw, whether or not they were usable — for the "N eval cases found, not translated" notice
}

// resolveForeignEvals validates raw evals/evals.json bytes against the
// agentskills.io shape ADR-0140 already adopted; on failure, tries the small
// recognized near-miss mapping (input/expected/criteria); on failure of
// that too, reports the case count found so the import result can name what
// wasn't translated rather than silently dropping it. raw == nil (the source
// repo shipped no evals/evals.json at all) returns a zero-value outcome.
func resolveForeignEvals(raw []byte) foreignEvalsOutcome {
	if len(raw) == 0 {
		return foreignEvalsOutcome{}
	}
	if doc, errs, err := evalspec.Validate(raw); err == nil && len(errs) == 0 {
		return foreignEvalsOutcome{ValidJSON: json.RawMessage(raw), CaseCount: len(doc.Evals)}
	}
	if mapped, ok := evalspec.TranslateNearMiss(raw); ok {
		b, _ := json.Marshal(mapped)
		return foreignEvalsOutcome{ValidJSON: b, Translated: true, CaseCount: len(mapped.Evals)}
	}
	// Not recognized in any known shape — best-effort count of "eval-like"
	// entries for the skip notice: an unstructured top-level "evals" array,
	// if one exists at all, however malformed its case objects are.
	var loose struct {
		Evals []json.RawMessage `json:"evals"`
	}
	_ = json.Unmarshal(raw, &loose)
	return foreignEvalsOutcome{CaseCount: len(loose.Evals)}
}
