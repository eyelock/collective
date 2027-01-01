// Plugin and Skill CLI verbs (ADR-0062, Slice 11; import/reimport ADR-0152).
//
//	collective plugin create        --name <n> [--description <d>] [--version <v>]
//	collective plugin list
//	collective plugin set-agent     --plugin <id> --agent <id>
//	collective plugin skill create  --plugin <id> --name <n> --body-file <path> [--frontmatter <json>]
//	collective plugin skill list    --plugin <id>
//	collective plugin skill attach  --agent <id> --skill <id>
//	collective plugin skill detach  --agent <id> --skill <id>
//	collective plugin skill import  --url <git-url> [--ref <ref>] [--path <dir>]
//	collective plugin skill reimport --skill <id> [--ref <ref>] [--replace-draft]
//	collective plugin skill check-update --skill <id>
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
)

func cmdPlugin(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: collective plugin <create|list|skill>")
		return fmt.Errorf("subcommand required")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "create":
		return cmdPluginCreate(rest)
	case "list":
		return cmdPluginList(rest)
	case "set-agent":
		return cmdPluginSetAgent(rest)
	case "skill":
		return cmdPluginSkill(rest)
	default:
		return fmt.Errorf("unknown plugin subcommand: %s", sub)
	}
}

func cmdPluginCreate(args []string) error {
	fs := flag.NewFlagSet("plugin create", flag.ContinueOnError)
	name := fs.String("name", "", "plugin name (required)")
	description := fs.String("description", "", "plugin description")
	version := fs.String("version", "0.1.0", "version string")
	slug := fs.String("workspace", "", "workspace slug (defaults to caller's workspace)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *name == "" {
		return fmt.Errorf("-name is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	wsSlug, err := resolveWorkspaceSlug(slug)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{
		"name":        *name,
		"description": *description,
		"version":     *version,
	})
	req, _ := http.NewRequest("POST", registryURL()+"/v1/workspaces/"+wsSlug+"/plugins", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

func cmdPluginList(args []string) error {
	fs := flag.NewFlagSet("plugin list", flag.ContinueOnError)
	slug := fs.String("workspace", "", "workspace slug (defaults to caller's workspace)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	wsSlug, err := resolveWorkspaceSlug(slug)
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", registryURL()+"/v1/workspaces/"+wsSlug+"/plugins", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdPluginSetAgent(args []string) error {
	fs := flag.NewFlagSet("plugin set-agent", flag.ContinueOnError)
	pluginID := fs.String("plugin", "", "plugin ID (required)")
	agentID := fs.String("agent", "", "agent ID (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *pluginID == "" {
		return fmt.Errorf("-plugin is required")
	}
	if *agentID == "" {
		return fmt.Errorf("-agent is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"agent_id": *agentID})
	req, _ := http.NewRequest("PATCH", registryURL()+"/v1/plugins/"+*pluginID+"/primary-agent", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

func cmdPluginSkill(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: collective plugin skill <create|list|attach|detach|import|reimport|check-update|versions|make-live>")
		return fmt.Errorf("subcommand required")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "create":
		return cmdPluginSkillCreate(rest)
	case "list":
		return cmdPluginSkillList(rest)
	case "attach":
		return cmdPluginSkillAttach(rest)
	case "detach":
		return cmdPluginSkillDetach(rest)
	case "import":
		return cmdPluginSkillImport(rest)
	case "reimport":
		return cmdPluginSkillReimport(rest)
	case "check-update":
		return cmdPluginSkillCheckUpdate(rest)
	case "versions":
		return cmdPluginSkillVersions(rest)
	case "make-live":
		return cmdPluginSkillMakeLive(rest)
	default:
		return fmt.Errorf("unknown plugin skill subcommand: %s", sub)
	}
}

// cmdPluginSkillImport fetches a skill from a git remote (ADR-0152). Mirrors
// the web import flow's two-hop shape: registry does the fetch/validate/
// quarantine-insert, then this kicks the gateway security scan that decides
// promote-or-reject. Loud, CLI-level provenance/no-monitoring note printed
// alongside the raw response (which itself carries source/commit/warnings).
func cmdPluginSkillImport(args []string) error {
	fs := flag.NewFlagSet("plugin skill import", flag.ContinueOnError)
	slug := fs.String("workspace", "", "workspace slug (defaults to caller's workspace)")
	sourceURL := fs.String("url", "", "git URL to fetch from (required)")
	sourceRef := fs.String("ref", "", "branch, tag, or commit SHA; blank = the remote's default branch")
	skillPath := fs.String("path", "", "in-repo path to SKILL.md's directory; blank = repo root")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *sourceURL == "" {
		return fmt.Errorf("-url is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	wsSlug, err := resolveWorkspaceSlug(slug)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{
		"source_url": *sourceURL, "source_ref": *sourceRef, "skill_path": *skillPath,
	})
	req, _ := http.NewRequest("POST", registryURL()+"/v1/workspaces/"+wsSlug+"/skills/import", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	skillID, _, err := doAndPrintCapturingID(req)
	if err != nil {
		return err
	}
	// Human warning to STDERR so stdout stays pure JSON a caller can parse.
	fmt.Fprintln(os.Stderr, "NOTE: this import is NOT monitored for upstream changes — it is a frozen snapshot"+
		" at the commit above. Run `collective plugin skill reimport` to re-fetch and re-scan it.")
	return kickSecurityScan(token, skillID)
}

// cmdPluginSkillReimport re-fetches an already-imported skill from its
// recorded source (ADR-0152 honesty amendment) — a manual, on-demand re-fetch
// distinct from the still-deferred automatic upstream-change monitoring.
func cmdPluginSkillReimport(args []string) error {
	fs := flag.NewFlagSet("plugin skill reimport", flag.ContinueOnError)
	slug := fs.String("workspace", "", "workspace slug (defaults to caller's workspace)")
	skillID := fs.String("skill", "", "skill ID to re-import (required)")
	sourceRef := fs.String("ref", "", "override ref for this re-fetch; blank = re-resolve the recorded ref")
	replaceDraft := fs.Bool("replace-draft", false, "go ahead even though the skill has changes that are not live (they are replaced)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *skillID == "" {
		return fmt.Errorf("-skill is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	wsSlug, err := resolveWorkspaceSlug(slug)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"source_ref": *sourceRef, "replace_draft": *replaceDraft})
	req, _ := http.NewRequest("POST", registryURL()+"/v1/workspaces/"+wsSlug+"/skills/"+*skillID+"/reimport", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := doAndPrintCapturing(req)
	if err != nil {
		if res.Code == "unpublished_changes" {
			fmt.Fprintln(os.Stderr, "NOTE: this skill has changes that are not live; re-run with -replace-draft to replace them with upstream.")
		}
		return err
	}
	// Human notes to STDERR so stdout stays pure JSON a caller can parse.
	if res.Promoted {
		// ADR-0181 §Slice 3: the content was already shadow-scanned clean
		// before this call — nothing new to scan.
		fmt.Fprintln(os.Stderr, "NOTE: the upstream change was already scanned clean; it is now a draft carrying that scan."+
			" Agents keep running the live version until you run `collective plugin skill make-live`.")
		return nil
	}
	if res.Draft {
		// ADR-0186 §7: upstream became a draft; live keeps serving.
		fmt.Fprintln(os.Stderr, "NOTE: the new fetch is a draft and is queued for a security scan."+
			" Agents keep running the live version; make the draft live once the scan comes back clean.")
	} else {
		fmt.Fprintln(os.Stderr, "NOTE: content was overwritten with the new fetch and re-queued for a security scan;"+
			" a rejected re-import replaces this skill's working content too, same as a fresh import that fails.")
	}
	return kickSecurityScan(token, *skillID)
}

// cmdPluginSkillCheckUpdate is the on-demand form of the drift sweep (ADR-0181
// §Slice 1) — forces a rate-limited upstream check for a single skill instead
// of waiting for the periodic sweep, returning the same drift-state shape the
// web editor's polling badge reads.
func cmdPluginSkillCheckUpdate(args []string) error {
	fs := flag.NewFlagSet("plugin skill check-update", flag.ContinueOnError)
	slug := fs.String("workspace", "", "workspace slug (defaults to caller's workspace)")
	skillID := fs.String("skill", "", "skill ID to check (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *skillID == "" {
		return fmt.Errorf("-skill is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	wsSlug, err := resolveWorkspaceSlug(slug)
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("POST", registryURL()+"/v1/workspaces/"+wsSlug+"/skills/"+*skillID+"/check-update", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

// cmdPluginSkillVersions lists a skill's versions, newest first (ADR-0186),
// each flagged is_live / is_draft with the grade its content earned.
func cmdPluginSkillVersions(args []string) error {
	fs := flag.NewFlagSet("plugin skill versions", flag.ContinueOnError)
	skillID := fs.String("skill", "", "skill ID (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *skillID == "" {
		return fmt.Errorf("-skill is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", registryURL()+"/v1/skills/"+*skillID+"/versions", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

// cmdPluginSkillMakeLive chooses what agents run (ADR-0186 §4). Without
// -version it makes the skill's current edits live; with one it rolls back
// (or forward) to that version. Needs skill:publish — the workspace owner.
func cmdPluginSkillMakeLive(args []string) error {
	fs := flag.NewFlagSet("plugin skill make-live", flag.ContinueOnError)
	skillID := fs.String("skill", "", "skill ID (required)")
	versionID := fs.String("version", "", "version ID to make live; blank = the current edits")
	reason := fs.String("reason", "", "why, recorded in the skill's live history")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *skillID == "" {
		return fmt.Errorf("-skill is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"version_id": *versionID, "reason": *reason})
	req, _ := http.NewRequest("POST", registryURL()+"/v1/skills/"+*skillID+"/live", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

// kickSecurityScan starts the shield scan a fresh import/re-import needs to
// ever become usable (ADR-0152 §3) — the same gateway call the web UI makes
// as its second hop. Best-effort: printed, not fatal, matching the web
// handler's own posture (the skill still exists, quarantined, and a scan can
// be retried from its editor page).
func kickSecurityScan(token, skillID string) error {
	if skillID == "" {
		return nil
	}
	req, _ := http.NewRequest("POST", gatewayURL()+"/v1/skills/"+skillID+"/security/runs", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "warning: could not start security scan:", err)
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "warning: security scan trigger returned HTTP %d\n", resp.StatusCode)
	}
	return nil
}

// doAndPrintCapturingID is doAndPrint plus the created/updated skill's id and
// whether the response reported a zero-downtime promotion (ADR-0181 §Slice
// 3), so a caller (import/reimport) can chain the follow-up security-scan
// trigger without a second round trip or re-parsing stdout — and skip that
// trigger entirely when promoted:true means there is nothing new to scan.
func doAndPrintCapturingID(req *http.Request) (id string, promoted bool, err error) {
	res, err := doAndPrintCapturing(req)
	return res.ID, res.Promoted, err
}

// printedResult is what the import/reimport callers read from a response
// they have already printed.
type printedResult struct {
	ID       string `json:"id"`
	Promoted bool   `json:"promoted"`
	Draft    bool   `json:"draft"`
	Code     string `json:"code"`
}

func doAndPrintCapturing(req *http.Request) (printedResult, error) {
	var decoded printedResult
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return decoded, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	var pretty bytes.Buffer
	if json.Indent(&pretty, body, "", "  ") == nil {
		_, _ = os.Stdout.Write(pretty.Bytes())
	} else {
		_, _ = os.Stdout.Write(body)
	}
	fmt.Println()
	_ = json.Unmarshal(body, &decoded)
	if resp.StatusCode >= 400 {
		return decoded, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return decoded, nil
}

func cmdPluginSkillCreate(args []string) error {
	fs := flag.NewFlagSet("plugin skill create", flag.ContinueOnError)
	plugin := fs.String("plugin", "", "plugin ID (required)")
	name := fs.String("name", "", "skill name / slug (required)")
	bodyFile := fs.String("body-file", "", "path to skill body markdown file (required)")
	fmJSON := fs.String("frontmatter", "{}", "frontmatter as JSON object")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *plugin == "" {
		return fmt.Errorf("-plugin is required")
	}
	if *name == "" {
		return fmt.Errorf("-name is required")
	}
	if *bodyFile == "" {
		return fmt.Errorf("-body-file is required")
	}
	bodyBytes, err := os.ReadFile(*bodyFile)
	if err != nil {
		return fmt.Errorf("read body file: %w", err)
	}
	var fm json.RawMessage
	if err := json.Unmarshal([]byte(*fmJSON), &fm); err != nil {
		return fmt.Errorf("invalid frontmatter JSON: %w", err)
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	payload := map[string]any{
		"name":        *name,
		"frontmatter": fm,
		"body":        string(bodyBytes),
	}
	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", registryURL()+"/v1/plugins/"+*plugin+"/skills", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

func cmdPluginSkillList(args []string) error {
	fs := flag.NewFlagSet("plugin skill list", flag.ContinueOnError)
	plugin := fs.String("plugin", "", "plugin ID (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *plugin == "" {
		return fmt.Errorf("-plugin is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", registryURL()+"/v1/plugins/"+*plugin+"/skills", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdPluginSkillAttach(args []string) error {
	fs := flag.NewFlagSet("plugin skill attach", flag.ContinueOnError)
	agentID := fs.String("agent", "", "agent ID (required)")
	skillID := fs.String("skill", "", "skill ID (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *agentID == "" {
		return fmt.Errorf("-agent is required")
	}
	if *skillID == "" {
		return fmt.Errorf("-skill is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"skill_id": *skillID})
	req, _ := http.NewRequest("POST", registryURL()+"/v1/agents/"+*agentID+"/skills", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

func cmdPluginSkillDetach(args []string) error {
	fs := flag.NewFlagSet("plugin skill detach", flag.ContinueOnError)
	agentID := fs.String("agent", "", "agent ID (required)")
	skillID := fs.String("skill", "", "skill ID (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *agentID == "" {
		return fmt.Errorf("-agent is required")
	}
	if *skillID == "" {
		return fmt.Errorf("-skill is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("DELETE", registryURL()+"/v1/agents/"+*agentID+"/skills/"+*skillID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}
