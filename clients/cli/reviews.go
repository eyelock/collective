// Wave 1 C3 — Review engagement-level verbs + consultancy intent.
//
//	collective review start <agent_id> -topic "..." -text "..."
//	collective review reply <thread_id> -text "..."
//	collective review show <thread_id>
//	collective review list [-status open|resolved|expired]
//	collective review resolve <thread_id>
//
//	collective consultancy-intent submit [-agent <uuid>] -use-case "..." [-value "..."]
//
// These call the gateway directly with the cached JWT (collective_id is on
// the JWT; the gateway extracts it via the existing middleware).
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const defaultGateway = "http://localhost:7100"

func gatewayURL() string {
	return strings.TrimRight(env("GATEWAY_URL", defaultGateway), "/")
}

// gwCall makes an authenticated request against the gateway using the cached
// JWT. The gateway extracts caller + collective from the bearer.
func gwCall(method, path string, body any) ([]byte, int, error) {
	token, err := loadToken()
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
	req, err := http.NewRequest(method, gatewayURL()+path, reqBody)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)
	return respBody, resp.StatusCode, nil
}

// cmdReview is the sub-dispatcher for `collective review <verb>`.
func cmdReview(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("review: missing subcommand (start|reply|show|list|resolve)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "start":
		return cmdReviewStart(rest)
	case "reply":
		return cmdReviewReply(rest)
	case "show":
		return cmdReviewShow(rest)
	case "list":
		return cmdReviewList(rest)
	case "resolve":
		return cmdReviewResolve(rest)
	default:
		return fmt.Errorf("review: unknown subcommand %q", sub)
	}
}

func cmdReviewStart(args []string) error {
	fs := flag.NewFlagSet("review start", flag.ContinueOnError)
	agentID := fs.String("agent", "", "agent UUID to open the review on")
	topic := fs.String("topic", "", "short topic (≤ 200 chars)")
	text := fs.String("text", "", "opening turn body")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *agentID == "" || *topic == "" || *text == "" {
		return fmt.Errorf("review start -agent <id> -topic \"...\" -text \"...\"")
	}
	body, status, err := gwCall(http.MethodPost, "/v1/interactions", map[string]any{
		"agent_id":         *agentID,
		"engagement_level": "review",
		"payload":          map[string]any{"topic": *topic, "text": *text},
	})
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdReviewReply(args []string) error {
	fs := flag.NewFlagSet("review reply", flag.ContinueOnError)
	threadID := fs.String("thread", "", "review thread UUID")
	text := fs.String("text", "", "turn body")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *threadID == "" || *text == "" {
		return fmt.Errorf("review reply -thread <id> -text \"...\"")
	}
	// Need to fetch the thread to get the agent_id, since /v1/interactions
	// requires agent_id and we don't make users type UUIDs twice.
	thread, status, err := gwCall(http.MethodGet, "/v1/reviews/"+url.PathEscape(*threadID), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return printOrFail(thread, status)
	}
	var t struct {
		AgentID string `json:"agent_id"`
	}
	if err := json.Unmarshal(thread, &t); err != nil {
		return err
	}
	body, status, err := gwCall(http.MethodPost, "/v1/interactions", map[string]any{
		"agent_id":         t.AgentID,
		"engagement_level": "review",
		"payload":          map[string]any{"thread_id": *threadID, "text": *text},
	})
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdReviewShow(args []string) error {
	args, err := plainArgs("review show", args, 1, 1, "review show <thread_id>")
	if err != nil {
		return err
	}
	body, status, err := gwCall(http.MethodGet, "/v1/reviews/"+url.PathEscape(args[0]), nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdReviewList(args []string) error {
	fs := flag.NewFlagSet("review list", flag.ContinueOnError)
	status := fs.String("status", "", "filter by status: open|resolved|expired")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	path := "/v1/reviews"
	if *status != "" {
		path += "?status=" + url.QueryEscape(*status)
	}
	body, code, err := gwCall(http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, code)
}

func cmdReviewResolve(args []string) error {
	args, err := plainArgs("review resolve", args, 1, 1, "review resolve <thread_id>")
	if err != nil {
		return err
	}
	body, status, err := gwCall(http.MethodPost, "/v1/reviews/"+url.PathEscape(args[0])+"/resolve", nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

// cmdConsultancyIntent — `collective consultancy-intent submit -use-case ... [-agent ...] [-value ...]`
func cmdConsultancyIntent(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("consultancy-intent: missing subcommand (submit)")
	}
	sub, rest := args[0], args[1:]
	if sub != "submit" {
		return fmt.Errorf("consultancy-intent: unknown subcommand %q (expected 'submit')", sub)
	}
	fs := flag.NewFlagSet("consultancy-intent submit", flag.ContinueOnError)
	agent := fs.String("agent", "", "agent UUID (optional)")
	useCase := fs.String("use-case", "", "what would you want consultancy for? (required)")
	value := fs.String("value", "", "what would success look like? (optional)")
	if _, err := parseArgs(fs, rest, 0, 0, ""); err != nil {
		return err
	}
	if *useCase == "" {
		return fmt.Errorf("consultancy-intent submit: -use-case is required")
	}
	body := map[string]any{"use_case": *useCase}
	if *agent != "" {
		body["agent_id"] = *agent
	}
	if *value != "" {
		body["expected_value"] = *value
	}
	resp, status, err := gwCall(http.MethodPost, "/v1/consultancies", body)
	if err != nil {
		return err
	}
	return printOrFail(resp, status)
}

// Suppress unused-import warning when this file is the only consumer.
var _ = os.Args
