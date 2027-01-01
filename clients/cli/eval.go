// Eval runs from a script or a terminal (ADR-0198).
//
//	collective eval run  -skill <id> | -agent <id>  [-tier silver|bronze] [-max-cost <dollars>] [-timeout <duration>] [-ignore-hints] [-json]
//	collective eval list -skill <id> | -agent <id>  [-json]
//	collective eval show -skill <id> | -agent <id>  <run id>  [-json]
//
// The three call the gateway only, which is all an evals token may reach. A
// run costs money, so the start request is sent once and never repeated.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"
)

// The exit codes of the eval commands. 1 and 2 mean what they mean for every
// other command.
const (
	exitNotFinished = 1 // could not run or finish
	exitWrongUsage  = 2
	exitRunFailed   = 3 // ran and failed
)

const (
	defaultRunTimeout = 30 * time.Minute
	evalRequestLimit  = time.Minute
	// costReads is how often a finished run is read again while the ledger
	// has not recorded every call.
	costReads = 10
)

var (
	evalPollEvery = 3 * time.Second
	// stdinIsTerminal says whether a person can be asked. /dev/null is a
	// character device too, and is what a CI job often has.
	stdinIsTerminal = func() bool {
		in, err := os.Stdin.Stat()
		if err != nil || in.Mode()&os.ModeCharDevice == 0 {
			return false
		}
		null, err := os.Stat(os.DevNull)
		return err != nil || !os.SameFile(in, null)
	}
	evalStdin io.Reader = os.Stdin
)

// exitError is an error with its own exit code.
type exitError struct {
	code int
	err  error
}

func (e exitError) Error() string { return e.err.Error() }
func (e exitError) Unwrap() error { return e.err }

func wrongUsage(format string, a ...any) error {
	return exitError{exitWrongUsage, fmt.Errorf(format, a...)}
}

const evalUsage = `usage:
  collective eval run  -skill <id> | -agent <id> [-tier silver|bronze] [-max-cost <dollars>]
                       [-timeout <duration>] [-ignore-hints] [-json]
  collective eval list -skill <id> | -agent <id> [-json]
  collective eval show -skill <id> | -agent <id> <run id> [-json]

run prints the estimate and who pays, starts the run, waits and prints each
failed case. With -max-cost it does not ask; without it, it asks at a terminal,
and with no terminal it starts nothing. The maximum is compared with the
estimate only: it is not a spending limit, and a run that costs more than its
estimate is not stopped.
  -tier          for a skill only; silver by default
  -timeout       how long to wait; 30m by default. A silver or agent run
                 continues after it. A bronze run is cut off and cancelled when
                 it ends before the answer
  -ignore-hints  start a skill's silver run despite hints on its description

exit codes: 0 passed, 1 could not run or finish, 2 wrong usage, 3 ran and failed
`

// evalArgs is what the three verbs share: a skill or an agent, and -json.
type evalArgs struct {
	fs           *flag.FlagSet
	skill, agent *string
	asJSON       *bool
}

func newEvalArgs(verb string) evalArgs {
	fs := flag.NewFlagSet("eval "+verb, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return evalArgs{
		fs:     fs,
		skill:  fs.String("skill", "", "skill id"),
		agent:  fs.String("agent", "", "agent id"),
		asJSON: fs.Bool("json", false, "print the answer as JSON"),
	}
}

// parse reads the arguments and returns the positionals and the path of the
// evals of the skill or agent.
func (a evalArgs) parse(args []string, positionals int, usage string) ([]string, string, error) {
	pos, err := parseArgs(a.fs, args, positionals, positionals, usage)
	if err != nil {
		return nil, "", exitError{exitWrongUsage, err}
	}
	switch {
	case (*a.skill == "") == (*a.agent == ""):
		return nil, "", wrongUsage("give one of -skill <id> or -agent <id>")
	case *a.skill != "":
		return pos, "/v1/skills/" + url.PathEscape(*a.skill) + "/evals", nil
	}
	return pos, "/v1/agents/" + url.PathEscape(*a.agent) + "/evals", nil
}

func cmdEval(args []string) error {
	if len(args) == 0 {
		return wrongUsage("eval: missing subcommand (run|list|show)")
	}
	var err error
	switch args[0] {
	case "run":
		err = cmdEvalRun(args[1:])
	case "list":
		err = cmdEvalList(args[1:])
	case "show":
		err = cmdEvalShow(args[1:])
	case "help", "-h", "--help":
		err = flag.ErrHelp
	default:
		return wrongUsage("eval: unknown subcommand %q (run|list|show)", args[0])
	}
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(os.Stderr, evalUsage)
		return nil
	}
	return err
}

// ---- requests -------------------------------------------------------------

// evalClient follows no redirect: a 307 would send a start request twice.
var evalClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

// evalCall sends one request, once.
func evalCall(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	token, err := bearerToken()
	if err != nil {
		return nil, 0, err
	}
	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reqBody = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, gatewayURL()+path, reqBody)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := evalClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	return answer, resp.StatusCode, err
}

// evalRead is a GET that must answer 200, decoded into out.
func evalRead(path string, out any) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), evalRequestLimit)
	defer cancel()
	body, status, err := evalCall(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, refusal(body, status)
	}
	return body, json.Unmarshal(body, out)
}

// refusal is what the gateway said, from whichever field says it.
func refusal(body []byte, status int) error {
	var r struct {
		Error  string `json:"error"`
		Reason string `json:"reason"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(body, &r)
	for _, why := range []string{r.Error, r.Reason, r.Detail, strings.TrimSpace(string(body))} {
		if why != "" {
			return fmt.Errorf("%s (HTTP %d)", why, status)
		}
	}
	return fmt.Errorf("HTTP %d", status)
}

// ---- answers --------------------------------------------------------------

type evalModel struct {
	Vendor string `json:"vendor"`
	Model  string `json:"model"`
}

func (m evalModel) String() string { return m.Vendor + "/" + m.Model }

type evalPart struct {
	Model     *evalModel `json:"model"`
	KeySource string     `json:"key_source"`
}

// evalEstimate reads both shapes: a skill's and an agent's.
type evalEstimate struct {
	AmountUSD *float64 `json:"amount_usd"`
	Payer     string   `json:"payer"`
	Cases     int      `json:"cases"`
	Code      string   `json:"estimate_code"`
	// A skill's.
	AnswerModel  *evalModel `json:"answer_model"`
	GradingModel *evalModel `json:"grading_model"`
	KeySource    string     `json:"key_source"`
	// An agent's.
	Answers *evalPart `json:"answers"`
	Grading *evalPart `json:"grading"`
}

func (e evalEstimate) print(w io.Writer) {
	amount := "not known"
	if e.AmountUSD != nil {
		amount = usd(*e.AmountUSD)
	}
	_, _ = fmt.Fprintf(w, "Estimate: %s (cases: %d)\n", amount, e.Cases)
	line := func(what string, m *evalModel, none, key string) {
		name := none
		if m != nil {
			name = m.String()
		}
		if key != "" {
			name += " (key: " + key + ")"
		}
		_, _ = fmt.Fprintf(w, "%s: %s\n", what, name)
	}
	if e.Answers != nil {
		line("Answers", e.Answers.Model, "the agent's own runtime", e.Answers.KeySource)
		if e.Grading != nil {
			line("Grading", e.Grading.Model, "not known", e.Grading.KeySource)
		}
	} else {
		line("Answers", e.AnswerModel, "not known", e.KeySource)
		if e.GradingModel != nil {
			line("Grading", e.GradingModel, "not known", e.KeySource)
		}
	}
	payer := e.Payer
	switch payer {
	case "member":
		payer = "you"
	case "collective":
		payer = "the collective"
	}
	_, _ = fmt.Fprintf(w, "Billed to: %s\n", payer)
}

type evalCost struct {
	Status     string   `json:"status"`
	ActualUSD  *float64 `json:"actual_usd"`
	GradingUSD *float64 `json:"grading_usd"`
}

func (c *evalCost) String() string {
	switch {
	case c == nil:
		return "not recorded"
	case c.ActualUSD != nil:
		return usd(*c.ActualUSD)
	case c.Status == "pending":
		return "not yet recorded"
	case c.Status == "no_price_set":
		return "not known: a model has no price"
	case c.GradingUSD != nil:
		return "not known (grading: " + usd(*c.GradingUSD) + ")"
	}
	return "not known"
}

func usd(v float64) string {
	return "$" + strconv.FormatFloat(math.Round(v*1e6)/1e6, 'f', -1, 64)
}

type evalCaseResult struct {
	CaseID int    `json:"case_id"`
	Reason string `json:"reason"`
}

// evalRun is one run, of a skill or an agent, in the list and on its own.
type evalRun struct {
	RunID     string           `json:"run_id"`
	Kind      string           `json:"kind"`
	Status    string           `json:"status"`
	Reason    string           `json:"reason"`
	CreatedAt string           `json:"created_at"`
	TokenName string           `json:"token_name"`
	Cost      *evalCost        `json:"cost"`
	Cases     []evalCaseResult `json:"cases"`
}

func (r evalRun) finished() bool {
	return r.Status == "passed" || r.Status == "failed" || r.Status == "error"
}

func (r evalRun) print(w io.Writer) {
	_, _ = fmt.Fprintf(w, "Run %s: %s\n", r.RunID, r.Status)
	if r.Reason != "" {
		_, _ = fmt.Fprintf(w, "  %s\n", r.Reason)
	}
	// Only a case that failed carries a reason.
	for _, c := range r.Cases {
		if c.Reason != "" {
			_, _ = fmt.Fprintf(w, "  case %d failed: %s\n", c.CaseID, c.Reason)
		}
	}
	if r.TokenName != "" {
		_, _ = fmt.Fprintf(w, "Started with the token %s\n", r.TokenName)
	}
	if r.finished() {
		_, _ = fmt.Fprintf(w, "Actual cost: %s\n", r.Cost)
	}
}

// outcome is the exit code a run's state asks for.
func (r evalRun) outcome() error {
	switch r.Status {
	case "passed":
		return nil
	case "failed":
		return exitError{exitRunFailed, fmt.Errorf("the run failed")}
	case "error":
		return exitError{exitNotFinished, fmt.Errorf("the run ended in error")}
	}
	return exitError{exitNotFinished, fmt.Errorf("the run has not finished")}
}

// ---- run ------------------------------------------------------------------

func cmdEvalRun(args []string) error {
	a := newEvalArgs("run")
	tier := a.fs.String("tier", "silver", "silver or bronze (skill only)")
	maxCost := a.fs.String("max-cost", "", "refuse a run whose estimate is higher (compared with the estimate only)")
	timeout := a.fs.Duration("timeout", defaultRunTimeout, "how long to wait for the run")
	ignoreHints := a.fs.Bool("ignore-hints", false, "start despite hints on the description")
	_, base, err := a.parse(args, 0, "usage: collective eval run -skill <id> | -agent <id> [-max-cost <dollars>]")
	if err != nil {
		return err
	}
	given := map[string]bool{}
	a.fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch {
	case *a.agent != "" && (given["tier"] || given["ignore-hints"]):
		return wrongUsage("-tier and -ignore-hints are for a skill only")
	case *tier != "silver" && *tier != "bronze":
		return wrongUsage("-tier is silver or bronze")
	case *tier == "bronze" && *ignoreHints:
		return wrongUsage("-ignore-hints is for a silver run only")
	case *timeout <= 0:
		return wrongUsage("-timeout must be more than 0")
	}
	var maximum *float64
	if given["max-cost"] {
		v, err := strconv.ParseFloat(*maxCost, 64)
		if err != nil || !(v >= 0) || math.IsInf(v, 0) {
			return wrongUsage("-max-cost must be a number of dollars, 0 or more, not %q", *maxCost)
		}
		maximum = &v
	}
	token, err := bearerToken()
	if err != nil {
		return err
	}
	if maximum == nil {
		if isAccessToken(token) {
			return wrongUsage("-max-cost is required with an access token: nothing was started")
		}
		if !stdinIsTerminal() {
			return wrongUsage("-max-cost is required with no terminal to ask at: nothing was started")
		}
	}

	estimatePath := base + "/estimate"
	if *a.skill != "" {
		estimatePath += "?tier=" + *tier
	}
	var est evalEstimate
	if _, err := evalRead(estimatePath, &est); err != nil {
		return err
	}
	// With -json, stdout holds the run alone.
	out := io.Writer(os.Stdout)
	if *a.asJSON {
		out = os.Stderr
	}
	est.print(out)
	if maximum == nil {
		fmt.Fprint(os.Stderr, "Start the run? [y/N] ")
		line, _ := bufio.NewReader(evalStdin).ReadString('\n')
		if answer := strings.ToLower(strings.TrimSpace(line)); answer != "y" && answer != "yes" {
			return fmt.Errorf("nothing was started")
		}
	}

	start := map[string]any{"estimate_code": est.Code}
	if maximum != nil {
		start["max_cost_usd"] = *maximum
	}
	if *a.skill != "" {
		start["tier"] = *tier
	}
	startPath := base + "/runs"
	if *ignoreHints {
		startPath += "?bypass=1"
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	runPath := func(id string) string { return base + "/runs/" + url.PathEscape(id) }
	// A bronze run answers when it is done; the others answer with an id.
	body, status, err := evalCall(ctx, http.MethodPost, startPath, start)
	maybeStarted := "the run may have started: look with `collective eval list` before you run it again"
	bronze := *a.skill != "" && *tier == "bronze"
	// A bronze run lives only as long as its start request.
	if err != nil && bronze && ctx.Err() != nil {
		return fmt.Errorf("stopped waiting for the bronze run, which cancels it: look with `collective eval list` before you run it again: %w", err)
	}
	if err != nil {
		return fmt.Errorf("the start request got no answer, and %s: %w", maybeStarted, err)
	}
	if status >= http.StatusInternalServerError {
		return fmt.Errorf("%w; %s", refusal(body, status), maybeStarted)
	}
	var started struct {
		RunID  string   `json:"run_id"`
		EvalID string   `json:"eval_id"`
		Status string   `json:"status"`
		Detail string   `json:"detail"`
		Hints  []string `json:"preflight_hints"`
	}
	_ = json.Unmarshal(body, &started)
	if len(started.Hints) > 0 {
		for _, h := range started.Hints {
			fmt.Fprintf(os.Stderr, "hint: %s\n", h)
		}
		return fmt.Errorf("the run didn't start: the description has hints (-ignore-hints runs anyway)")
	}
	if status != http.StatusOK && status != http.StatusAccepted {
		return refusal(body, status)
	}

	id := started.RunID
	if bronze {
		id = started.EvalID
		// The run is over. Without a stored record, the answer is all there is.
		if id == "" {
			run := evalRun{Status: started.Status, Reason: started.Detail}
			if *a.asJSON {
				fmt.Println(string(body))
			} else {
				run.print(os.Stdout)
			}
			return run.outcome()
		}
	}
	if id == "" {
		return fmt.Errorf("the answer names no run, and %s", maybeStarted)
	}
	_, _ = fmt.Fprintf(out, "Run %s started\n", id)

	run, raw, err := waitForRun(ctx, runPath(id))
	if err != nil {
		if bronze {
			run = evalRun{RunID: id, Status: started.Status, Reason: started.Detail}
			if run.finished() {
				run.print(out)
				return run.outcome()
			}
		}
		if *a.asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"run_id": id})
		}
		return fmt.Errorf("stopped waiting for run %s, and the run continues: %w", id, err)
	}
	if *a.asJSON {
		fmt.Println(strings.TrimSpace(string(raw)))
	} else {
		run.print(os.Stdout)
	}
	return run.outcome()
}

// waitForRun reads a run until it has finished and its cost is recorded. It
// only reads, so a read that fails for a passing reason is tried again.
func waitForRun(ctx context.Context, path string) (evalRun, []byte, error) {
	var last error
	var done *evalRun
	var doneBody []byte
	reads := 0
	for {
		request, cancel := context.WithTimeout(ctx, evalRequestLimit)
		body, status, err := evalCall(request, http.MethodGet, path, nil)
		cancel()
		switch {
		case err != nil:
			// A read cut short by the end of the wait says nothing new.
			if ctx.Err() == nil {
				last = err
			}
		case status == http.StatusTooManyRequests || status >= http.StatusInternalServerError:
			last = refusal(body, status)
		case status != http.StatusOK:
			if done != nil {
				return *done, doneBody, nil
			}
			return evalRun{}, nil, refusal(body, status)
		default:
			var run evalRun
			if err := json.Unmarshal(body, &run); err != nil {
				last = err
				break
			}
			last = nil
			if run.finished() {
				done, doneBody = &run, body
				reads++
				if run.Cost == nil || run.Cost.Status != "pending" || reads >= costReads {
					return run, body, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			if done != nil {
				return *done, doneBody, nil
			}
			why := errors.New("-timeout ended")
			if errors.Is(ctx.Err(), context.Canceled) {
				why = errors.New("interrupted")
			}
			if last != nil {
				return evalRun{}, nil, fmt.Errorf("%w; the last read: %w", why, last)
			}
			return evalRun{}, nil, why
		case <-time.After(evalPollEvery):
		}
	}
}

// ---- list and show --------------------------------------------------------

func cmdEvalList(args []string) error {
	a := newEvalArgs("list")
	_, base, err := a.parse(args, 0, "usage: collective eval list -skill <id> | -agent <id>")
	if err != nil {
		return err
	}
	var runs []evalRun
	raw, err := evalRead(base+"/runs", &runs)
	if err != nil {
		return err
	}
	if *a.asJSON {
		fmt.Println(strings.TrimSpace(string(raw)))
		return nil
	}
	if len(runs) == 0 {
		fmt.Println("no runs")
		return nil
	}
	for _, r := range runs {
		line := []string{r.RunID, r.CreatedAt, r.Status}
		if r.Kind != "" {
			line = append(line, r.Kind)
		}
		if r.Cost != nil {
			line = append(line, "cost "+r.Cost.String())
		}
		if r.TokenName != "" {
			line = append(line, "token "+r.TokenName)
		}
		fmt.Println(strings.Join(line, "  "))
	}
	return nil
}

func cmdEvalShow(args []string) error {
	a := newEvalArgs("show")
	pos, base, err := a.parse(args, 1, "usage: collective eval show -skill <id> | -agent <id> <run id>")
	if err != nil {
		return err
	}
	var run evalRun
	raw, err := evalRead(base+"/runs/"+url.PathEscape(pos[0]), &run)
	if err != nil {
		return err
	}
	if *a.asJSON {
		fmt.Println(strings.TrimSpace(string(raw)))
	} else {
		run.print(os.Stdout)
	}
	return run.outcome()
}
