// Phase 3 #2 — Consultancy engagement-level verbs (FR26 4th level + FR28,
// ADR-0044). The formal, compensated counterpart to `review`.
//
//	collective consultancy propose -agent <id> -client <uuid> -topic "..." -scope "..." \
//	                               [-amount 500] [-currency USD] [-note "..."] [-sla "..."] [-intent <uuid>]
//	collective consultancy accept  <engagement_id>     (client only)
//	collective consultancy decline <engagement_id>     (client only)
//	collective consultancy reply   <engagement_id> -text "..."
//	collective consultancy show    <engagement_id>
//	collective consultancy list    [-status proposed|accepted|declined|resolved|expired]
//	collective consultancy resolve <engagement_id>     (either participant)
//
// Propose + reply flow through POST /v1/interactions (engagement_level=consultancy);
// accept/decline/resolve/list/show hit the dedicated /v1/consultancies* endpoints.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
)

// cmdConsultancy is the sub-dispatcher for `collective consultancy <verb>`.
func cmdConsultancy(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("consultancy: missing subcommand (propose|accept|decline|reply|show|list|resolve)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "propose":
		return cmdConsultancyPropose(rest)
	case "accept":
		return cmdConsultancyAction(rest, "accept")
	case "decline":
		return cmdConsultancyAction(rest, "decline")
	case "resolve":
		return cmdConsultancyAction(rest, "resolve")
	case "reply":
		return cmdConsultancyReply(rest)
	case "show":
		return cmdConsultancyShow(rest)
	case "list":
		return cmdConsultancyList(rest)
	default:
		return fmt.Errorf("consultancy: unknown subcommand %q", sub)
	}
}

func cmdConsultancyPropose(args []string) error {
	fs := flag.NewFlagSet("consultancy propose", flag.ContinueOnError)
	agentID := fs.String("agent", "", "agent UUID you own to propose on")
	client := fs.String("client", "", "client Partner UUID to propose to")
	topic := fs.String("topic", "", "short topic (≤ 200 chars)")
	scope := fs.String("scope", "", "the proposed terms / scope of work")
	amount := fs.String("amount", "", "advisory compensation amount (e.g. 500.00)")
	currency := fs.String("currency", "", "compensation currency (default USD)")
	note := fs.String("note", "", "compensation note, e.g. \"per hour\" / \"fixed\"")
	sla := fs.String("sla", "", "declarative SLA note (human description)")
	slaWindow := fs.String("sla-window", "", "ENFORCED per-turn response window, e.g. 48h (ADR-0052)")
	intent := fs.String("intent", "", "originating consultancy_intent UUID (optional)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *agentID == "" || *client == "" || *topic == "" || *scope == "" {
		return fmt.Errorf("consultancy propose -agent <id> -client <uuid> -topic \"...\" -scope \"...\"")
	}
	payload := map[string]any{
		"client_partner": *client,
		"topic":          *topic,
		"scope":          *scope,
	}
	if *amount != "" {
		payload["compensation_amount"] = *amount
	}
	if *currency != "" {
		payload["compensation_currency"] = *currency
	}
	if *note != "" {
		payload["compensation_note"] = *note
	}
	if *sla != "" {
		payload["sla_note"] = *sla
	}
	if *slaWindow != "" {
		payload["sla_response_window"] = *slaWindow
	}
	if *intent != "" {
		payload["intent_id"] = *intent
	}
	body, status, err := gwCall(http.MethodPost, "/v1/interactions", map[string]any{
		"agent_id":         *agentID,
		"engagement_level": "consultancy",
		"payload":          payload,
	})
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

// cmdConsultancyAction handles accept|decline|resolve, which are
// POST /v1/consultancies/{id}/{verb} with no body.
func cmdConsultancyAction(args []string, verb string) error {
	args, err := plainArgs("consultancy "+verb, args, 1, 1, "consultancy "+verb+" <engagement_id>")
	if err != nil {
		return err
	}
	body, status, err := gwCall(http.MethodPost, "/v1/consultancies/"+url.PathEscape(args[0])+"/"+verb, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdConsultancyReply(args []string) error {
	fs := flag.NewFlagSet("consultancy reply", flag.ContinueOnError)
	engagementID := fs.String("engagement", "", "engagement UUID")
	text := fs.String("text", "", "turn body")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *engagementID == "" || *text == "" {
		return fmt.Errorf("consultancy reply -engagement <id> -text \"...\"")
	}
	// Fetch the engagement to learn its agent_id — /v1/interactions requires it and
	// we don't make users type UUIDs twice (mirrors `review reply`).
	eng, status, err := gwCall(http.MethodGet, "/v1/consultancies/"+url.PathEscape(*engagementID), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return printOrFail(eng, status)
	}
	var e struct {
		AgentID string `json:"agent_id"`
	}
	if err := json.Unmarshal(eng, &e); err != nil {
		return err
	}
	body, status, err := gwCall(http.MethodPost, "/v1/interactions", map[string]any{
		"agent_id":         e.AgentID,
		"engagement_level": "consultancy",
		"payload":          map[string]any{"engagement_id": *engagementID, "text": *text},
	})
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdConsultancyShow(args []string) error {
	args, err := plainArgs("consultancy show", args, 1, 1, "consultancy show <engagement_id>")
	if err != nil {
		return err
	}
	body, status, err := gwCall(http.MethodGet, "/v1/consultancies/"+url.PathEscape(args[0]), nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdConsultancyList(args []string) error {
	fs := flag.NewFlagSet("consultancy list", flag.ContinueOnError)
	status := fs.String("status", "", "filter: proposed|accepted|declined|resolved|expired")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	path := "/v1/consultancies"
	if *status != "" {
		path += "?status=" + url.QueryEscape(*status)
	}
	body, code, err := gwCall(http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, code)
}
