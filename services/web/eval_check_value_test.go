package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func saveEvals(t *testing.T, suite string) (string, *fakeCaller) {
	t.Helper()
	gw := newFake().on(http.MethodPut, "/v1/skills/sk-1/evals", http.StatusOK, `{"status":"saved","case_count":1}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/evals",
		url.Values{"evals": {suite}}.Encode(), map[string]string{"slug": "kai", "id": "sk-1"})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.handleSkillEvalsSave(rec, r)
	return rec.Body.String(), gw
}

func TestEvalsSaveNamesChecksWithoutAValue(t *testing.T) {
	body, gw := saveEvals(t, `{"evals":[
		{"id":1,"prompt":"a","checks":[{"type":"no_error"},{"type":"contains","claim":"ok"}]},
		{"id":4,"prompt":"b","checks":[{"type":"contains"},{"type":"exact_match","claim":"   "}]}]}`)
	for _, want := range []string{
		"Nothing was saved",
		"Case 2 (id 4), check 1: contains needs a value",
		"Case 2 (id 4), check 2: exact_match needs a value",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in: %s", want, body)
		}
	}
	if strings.Contains(body, "Case 1") {
		t.Errorf("complete case was reported: %s", body)
	}
	if len(gw.seen) != 0 {
		t.Errorf("nothing should be saved, got gateway calls: %v", gw.seen)
	}
}

// evalWizardHarness runs the editor page's eval script against a minimal DOM:
// it loads a suite, saves it, then edits the second assertion row, and prints
// what was submitted followed by what the editor holds afterwards.
const evalWizardHarness = `
const fs = require('fs');
const html = fs.readFileSync('templates/skill_editor.html', 'utf8');
const start = html.indexOf('// Eval wizard');
const script = html.slice(start, html.indexOf('</script>', start));
const els = {};
const el = () => ({ value: '', innerHTML: '', className: '', style: {}, appendChild() {} });
globalThis.window = globalThis;
globalThis.document = {
  getElementById: (id) => els[id] || (els[id] = el()),
  createElement: el,
  querySelectorAll: () => [],
  body: { addEventListener() {} },
};
const box = document.getElementById('evals-json-text');
box.value = process.env.SUITE;
eval(script);
evalSyncBeforeSave();
console.log(JSON.stringify(JSON.parse(box.value)));
evalSetAssertion(1, 'edited');
console.log(JSON.stringify(JSON.parse(box.value)));
`

func TestEvalWizardSubmitsChecksWithoutAValue(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is required to test the eval wizard script")
		}
		t.Skip("node not installed")
	}
	cmd := exec.Command(node, "-e", evalWizardHarness)
	cmd.Env = append(os.Environ(), `SUITE={"evals":[{"id":1,"prompt":"a","assertions":["","kept"],`+
		`"checks":[{"type":"contains"},{"type":"exact_match","claim":""},{"type":"contains","claim":" x "}]}]}`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected output: %s", out)
	}
	submitted, after := lines[0], lines[1]

	body, gw := saveEvals(t, submitted)
	for _, want := range []string{"check 1: contains needs a value", "check 2: exact_match needs a value"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in: %s\nsubmitted: %s", want, body, submitted)
		}
	}
	if len(gw.seen) != 0 {
		t.Errorf("nothing should be saved, got gateway calls: %v", gw.seen)
	}
	if !strings.Contains(submitted, `"assertions":["kept"]`) || !strings.Contains(submitted, `"claim":"x"`) {
		t.Errorf("blank assertions and padding should still be tidied: %s", submitted)
	}
	// The rows on screen still match the editor: row 2 is still row 2.
	if !strings.Contains(after, `"assertions":["","edited"]`) {
		t.Errorf("an edit after saving landed on the wrong row: %s", after)
	}
}
