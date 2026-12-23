package evalspec

import "testing"

func TestValidate_ConformantSuitePassesCleanly(t *testing.T) {
	raw := []byte(`{"skill_name":"x","evals":[{"id":1,"prompt":"do a thing","assertions":["it works"]}]}`)
	doc, errs, err := Validate(raw)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(errs) != 0 {
		t.Fatalf("want no case errors, got %v", errs)
	}
	if len(doc.Evals) != 1 {
		t.Fatalf("want 1 case, got %d", len(doc.Evals))
	}
}

func TestValidate_MissingIDIsAnError(t *testing.T) {
	raw := []byte(`{"evals":[{"prompt":"x","assertions":["y"]}]}`)
	_, errs, err := Validate(raw)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(errs) == 0 {
		t.Fatal("want a case error for the missing id")
	}
}

func TestValidate_HardSyntaxErrorReturnsErr(t *testing.T) {
	if _, _, err := Validate([]byte(`{not json`)); err == nil {
		t.Fatal("want an error for malformed JSON")
	}
}

func TestTranslateNearMiss_InputExpectedCriteriaRenamed(t *testing.T) {
	raw := []byte(`{"evals":[{"id":1,"input":"do a thing","expected":"a result","criteria":["it works"]}]}`)
	doc, ok := TranslateNearMiss(raw)
	if !ok {
		t.Fatal("want the near-miss shape to translate")
	}
	if len(doc.Evals) != 1 {
		t.Fatalf("want 1 case, got %d", len(doc.Evals))
	}
	c := doc.Evals[0]
	if c.Prompt != "do a thing" || c.ExpectedOutput != "a result" || len(c.Assertions) != 1 || c.Assertions[0] != "it works" {
		t.Errorf("fields not renamed correctly: %+v", c)
	}
}

func TestTranslateNearMiss_UnrecognizedShapeFails(t *testing.T) {
	// A completely different suite format (e.g. a pytest-style harness) has
	// no "evals" array at all — must fail translation, not silently produce
	// an empty-but-"ok" doc.
	raw := []byte(`{"tests":[{"name":"test_one","assert":"foo == bar"}]}`)
	if _, ok := TranslateNearMiss(raw); ok {
		t.Fatal("want an unrecognized shape to fail translation")
	}
}

func TestTranslateNearMiss_StillInvalidAfterMappingFails(t *testing.T) {
	// Recognized top-level shape, but a case with neither prompt/input nor
	// any assertions/criteria remains invalid after mapping — must not be
	// reported ok.
	raw := []byte(`{"evals":[{"id":1}]}`)
	if _, ok := TranslateNearMiss(raw); ok {
		t.Fatal("want a case still missing prompt+assertions to fail even after mapping")
	}
}
