// workspace_agents.go — `collective workspace agent` sub-commands.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
)

func cmdWorkspaceAgent(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("workspace agent: missing subcommand (list|create|update|acl|access|nominate)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return cmdWorkspaceAgentList(rest)
	case "create":
		return cmdWorkspaceAgentCreate(rest)
	case "update":
		return cmdWorkspaceAgentUpdate(rest)
	case "acl":
		return cmdWorkspaceAgentACL(rest)
	case "access":
		return cmdWorkspaceAgentAccess(rest)
	case "nominate":
		return cmdWorkspaceAgentNominate(rest)
	default:
		return fmt.Errorf("workspace agent: unknown subcommand %q", sub)
	}
}

// cmdWorkspaceAgentNominate offers the owner's own agent up for collective
// ownership (ADR-0109). A collective admin then approves via `agent-nomination`.
// -template proposes the copied-per-partner kind (default: constitutional singleton).
func cmdWorkspaceAgentNominate(args []string) error {
	fs := flag.NewFlagSet("workspace agent nominate", flag.ContinueOnError)
	template := fs.Bool("template", false, "propose as a copied-per-partner template (default: shared collective singleton)")
	rationale := fs.String("rationale", "", "why this agent should become collective-owned")
	pos, err := parseArgs(fs, args, 1, 1, "usage: workspace agent nominate <agent-name> [-template] [-rationale \"...\"]")
	if err != nil {
		return err
	}
	agentID, err := resolveAgentIDByName(pos[0])
	if err != nil {
		return err
	}
	return regPrint(http.MethodPost, "/v1/agents/"+url.PathEscape(agentID)+"/ownership-transfers",
		map[string]any{"is_template": *template, "rationale": *rationale})
}

// resolveAgentIDByName looks up an agent's UUID by name in the caller's own workspace.
func resolveAgentIDByName(agentName string) (string, error) {
	username, err := cliUsername()
	if err != nil {
		return "", err
	}
	listBody, listStatus, err := regCall(http.MethodGet, "/v1/workspaces/"+url.PathEscape(username)+"/agents", nil, nil)
	if err != nil {
		return "", err
	}
	if listStatus != http.StatusOK {
		_ = printOrFail(listBody, listStatus)
		return "", fmt.Errorf("could not list agents")
	}
	var listResp struct {
		Agents []struct {
			ID   string `json:"agent_id"`
			Name string `json:"name"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(listBody, &listResp); err != nil {
		return "", err
	}
	for _, a := range listResp.Agents {
		if a.Name == agentName {
			return a.ID, nil
		}
	}
	return "", fmt.Errorf("agent %q not found in your workspace", agentName)
}

// resolveSkillIDByName looks up a skill's id by name in the caller's own workspace.
func resolveSkillIDByName(skillName string) (string, error) {
	username, err := cliUsername()
	if err != nil {
		return "", err
	}
	listBody, listStatus, err := regCall(http.MethodGet, "/v1/workspaces/"+url.PathEscape(username)+"/skills", nil, nil)
	if err != nil {
		return "", err
	}
	if listStatus != http.StatusOK {
		_ = printOrFail(listBody, listStatus)
		return "", fmt.Errorf("could not list skills")
	}
	var listResp struct {
		Skills []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(listBody, &listResp); err != nil {
		return "", err
	}
	for _, sk := range listResp.Skills {
		if sk.Name == skillName {
			return sk.ID, nil
		}
	}
	return "", fmt.Errorf("skill %q not found in your workspace", skillName)
}

func cmdWorkspaceAgentList(args []string) error {
	fs := flag.NewFlagSet("workspace agent list", flag.ContinueOnError)
	wsslug := fs.String("workspace", "", "workspace slug (defaults to caller's own)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	s, err := resolveWorkspaceSlug(wsslug)
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodGet, "/v1/workspaces/"+url.PathEscape(s)+"/agents", nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdWorkspaceAgentCreate(args []string) error {
	fs := flag.NewFlagSet("workspace agent create", flag.ContinueOnError)
	wsslug := fs.String("workspace", "", "workspace slug (defaults to caller's own)")
	name := fs.String("name", "", "agent name (unique per owner)")
	desc := fs.String("description", "", "optional description")
	classification := fs.String("classification", "assistant", "'assistant' or 'consultant'")
	prompt := fs.String("prompt", "", "system prompt for LLM-driven agents")
	respField := fs.String("response-field", "answer", "JSON key the gateway wraps the model's reply under")
	requiresApproval := fs.Bool("requires-approval", false, "gate inbound interactions behind owner approval (FR31)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *name == "" {
		return fmt.Errorf("workspace agent create: -name required")
	}
	s, err := resolveWorkspaceSlug(wsslug)
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodPost, "/v1/workspaces/"+url.PathEscape(s)+"/agents", map[string]any{
		"name":              *name,
		"description":       *desc,
		"classification":    *classification,
		"system_prompt":     *prompt,
		"response_field":    *respField,
		"requires_approval": *requiresApproval,
	}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

// cmdWorkspaceAgentUpdate toggles mutable agent metadata (FR31 approval gate).
func cmdWorkspaceAgentUpdate(args []string) error {
	fs := flag.NewFlagSet("workspace agent update", flag.ContinueOnError)
	on := fs.Bool("requires-approval", false, "require owner approval for inbound interactions")
	off := fs.Bool("no-requires-approval", false, "remove the approval requirement")
	pos, err := parseArgs(fs, args, 1, 1, "workspace agent update <agent_name> [-requires-approval | -no-requires-approval]")
	if err != nil {
		return err
	}
	agentName := pos[0]
	if (flagWasSet(fs, "requires-approval") && !*on) || (flagWasSet(fs, "no-requires-approval") && !*off) {
		return fmt.Errorf("workspace agent update: these flags take no value")
	}
	if *on == *off {
		return fmt.Errorf("specify exactly one of -requires-approval or -no-requires-approval")
	}
	agentID, err := resolveAgentIDByName(agentName)
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodPatch, "/v1/agents/"+url.PathEscape(agentID), map[string]any{
		"requires_approval": *on,
	}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdWorkspaceAgentACL(args []string) error {
	const usage = "workspace agent acl <agent_name> show | set <subject> <level> [-reason ...] | preview <file> | history | effective"
	fs := flag.NewFlagSet("workspace agent acl", flag.ContinueOnError)
	reason := fs.String("reason", "", "optional audit note (set only)")
	args, err := parseArgs(fs, args, 2, 4, usage)
	if err != nil {
		return err
	}
	agentName, action := args[0], args[1]
	// The number of words each action takes, the agent name included.
	words, known := map[string]int{"show": 2, "set": 4, "preview": 3, "history": 2, "effective": 2}[action]
	if !known {
		return fmt.Errorf("workspace agent acl: unknown action %q (expected show|set|preview|history|effective)", action)
	}
	if len(args) != words {
		return fmt.Errorf("%s", usage)
	}
	if action != "set" && flagWasSet(fs, "reason") {
		return fmt.Errorf("workspace agent acl: -reason applies to set only")
	}
	agentID, err := resolveAgentIDByName(agentName)
	if err != nil {
		return err
	}
	switch action {
	case "show":
		body, status, err := regCall(http.MethodGet, "/v1/agents/"+agentID+"/acls", nil, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)

	case "set":
		subject, level := args[2], args[3]

		curBody, curStatus, err := regCall(http.MethodGet, "/v1/agents/"+agentID+"/acls", nil, nil)
		if err != nil {
			return err
		}
		if curStatus != http.StatusOK {
			return printOrFail(curBody, curStatus)
		}
		var cur struct {
			ACLs []map[string]string `json:"acls"`
		}
		if err := json.Unmarshal(curBody, &cur); err != nil {
			return err
		}
		updated := false
		for i, row := range cur.ACLs {
			if row["subject"] == subject {
				cur.ACLs[i]["level"] = level
				updated = true
				break
			}
		}
		if !updated {
			cur.ACLs = append(cur.ACLs, map[string]string{"subject": subject, "level": level})
		}
		putBody, putStatus, err := regCall(http.MethodPut, "/v1/agents/"+agentID+"/acls", map[string]any{
			"acls":   cur.ACLs,
			"reason": *reason,
		}, nil)
		if err != nil {
			return err
		}
		return printOrFail(putBody, putStatus)

	case "preview":
		raw, err := readFileOrStdin(args[2])
		if err != nil {
			return err
		}
		var arr []map[string]string
		var obj struct {
			ACLs []map[string]string `json:"acls"`
		}
		if err := json.Unmarshal(raw, &arr); err != nil {
			if err := json.Unmarshal(raw, &obj); err != nil {
				return fmt.Errorf("preview input: expected {\"acls\":[...]} or [...]")
			}
			arr = obj.ACLs
		}
		body, status, err := regCall(http.MethodPost, "/v1/agents/"+agentID+"/acls/preview",
			map[string]any{"acls": arr}, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)

	case "history":
		body, status, err := regCall(http.MethodGet, "/v1/agents/"+agentID+"/acls/history", nil, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)

	case "effective":
		body, status, err := regCall(http.MethodGet, "/v1/agents/"+agentID+"/acls/effective", nil, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)

	}
	return nil
}

// cmdWorkspaceAgentAccess implements the decision-query verb tree.
func cmdWorkspaceAgentAccess(args []string) error {
	const usage = "workspace agent access test <agent_name> -caller <username>"
	fs := flag.NewFlagSet("access test", flag.ContinueOnError)
	caller := fs.String("caller", "", "username of the partner to test")
	pos, err := parseArgs(fs, args, 2, 2, usage)
	if err != nil {
		return err
	}
	if pos[0] != "test" {
		return fmt.Errorf("workspace agent access: unknown action %q (expected 'test')", pos[0])
	}
	if *caller == "" {
		return fmt.Errorf("workspace agent access test: -caller <username> required")
	}
	agentID, err := resolveAgentIDByName(pos[1])
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodPost, "/v1/agents/"+agentID+"/access/test",
		map[string]string{"caller_username": *caller}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

// readFileOrStdin returns the contents of path, or stdin if path == "-".
func readFileOrStdin(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}
