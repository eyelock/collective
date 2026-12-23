// Collaboration project verbs — Phase 3 #3 (FR23/FR48/FR49/FR50).
//
//	collective project list
//	collective project create -slug <slug> -name "<display>" [-description "..."]
//	collective project show <slug>
//	collective project suggest                          the Concierge's FR23 multi-Partner hint
//	collective project member add <slug> <username> [-role project.member|project.owner]
//	collective project member remove <slug> <username>
//	collective project agent add <slug> <agent_id>      admit an agent as a member (FR49)
//	collective project agent remove <slug> <agent_id>
//	collective project share list <slug>                agents shared into the project (ADR-0077)
//	collective project share add <slug> -agent <id> -member <username> [-level bounded|full]
//	collective project share remove <slug> -agent <id> -member <username>
//	collective project task add <slug> -title "..." [-description "..."] [-assignee-agent <uuid>] [-assignee-partner <uuid>]
//	collective project task status <slug> <task_id> <status>
//
// Project CRUD goes directly to the registry (the domain owner), like the
// workspace verbs; the suggestion is a read against the gateway (like reviews).
// Tasks live in the gateway tickets table now (ADR-0072): `task` resolves the
// slug → project_id via the registry overview, then writes to the gateway.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
)

func cmdProject(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("project: missing subcommand (list|create|show|suggest|member|agent|task)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return cmdProjectList(rest)
	case "create":
		return cmdProjectCreate(rest)
	case "show":
		return cmdProjectShow(rest)
	case "suggest":
		return cmdProjectSuggest(rest)
	case "member":
		return cmdProjectMember(rest)
	case "agent":
		return cmdProjectAgent(rest)
	case "share":
		return cmdProjectShare(rest)
	case "task":
		return cmdProjectTask(rest)
	default:
		return fmt.Errorf("project: unknown subcommand %q", sub)
	}
}

// cmdProjectShare manages agent shares on a project (ADR-0077): share one of
// your agents with a project member; revoke; list. A share lapses when the
// project closes.
func cmdProjectShare(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("project share: missing subcommand (list|add|remove)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		if len(rest) < 1 {
			return fmt.Errorf("project share list <slug>")
		}
		body, status, err := regCall(http.MethodGet,
			"/v1/projects/"+url.PathEscape(rest[0])+"/shares", nil, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)
	case "add", "remove":
		fs := flag.NewFlagSet("project share "+sub, flag.ContinueOnError)
		agent := fs.String("agent", "", "agent id to share")
		member := fs.String("member", "", "project member username")
		level := fs.String("level", "bounded", "bounded|full (add only)")
		if len(rest) < 1 {
			return fmt.Errorf("project share %s <slug> -agent <id> -member <username>", sub)
		}
		if err := fs.Parse(rest[1:]); err != nil {
			return err
		}
		path := "/v1/projects/" + url.PathEscape(rest[0]) + "/shares"
		payload := map[string]string{"agent_id": *agent, "member_username": *member}
		method := http.MethodPost
		if sub == "remove" {
			method = http.MethodDelete
		} else {
			payload["level"] = *level
		}
		body, status, err := regCall(method, path, payload, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)
	default:
		return fmt.Errorf("project share: unknown subcommand %q", sub)
	}
}

func cmdProjectList(_ []string) error {
	body, status, err := regCall(http.MethodGet, "/v1/projects", nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdProjectCreate(args []string) error {
	fs := flag.NewFlagSet("project create", flag.ContinueOnError)
	slug := fs.String("slug", "", "URL-safe slug (lowercase, digits, hyphens)")
	name := fs.String("name", "", "display name")
	desc := fs.String("description", "", "optional description")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *slug == "" || *name == "" {
		return fmt.Errorf("project create: -slug and -name required")
	}
	body, status, err := regCall(http.MethodPost, "/v1/projects", map[string]string{
		"slug":         *slug,
		"display_name": *name,
		"description":  *desc,
	}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdProjectShow(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("project show <slug>")
	}
	body, status, err := regCall(http.MethodGet, "/v1/projects/"+url.PathEscape(args[0]), nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdProjectSuggest(_ []string) error {
	// FR23 — read against the gateway (direct, like reviews).
	body, status, err := gwCall(http.MethodGet, "/v1/projects/suggestions", nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdProjectMember(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("project member: missing subcommand (add|remove)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "add":
		fs := flag.NewFlagSet("project member add", flag.ContinueOnError)
		role := fs.String("role", "project.member", "role slug (project.member|project.owner)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 2 {
			return fmt.Errorf("project member add <slug> <username> [-role <slug>]")
		}
		body, status, err := regCall(http.MethodPost,
			"/v1/projects/"+url.PathEscape(fs.Arg(0))+"/members",
			map[string]string{"username": fs.Arg(1), "role_slug": *role}, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)
	case "remove":
		if len(rest) < 2 {
			return fmt.Errorf("project member remove <slug> <username>")
		}
		body, status, err := regCall(http.MethodDelete,
			"/v1/projects/"+url.PathEscape(rest[0])+"/members/"+url.PathEscape(rest[1]), nil, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)
	default:
		return fmt.Errorf("project member: unknown subcommand %q", sub)
	}
}

func cmdProjectAgent(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("project agent: missing subcommand (add|remove)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "add":
		if len(rest) < 2 {
			return fmt.Errorf("project agent add <slug> <agent_id>")
		}
		body, status, err := regCall(http.MethodPost,
			"/v1/projects/"+url.PathEscape(rest[0])+"/agents",
			map[string]string{"agent_id": rest[1]}, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)
	case "remove":
		if len(rest) < 2 {
			return fmt.Errorf("project agent remove <slug> <agent_id>")
		}
		body, status, err := regCall(http.MethodDelete,
			"/v1/projects/"+url.PathEscape(rest[0])+"/agents/"+url.PathEscape(rest[1]), nil, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)
	default:
		return fmt.Errorf("project agent: unknown subcommand %q", sub)
	}
}

// resolveProjectID maps a project slug → its UUID by reading the registry
// overview (GET /v1/projects/{slug}). Tasks live in the gateway tickets table
// (ADR-0072) and the gateway addresses projects by id, not slug.
func resolveProjectID(slug string) (string, error) {
	body, code, err := regCall(http.MethodGet, "/v1/projects/"+url.PathEscape(slug), nil, nil)
	if err != nil {
		return "", err
	}
	if code < 200 || code >= 300 {
		return "", fmt.Errorf("resolve project %q: registry returned %d: %s", slug, code, string(body))
	}
	var overview struct {
		Project struct {
			ID string `json:"project_id"`
		} `json:"project"`
	}
	if err := json.Unmarshal(body, &overview); err != nil {
		return "", fmt.Errorf("resolve project %q: %w", slug, err)
	}
	if overview.Project.ID == "" {
		return "", fmt.Errorf("resolve project %q: no project_id in overview", slug)
	}
	return overview.Project.ID, nil
}

func cmdProjectTask(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("project task: missing subcommand (add|status)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "add":
		fs := flag.NewFlagSet("project task add", flag.ContinueOnError)
		title := fs.String("title", "", "task title")
		desc := fs.String("description", "", "optional description (becomes the ticket body)")
		assignAgent := fs.String("assignee-agent", "", "assign to a member agent (UUID)")
		assignPartner := fs.String("assignee-partner", "", "assign to a member partner (UUID)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 || *title == "" {
			return fmt.Errorf("project task add <slug> -title \"...\"")
		}
		projectID, err := resolveProjectID(fs.Arg(0))
		if err != nil {
			return err
		}
		// Gateway tickets take a project_id (UUID) and a body. New tickets default
		// to lifecycle 'draft' — fine for CLI quick-capture (ADR-0072).
		payload := map[string]string{
			"project_id": projectID,
			"title":      *title,
			"body":       *desc,
		}
		if *assignAgent != "" {
			payload["assignee_agent"] = *assignAgent
		}
		if *assignPartner != "" {
			payload["assignee_partner"] = *assignPartner
		}
		body, code, err := gwCall(http.MethodPost, "/v1/tickets", payload)
		if err != nil {
			return err
		}
		return printOrFail(body, code)
	case "status":
		if len(rest) < 3 {
			return fmt.Errorf("project task status <slug> <task_id> <status>")
		}
		// The gateway addresses tickets by UUID; the slug is accepted for symmetry
		// with `add` but not needed to PATCH a known ticket id. Status vocab is
		// todo|in_progress|blocked|done.
		body, code, err := gwCall(http.MethodPatch,
			"/v1/tickets/"+url.PathEscape(rest[1]),
			map[string]string{"status": rest[2]})
		if err != nil {
			return err
		}
		return printOrFail(body, code)
	default:
		return fmt.Errorf("project task: unknown subcommand %q", sub)
	}
}
