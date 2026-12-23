package main

import (
	"strings"
	"testing"
)

func TestSyntheticDecoyPrompt(t *testing.T) {
	p := syntheticDecoyPrompt("my-skill", "Use this skill when you need X")
	if !strings.Contains(p, "my-skill") || !strings.Contains(p, "decoys") {
		t.Error("decoy prompt missing skill name or 'decoys' key")
	}
}

func TestParseSyntheticDecoys(t *testing.T) {
	reply := `here you go: {"decoys":["desc A","desc B","desc C"]}`
	decoys := parseSyntheticDecoys(reply)
	if len(decoys) != 3 || decoys[0] != "desc A" {
		t.Fatalf("got %v", decoys)
	}
	if got := parseSyntheticDecoys("not json at all"); len(got) != 0 {
		t.Error("garbage should return nil")
	}
	// empty decoys key
	if got := parseSyntheticDecoys(`{"decoys":[]}`); len(got) != 0 {
		t.Error("empty decoys should return nil")
	}
	// malformed JSON after opening brace — unmarshal error path
	if got := parseSyntheticDecoys("{invalid json}"); len(got) != 0 {
		t.Error("malformed JSON body should return nil")
	}
}

func TestTriggerJudgePrompt(t *testing.T) {
	p := triggerJudgePrompt("Use this when X", []string{"desc B", "desc C"}, "I need X")
	if !strings.Contains(p, "  0:") || !strings.Contains(p, "  1:") || !strings.Contains(p, "  2:") {
		t.Error("judge prompt must list all options 0-indexed")
	}
	if !strings.Contains(p, "I need X") {
		t.Error("judge prompt must contain the user request")
	}
}

func TestParseTriggerVerdict(t *testing.T) {
	v, ok := parseTriggerVerdict(`some prose {"index":0,"evidence":"good match"} more prose`)
	if !ok || v.Index != 0 || v.Evidence != "good match" {
		t.Fatalf("got %+v ok=%v", v, ok)
	}
	// index -1 (no match)
	v2, ok2 := parseTriggerVerdict(`{"index":-1,"evidence":"no match"}`)
	if !ok2 || v2.Index != -1 {
		t.Fatalf("no-match verdict: %+v ok=%v", v2, ok2)
	}
	if _, ok3 := parseTriggerVerdict("garbage"); ok3 {
		t.Error("garbage should return not-ok")
	}
	// malformed JSON after opening brace — unmarshal error path
	if _, ok4 := parseTriggerVerdict("{invalid json}"); ok4 {
		t.Error("malformed JSON body should return not-ok")
	}
}

func TestScoreTrigger(t *testing.T) {
	cases := []triggerCaseResult{
		{Selected: true},
		{Selected: true},
		{Selected: false},
		{Selected: true},
	}
	if got := scoreTrigger(cases); got != 0.75 {
		t.Errorf("scoreTrigger = %v, want 0.75", got)
	}
	if scoreTrigger(nil) != 0 {
		t.Error("empty results should score 0")
	}
}

func TestParseImproveCandidates(t *testing.T) {
	reply := `{"candidates":["Use this when A","Use this when B","Use this when C"]}`
	cands := parseImproveCandidates(reply)
	if len(cands) != 3 || cands[0] != "Use this when A" {
		t.Fatalf("got %v", cands)
	}
	if got := parseImproveCandidates("bad json"); len(got) != 0 {
		t.Error("garbage should return nil")
	}
	// malformed JSON after opening brace — unmarshal error path
	if got := parseImproveCandidates("{invalid json}"); len(got) != 0 {
		t.Error("malformed JSON body should return nil")
	}
}

func TestImproveCandidatesPrompt(t *testing.T) {
	// without hints — baseline path
	p := improveCandidatesPrompt("my-skill", "current desc", nil, "skill body text")
	if !strings.Contains(p, "my-skill") || !strings.Contains(p, "candidates") {
		t.Error("prompt missing skill name or candidates key")
	}
	if strings.Contains(p, "Known issues") {
		t.Error("no hints should mean no 'Known issues' section")
	}
	// with hints — covers the adviceHints branch
	p2 := improveCandidatesPrompt("my-skill", "current desc", []string{"add WHEN clause"}, "skill body text")
	if !strings.Contains(p2, "add WHEN clause") || !strings.Contains(p2, "Known issues") {
		t.Error("prompt missing advice hint or Known issues section")
	}
}
