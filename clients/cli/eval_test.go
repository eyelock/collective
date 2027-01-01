package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain lets a test run the CLI as a process, to see its exit code.
func TestMain(m *testing.M) {
	if os.Getenv("COLLECTIVE_CLI_TEST_MAIN") == "1" {
		evalPollEvery = time.Millisecond
		main()
		os.Exit(0)
	}
	_ = os.Unsetenv("COLLECTIVE_TOKEN")
	os.Exit(m.Run())
}

// fakeEvals is the gateway's eval routes, for a skill or an agent.
type fakeEvals struct {
	mu       sync.Mutex
	requests []string
	starts   []map[string]any
	auth     []string

	startStatus int
	startBody   string
	// reads are the answers to reading the run, in turn; the last repeats.
	reads []string
}

const (
	estimateBody = `{"amount_usd":0.5,"payer":"member","cases":2,"estimate_code":"abc","answer_model":{"vendor":"v","model":"m"},"grading_model":{"vendor":"v","model":"j"},"key_source":"own"}`
	passedRun    = `{"run_id":"r1","status":"passed","cost":{"status":"final","actual_usd":0.25}}`
	failedRun    = `{"run_id":"r1","status":"failed","cases":[{"case_id":1},{"case_id":2,"reason":"missed the date"}],"cost":{"status":"final","actual_usd":0.25}}`
	runningRun   = `{"run_id":"r1","status":"running"}`
)

func newFakeEvals(t *testing.T, reads ...string) (*fakeEvals, string) {
	t.Helper()
	f := &fakeEvals{startStatus: http.StatusAccepted, startBody: `{"run_id":"r1","status":"queued"}`, reads: reads}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		switch {
		case strings.HasSuffix(r.URL.Path, "/estimate"):
			_, _ = io.WriteString(w, estimateBody)
		case r.Method == http.MethodPost:
			var sent map[string]any
			_ = json.NewDecoder(r.Body).Decode(&sent)
			f.starts = append(f.starts, sent)
			w.WriteHeader(f.startStatus)
			_, _ = io.WriteString(w, f.startBody)
		case strings.HasSuffix(r.URL.Path, "/runs"):
			_, _ = io.WriteString(w, `[{"run_id":"r1","kind":"silver","status":"passed","created_at":"2027-01-01","token_name":"ci","cost":{"status":"pending"}}]`)
		case len(f.reads) == 0:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"run not found"}`)
		default:
			body := f.reads[0]
			if len(f.reads) > 1 {
				f.reads = f.reads[1:]
			}
			if body == "503" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, body)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// runCLI runs the CLI as a process with no terminal, signed in with token.
func runCLI(t *testing.T, gateway, token string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "COLLECTIVE_CLI_TEST_MAIN=1", "GATEWAY_URL="+gateway,
		"COLLECTIVE_TOKEN="+token, "COLLECTIVE_CONFIG_DIR="+t.TempDir())
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), out.String(), errOut.String()
	}
	if err != nil {
		t.Fatalf("run CLI: %v", err)
	}
	return 0, out.String(), errOut.String()
}

func wants(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("output has no %q:\n%s", p, got)
		}
	}
}

func TestEvalRunExitCodes(t *testing.T) {
	run := []string{"eval", "run", "-skill", "s1", "-max-cost", "1"}
	t.Run("0 passed", func(t *testing.T) {
		f, url := newFakeEvals(t, runningRun, "503", passedRun)
		code, out, errOut := runCLI(t, url, "cpt_x", run...)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		wants(t, out, "Estimate: $0.5 (cases: 2)", "Answers: v/m (key: own)", "Grading: v/j",
			"Billed to: you", "Run r1 started", "Run r1: passed", "Actual cost: $0.25")
		if len(f.starts) != 1 || f.starts[0]["max_cost_usd"] != 1.0 || f.starts[0]["tier"] != "silver" || f.starts[0]["estimate_code"] != "abc" {
			t.Errorf("start requests = %v", f.starts)
		}
		if f.auth[0] != "Bearer cpt_x" {
			t.Errorf("Authorization = %q", f.auth[0])
		}
		wants(t, strings.Join(f.requests, "\n"), "GET /v1/skills/s1/evals/estimate?tier=silver", "POST /v1/skills/s1/evals/runs")
	})
	t.Run("1 refused", func(t *testing.T) {
		f, url := newFakeEvals(t)
		f.startStatus, f.startBody = http.StatusConflict, `{"error":"the estimate is over the maximum"}`
		code, _, errOut := runCLI(t, url, "cpt_x", run...)
		if code != 1 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		wants(t, errOut, "over the maximum")
	})
	t.Run("1 ended in error", func(t *testing.T) {
		_, url := newFakeEvals(t, `{"run_id":"r1","status":"error","reason":"no answer"}`)
		code, out, _ := runCLI(t, url, "cpt_x", run...)
		if code != 1 {
			t.Fatalf("exit %d", code)
		}
		wants(t, out, "no answer", "Actual cost: not recorded")
	})
	t.Run("1 no connection", func(t *testing.T) {
		if code, _, _ := runCLI(t, "http://127.0.0.1:1", "cpt_x", run...); code != 1 {
			t.Fatalf("exit %d", code)
		}
	})
	t.Run("1 bronze wait ended before the answer", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				_, _ = io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
				return
			}
			_, _ = io.WriteString(w, estimateBody)
		}))
		t.Cleanup(srv.Close)
		code, _, errOut := runCLI(t, srv.URL, "cpt_x", append(run, "-tier", "bronze", "-timeout", "200ms")...)
		if code != 1 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		wants(t, errOut, "the bronze run, which cancels it")
	})
	t.Run("1 wait ended, start sent once", func(t *testing.T) {
		f, url := newFakeEvals(t, runningRun)
		code, out, errOut := runCLI(t, url, "cpt_x", append(run, "-timeout", "50ms")...)
		if code != 1 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		wants(t, out, "Run r1 started")
		wants(t, errOut, "run r1, and the run continues")
		if len(f.starts) != 1 {
			t.Errorf("start requests = %d, want 1", len(f.starts))
		}
	})
	t.Run("1 failed start is not repeated", func(t *testing.T) {
		f, url := newFakeEvals(t)
		f.startStatus, f.startBody = http.StatusBadGateway, ``
		code, _, errOut := runCLI(t, url, "cpt_x", run...)
		if code != 1 || len(f.starts) != 1 {
			t.Fatalf("exit %d, %d starts: %s", code, len(f.starts), errOut)
		}
		wants(t, errOut, "may have started")
	})
	t.Run("3 ran and failed", func(t *testing.T) {
		_, url := newFakeEvals(t, failedRun)
		code, out, errOut := runCLI(t, url, "cpt_x", run...)
		if code != 3 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		wants(t, out, "case 2 failed: missed the date", "Actual cost: $0.25")
		if strings.Contains(out, "case 1") {
			t.Errorf("a passing case is listed:\n%s", out)
		}
	})
}

func TestEvalWrongUsageExits2AndStartsNothing(t *testing.T) {
	f, url := newFakeEvals(t)
	for _, args := range [][]string{
		{"eval"},
		{"eval", "stop"},
		{"eval", "run"},
		{"eval", "run", "-skill", "s1", "-agent", "a1", "-max-cost", "1"},
		{"eval", "run", "-skill", "s1", "-max-cost", ""},
		{"eval", "run", "-skill", "s1", "-max-cost", "-1"},
		{"eval", "run", "-skill", "s1", "-max-cost", "NaN"},
		{"eval", "run", "-skill", "s1", "-max-cost", "1", "-tier", "gold"},
		{"eval", "run", "-skill", "s1", "-max-cost", "1", "-tier", "bronze", "-ignore-hints"},
		{"eval", "run", "-agent", "a1", "-max-cost", "1", "-tier", "silver"},
		{"eval", "run", "-skill", "s1", "-max-cost", "1", "-timeout", "0s"},
		{"eval", "run", "-skill", "s1", "-nope"},
		{"eval", "show", "-skill", "s1"},
	} {
		if code, _, errOut := runCLI(t, url, "a.b.c", args...); code != 2 {
			t.Errorf("%v: exit %d, want 2: %s", args, code, errOut)
		}
	}
	// With no terminal and no -max-cost, and with an evals token and none.
	for _, token := range []string{"a.b.c", "cpt_x"} {
		code, _, errOut := runCLI(t, url, token, "eval", "run", "-skill", "s1")
		if code != 2 {
			t.Errorf("no -max-cost: exit %d, want 2", code)
		}
		wants(t, errOut, "nothing was started")
	}
	if len(f.requests) != 0 {
		t.Errorf("requests = %v, want none", f.requests)
	}
}

func TestEvalHelpSaysWhatTheMaximumIs(t *testing.T) {
	for _, args := range [][]string{{"eval", "help"}, {"eval", "run", "-h"}} {
		code, _, errOut := runCLI(t, "", "", args...)
		if code != 0 {
			t.Errorf("%v: exit %d", args, code)
		}
		wants(t, errOut, "compared with the\nestimate only")
	}
}

func TestEvalAtATerminalAsks(t *testing.T) {
	oldTerminal, oldStdin, oldEvery := stdinIsTerminal, evalStdin, evalPollEvery
	t.Cleanup(func() { stdinIsTerminal, evalStdin, evalPollEvery = oldTerminal, oldStdin, oldEvery })
	stdinIsTerminal, evalPollEvery = func() bool { return true }, time.Millisecond
	t.Setenv("COLLECTIVE_TOKEN", "a.b.c")
	for answer, starts := range map[string]int{"y\n": 1, "YES\n": 1, "n\n": 0, "\n": 0, "": 0} {
		f, url := newFakeEvals(t, passedRun)
		t.Setenv("GATEWAY_URL", url)
		evalStdin = strings.NewReader(answer)
		err := cmdEval([]string{"run", "-agent", "a1"})
		if (err == nil) != (starts == 1) || len(f.starts) != starts {
			t.Errorf("answer %q: err %v, %d starts, want %d", answer, err, len(f.starts), starts)
		}
		if starts == 1 {
			if _, ok := f.starts[0]["max_cost_usd"]; ok {
				t.Errorf("sent a maximum nobody stated: %v", f.starts[0])
			}
			if _, ok := f.starts[0]["tier"]; ok {
				t.Errorf("sent a tier for an agent: %v", f.starts[0])
			}
		}
	}
}

func TestEvalHints(t *testing.T) {
	f, url := newFakeEvals(t, passedRun)
	f.startStatus, f.startBody = http.StatusBadRequest, `{"preflight_hints":["say when to use it"]}`
	code, _, errOut := runCLI(t, url, "cpt_x", "eval", "run", "-skill", "s1", "-max-cost", "1")
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	wants(t, errOut, "say when to use it", "-ignore-hints")

	f, url = newFakeEvals(t, passedRun)
	if code, _, errOut := runCLI(t, url, "cpt_x", "eval", "run", "-skill", "s1", "-max-cost", "1", "-ignore-hints"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	wants(t, strings.Join(f.requests, "\n"), "POST /v1/skills/s1/evals/runs?bypass=1")
}

func TestEvalBronze(t *testing.T) {
	args := []string{"eval", "run", "-skill", "s1", "-tier", "bronze", "-max-cost", "1"}
	f, url := newFakeEvals(t, `{"run_id":"e1","status":"failed","reason":"spec"}`)
	f.startStatus, f.startBody = http.StatusOK, `{"status":"failed","detail":"spec","eval_id":"e1"}`
	code, out, errOut := runCLI(t, url, "cpt_x", args...)
	if code != 3 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	wants(t, out, "Run e1: failed", "spec")

	// No stored record: the answer is all there is.
	f, url = newFakeEvals(t)
	f.startStatus, f.startBody = http.StatusOK, `{"status":"passed"}`
	if code, out, errOut = runCLI(t, url, "cpt_x", args...); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	wants(t, out, "passed")

	// The key refusal says why in "detail".
	f, url = newFakeEvals(t)
	f.startStatus, f.startBody = http.StatusConflict, `{"status":"error","detail":"no key"}`
	code, _, errOut = runCLI(t, url, "cpt_x", args...)
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	wants(t, errOut, "no key")
}

func TestEvalJSONListAndShow(t *testing.T) {
	_, url := newFakeEvals(t, failedRun)
	code, out, errOut := runCLI(t, url, "cpt_x", "eval", "run", "-skill", "s1", "-max-cost", "1", "-json")
	if code != 3 || strings.TrimSpace(out) != failedRun {
		t.Errorf("run -json: exit %d, stdout %q", code, out)
	}
	wants(t, errOut, "Estimate:", "Run r1 started")

	if code, out, _ = runCLI(t, url, "cpt_x", "eval", "show", "-agent", "a1", "r1"); code != 3 {
		t.Errorf("show: exit %d", code)
	}
	wants(t, out, "case 2 failed")

	if code, out, _ = runCLI(t, url, "cpt_x", "eval", "list", "-agent", "a1"); code != 0 {
		t.Errorf("list: exit %d", code)
	}
	wants(t, out, "r1  2027-01-01  passed  silver  cost not yet recorded  token ci")

	if code, out, _ = runCLI(t, url, "cpt_x", "eval", "list", "-skill", "s1", "-json"); code != 0 || !strings.HasPrefix(out, "[") {
		t.Errorf("list -json: exit %d, %q", code, out)
	}
}

func TestEvalWaitsForTheCost(t *testing.T) {
	pending := `{"run_id":"r1","status":"passed","cost":{"status":"pending"}}`
	_, url := newFakeEvals(t, pending, pending, passedRun)
	code, out, _ := runCLI(t, url, "cpt_x", "eval", "run", "-skill", "s1", "-max-cost", "1")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	wants(t, out, "Actual cost: $0.25")
}

func TestCollectiveTokenWinsAndEvalsTokenOpensNothingElse(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken("saved"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COLLECTIVE_TOKEN", " a.b.c\n")
	if got, err := loadToken(); err != nil || got != "a.b.c" {
		t.Errorf("loadToken = %q, %v", got, err)
	}
	t.Setenv("COLLECTIVE_TOKEN", "")
	if got, err := loadToken(); err != nil || got != "saved" {
		t.Errorf("loadToken = %q, %v", got, err)
	}
	f, url := newFakeEvals(t)
	for _, args := range [][]string{{"whoami"}, {"inbox"}, {"workspace", "token", "list"}} {
		code, _, errOut := runCLI(t, url, "cpt_x", args...)
		if code != 1 {
			t.Errorf("%v: exit %d", args, code)
		}
		wants(t, errOut, "an evals token can only run evals")
	}
	if len(f.requests) != 0 {
		t.Errorf("requests = %v, want none", f.requests)
	}
}
