package main

import "testing"

func TestResolveForeignEvals_NoFile(t *testing.T) {
	o := resolveForeignEvals(nil)
	if o.ValidJSON != nil || o.CaseCount != 0 {
		t.Errorf("no evals file should produce a zero-value outcome, got %+v", o)
	}
}

func TestResolveForeignEvals_ConformantPassesThroughUntranslated(t *testing.T) {
	raw := []byte(`{"evals":[{"id":1,"prompt":"do a thing","assertions":["it works"]}]}`)
	o := resolveForeignEvals(raw)
	if o.ValidJSON == nil {
		t.Fatal("want a usable suite")
	}
	if o.Translated {
		t.Error("a spec-conformant suite needs validation, not translation")
	}
	if o.CaseCount != 1 {
		t.Errorf("case count = %d, want 1", o.CaseCount)
	}
}

func TestResolveForeignEvals_NearMissIsTranslated(t *testing.T) {
	raw := []byte(`{"evals":[{"id":1,"input":"do a thing","criteria":["it works"]}]}`)
	o := resolveForeignEvals(raw)
	if o.ValidJSON == nil {
		t.Fatal("want the near-miss shape to translate to a usable suite")
	}
	if !o.Translated {
		t.Error("want Translated=true for a near-miss mapping")
	}
}

func TestResolveForeignEvals_UnrecognizedIsSkippedWithCount(t *testing.T) {
	raw := []byte(`{"evals":[{"name":"t1"},{"name":"t2"}]}`)
	o := resolveForeignEvals(raw)
	if o.ValidJSON != nil {
		t.Errorf("an unrecognized shape must not be reported usable: %+v", o)
	}
	if o.CaseCount != 2 {
		t.Errorf("want the loose entry count (2) surfaced for the skip notice, got %d", o.CaseCount)
	}
}

func TestEvalImportResponse_NilWhenNothingFound(t *testing.T) {
	if evalImportResponse(foreignEvalsOutcome{}) != nil {
		t.Error("no evals file at all should produce no eval_import block")
	}
}

func TestEvalImportResponse_NamesUntranslatedCount(t *testing.T) {
	resp := evalImportResponse(foreignEvalsOutcome{CaseCount: 3})
	if resp["usable"] != false {
		t.Errorf("want usable=false, got %+v", resp)
	}
	note, _ := resp["note"].(string)
	if note == "" {
		t.Error("want a named notice for unusable-but-present eval content, never silence")
	}
}
