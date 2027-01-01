// cmd_interact.go — individual command implementations for the collective CLI.
//
// Covers: login, whoami, discover, gaps, suggestions, interact,
// notifications, mark-seen, ask, inbox, question, answer,
// usage, analytics, recognition.
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

func cmdLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	user := fs.String("user", "kai", "Keycloak username")
	password := fs.String("password", "dev", "Keycloak password (Phase 1 dev)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	form := url.Values{}
	form.Set("grant_type", "password")
	form.Set("client_id", clientID())
	form.Set("username", *user)
	form.Set("password", *password)

	resp, err := http.PostForm(
		fmt.Sprintf("%s/realms/%s/protocol/openid-connect/token", keycloakURL(), realm()),
		form,
	)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("keycloak %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return err
	}
	if err := saveToken(out.AccessToken); err != nil {
		return err
	}
	fmt.Printf("logged in as %s (token cached at %s, expires in %ds)\n", *user, tokenPath(), out.ExpiresIn)
	return nil
}

func cmdWhoami() error {
	token, err := loadToken()
	if err != nil {
		return err
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return fmt.Errorf("malformed token")
	}
	payloadB, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return err
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadB, &claims); err != nil {
		return err
	}
	for _, k := range []string{"preferred_username", "partner_id", "partner_role", "collective_id", "iss", "aud", "exp"} {
		if v, ok := claims[k]; ok {
			fmt.Printf("%-20s %v\n", k+":", v)
		}
	}
	return nil
}

func cmdDiscover(args []string) error {
	fs := flag.NewFlagSet("discover", flag.ContinueOnError)
	q := fs.String("q", "", "search term")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	u := conciergeURL() + "/v1/concierge/discover"
	if *q != "" {
		u += "?q=" + url.QueryEscape(*q)
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdGaps(args []string) error {
	fs := flag.NewFlagSet("gaps", flag.ContinueOnError)
	since := fs.String("since", "", "only count signals on/after this date (YYYY-MM-DD)")
	limit := fs.Int("limit", 20, "max gaps to return")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *since != "" {
		q.Set("since", *since)
	}
	if *limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", *limit))
	}
	u := conciergeURL() + "/v1/gaps"
	if enc := q.Encode(); enc != "" {
		u += "?" + enc
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdSuggestions(args []string) error {
	fs := flag.NewFlagSet("suggestions", flag.ContinueOnError)
	min := fs.Int("min", 0, "only patterns seen at least this many times (0 = server default)")
	limit := fs.Int("limit", 0, "max suggestions to return (0 = server default)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *min > 0 {
		q.Set("min", fmt.Sprintf("%d", *min))
	}
	if *limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", *limit))
	}
	u := conciergeURL() + "/v1/suggestions"
	if enc := q.Encode(); enc != "" {
		u += "?" + enc
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdInteract(args []string) error {
	fs := flag.NewFlagSet("interact", flag.ContinueOnError)
	payload := fs.String("payload", "{}", "JSON payload for the agent")
	engagement := fs.String("engagement", "assistant", "engagement level: probe|assistant|question|consultancy")
	pos, err := parseArgs(fs, args, 1, 1, "usage: collective interact <agent_id> [-payload '{…}'] [-engagement <level>]")
	if err != nil {
		return err
	}
	agentID := pos[0]
	token, err := loadToken()
	if err != nil {
		return err
	}
	var pj json.RawMessage
	if err := json.Unmarshal([]byte(*payload), &pj); err != nil {
		return fmt.Errorf("invalid -payload JSON: %w", err)
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id":         agentID,
		"engagement_level": *engagement,
		"payload":          pj,
	})
	req, _ := http.NewRequest("POST", conciergeURL()+"/v1/concierge/broker", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

func cmdNotifications(args []string) error {
	fs := flag.NewFlagSet("notifications", flag.ContinueOnError)
	includeSeen := fs.Bool("include-seen", false, "include already-seen notifications")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	u := conciergeURL() + "/v1/notifications"
	if *includeSeen {
		u += "?include_seen=true"
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdMarkSeen(args []string) error {
	fs := flag.NewFlagSet("mark-seen", flag.ContinueOnError)
	all := fs.Bool("all", false, "mark every unseen notification at once")
	const usage = "usage: collective mark-seen <notification_id>  (or -all)"
	rest, err := parseArgs(fs, args, 0, 1, usage)
	if err != nil {
		return err
	}
	if *all == (len(rest) == 1) {
		return fmt.Errorf("%s", usage)
	}
	token, err := loadToken()
	if err != nil {
		return err
	}

	var u, method string
	if *all {
		u = conciergeURL() + "/v1/notifications/seen"
		method = "PUT"
	} else {
		u = conciergeURL() + "/v1/notifications/" + url.PathEscape(rest[0]) + "/seen"
		method = "POST"
	}
	req, _ := http.NewRequest(method, u, bytes.NewReader([]byte("{}")))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

func cmdAsk(args []string) error {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	text := fs.String("text", "", "the question text (required)")
	pos, err := parseArgs(fs, args, 1, 1, "usage: collective ask <agent_id> -text \"the question\"")
	if err != nil {
		return err
	}
	agentID := pos[0]
	if *text == "" {
		return fmt.Errorf("-text is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id":         agentID,
		"engagement_level": "question",
		"payload":          map[string]string{"question": *text},
	})
	req, _ := http.NewRequest("POST", conciergeURL()+"/v1/concierge/broker", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

func cmdInbox() error {
	token, err := loadToken()
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", conciergeURL()+"/v1/inbox", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdReadQuestion(args []string) error {
	args, err := plainArgs("question", args, 1, 1, "usage: collective question <question_id>")
	if err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", conciergeURL()+"/v1/questions/"+url.PathEscape(args[0]), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdAnswer(args []string) error {
	fs := flag.NewFlagSet("answer", flag.ContinueOnError)
	text := fs.String("text", "", "the answer text (required)")
	pos, err := parseArgs(fs, args, 1, 1, "usage: collective answer <question_id> -text \"the answer\"")
	if err != nil {
		return err
	}
	questionID := pos[0]
	if *text == "" {
		return fmt.Errorf("-text is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"answer": *text})
	req, _ := http.NewRequest("POST", conciergeURL()+"/v1/questions/"+url.PathEscape(questionID)+"/answers", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

func cmdUsage(args []string) error {
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	partner := fs.String("partner", "", "partner UUID")
	agent := fs.String("agent", "", "agent UUID")
	since := fs.String("since", "", "YYYY-MM-DD")
	status := fs.String("status", "", "exact status filter")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *partner != "" {
		q.Set("partner", *partner)
	}
	if *agent != "" {
		q.Set("agent", *agent)
	}
	if *since != "" {
		q.Set("since", *since)
	}
	if *status != "" {
		q.Set("status", *status)
	}
	u := meterURL() + "/v1/usage"
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

// cmdAnalytics queries the meter's per-agent interaction analytics (FR73).
func cmdAnalytics(args []string) error {
	fs := flag.NewFlagSet("analytics", flag.ContinueOnError)
	since := fs.String("since", "", "YYYY-MM-DD lower bound on period_day")
	to := fs.String("to", "", "YYYY-MM-DD upper bound on period_day")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *since != "" {
		q.Set("since", *since)
	}
	if *to != "" {
		q.Set("to", *to)
	}
	u := meterURL() + "/v1/analytics/agents"
	if enc := q.Encode(); enc != "" {
		u += "?" + enc
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

// cmdRecognition prints the caller's recognition signals (FR52).
func cmdRecognition(args []string) error {
	fs := flag.NewFlagSet("recognition", flag.ContinueOnError)
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", conciergeURL()+"/v1/me/recognition", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

// doAndPrint fires an HTTP request and pretty-prints the JSON response.
func doAndPrint(req *http.Request) error {
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, body, "", "  "); err != nil {
		_, _ = os.Stdout.Write(body)
	} else {
		_, _ = os.Stdout.Write(pretty.Bytes())
	}
	fmt.Println()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
