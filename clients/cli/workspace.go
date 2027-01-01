// Workspace verbs (Wave 1 C1).
//
//	collective workspace list
//	collective workspace create -slug <slug> -name "<display>" [-description "..."]
//	collective workspace show [<slug>]                 (default: caller's own)
//	collective workspace update [-name "..."] [-description "..."] [-public]
//	collective workspace transfer -to <username>
//	collective workspace member list
//	collective workspace member add <username> -role workspace.co_admin
//	collective workspace member remove <username>
//	collective workspace agent list
//	collective workspace agent create -name <name> [-prompt "..."] [-response-field <key>]
//	collective workspace agent acl <agent_name> show
//	collective workspace agent acl <agent_name> set <subject> <level> [-reason "..."]
//
// Calls the registry directly (Phase 2 dev shortcut). A concierge proxy
// will land alongside the web UI so external callers don't need direct
// registry access.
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
	"strings"
)

const defaultRegistry = "http://localhost:7101"

func registryURL() string {
	return strings.TrimRight(env("REGISTRY_URL", defaultRegistry), "/")
}

// cliIdentity returns (partner_id, collective_slug) from the cached JWT, or
// error if not logged in / claims missing.
func cliIdentity() (string, string, error) {
	token, err := loadToken()
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", "", fmt.Errorf("malformed token")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", err
	}
	var claims map[string]any
	if err := json.Unmarshal(b, &claims); err != nil {
		return "", "", err
	}
	pid, _ := claims["partner_id"].(string)
	cid, _ := claims["collective_id"].(string)
	if pid == "" || cid == "" {
		return "", "", fmt.Errorf("token missing partner_id or collective_id claim")
	}
	return pid, cid, nil
}

// cliUsername returns the caller's preferred_username from the JWT.
// Used to default `workspace show` to the caller's own workspace.
func cliUsername() (string, error) {
	token, err := loadToken()
	if err != nil {
		return "", err
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("malformed token")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	var claims map[string]any
	if err := json.Unmarshal(b, &claims); err != nil {
		return "", err
	}
	u, _ := claims["preferred_username"].(string)
	if u == "" {
		return "", fmt.Errorf("token missing preferred_username")
	}
	return u, nil
}

// regCall executes an HTTP request to the registry with collective_id+caller
// query params injected. Returns body bytes + status code.
func regCall(method, path string, body any, extraQuery url.Values) ([]byte, int, error) {
	// Forward the cached JWT; registry derives caller + collective from the
	// token (ADR-0031). Only non-identity filters ride in the query now.
	tok, err := loadToken()
	if err != nil {
		return nil, 0, err
	}
	full := registryURL() + path
	if len(extraQuery) > 0 {
		full += "?" + extraQuery.Encode()
	}

	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reqBody = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, full, reqBody)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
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

// cmdWorkspace is the sub-dispatcher for `collective workspace <verb>`.
func cmdWorkspace(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("workspace: missing subcommand (list|create|show|update|transfer|member|agent|token)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return cmdWorkspaceList(rest)
	case "create":
		return cmdWorkspaceCreate(rest)
	case "show":
		return cmdWorkspaceShow(rest)
	case "update":
		return cmdWorkspaceUpdate(rest)
	case "transfer":
		return cmdWorkspaceTransfer(rest)
	case "member":
		return cmdWorkspaceMember(rest)
	case "agent":
		return cmdWorkspaceAgent(rest)
	case "token":
		return cmdWorkspaceToken(rest)
	default:
		return fmt.Errorf("workspace: unknown subcommand %q", sub)
	}
}

func cmdWorkspaceToken(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("workspace token: missing subcommand (create|list|revoke)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "create":
		return cmdWorkspaceTokenCreate(rest)
	case "list":
		return cmdWorkspaceTokenList(rest)
	case "revoke":
		return cmdWorkspaceTokenRevoke(rest)
	default:
		return fmt.Errorf("workspace token: unknown subcommand %q", sub)
	}
}

func cmdWorkspaceTokenCreate(args []string) error {
	fs := flag.NewFlagSet("workspace token create", flag.ContinueOnError)
	name := fs.String("name", "", "token name (required)")
	scope := fs.String("scope", "workspace:read", "token scope")
	expires := fs.String("expires", "", "expiry as RFC3339 (optional)")
	wsSlug := fs.String("workspace", "", "workspace slug (defaults to caller's workspace)")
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
	slug, err := resolveWorkspaceSlug(wsSlug)
	if err != nil {
		return err
	}
	body := map[string]any{"name": *name, "scope": *scope}
	if *expires != "" {
		body["expires_at"] = *expires
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", registryURL()+"/v1/workspaces/"+slug+"/tokens", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return doAndPrint(req)
}

func cmdWorkspaceTokenList(args []string) error {
	fs := flag.NewFlagSet("workspace token list", flag.ContinueOnError)
	wsSlug := fs.String("workspace", "", "workspace slug (defaults to caller's workspace)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	slug, err := resolveWorkspaceSlug(wsSlug)
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", registryURL()+"/v1/workspaces/"+slug+"/tokens", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdWorkspaceTokenRevoke(args []string) error {
	fs := flag.NewFlagSet("workspace token revoke", flag.ContinueOnError)
	id := fs.String("id", "", "token ID (required)")
	wsSlug := fs.String("workspace", "", "workspace slug (defaults to caller's workspace)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *id == "" {
		return fmt.Errorf("-id is required")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	slug, err := resolveWorkspaceSlug(wsSlug)
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("DELETE", registryURL()+"/v1/workspaces/"+slug+"/tokens/"+*id, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}

func cmdWorkspaceList(args []string) error {
	if err := noArgs("workspace list", args); err != nil {
		return err
	}
	body, status, err := regCall(http.MethodGet, "/v1/workspaces", nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdWorkspaceCreate(args []string) error {
	fs := flag.NewFlagSet("workspace create", flag.ContinueOnError)
	slug := fs.String("slug", "", "URL-safe slug (lowercase, digits, hyphens)")
	name := fs.String("name", "", "display name")
	desc := fs.String("description", "", "optional description")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *slug == "" || *name == "" {
		return fmt.Errorf("workspace create: -slug and -name required")
	}
	body, status, err := regCall(http.MethodPost, "/v1/workspaces", map[string]string{
		"slug":         *slug,
		"display_name": *name,
		"description":  *desc,
	}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdWorkspaceShow(args []string) error {
	args, err := plainArgs("workspace show", args, 0, 1, "workspace show [<slug>]")
	if err != nil {
		return err
	}
	slug := ""
	if len(args) > 0 {
		if args[0] == "" {
			return fmt.Errorf("workspace show: the slug is empty (leave it out to show your own workspace)")
		}
		slug = args[0]
	}
	if slug == "" {
		u, err := cliUsername()
		if err != nil {
			return err
		}
		slug = u
	}
	body, status, err := regCall(http.MethodGet, "/v1/workspaces/"+url.PathEscape(slug), nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdWorkspaceUpdate(args []string) error {
	fs := flag.NewFlagSet("workspace update", flag.ContinueOnError)
	slug := fs.String("slug", "", "workspace slug (defaults to caller's own)")
	name := fs.String("name", "", "new display name")
	desc := fs.String("description", "", "new description")
	makePublic := fs.Bool("public", false, "mark workspace public (discoverable)")
	makePrivate := fs.Bool("private", false, "mark workspace private")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if (flagWasSet(fs, "public") && !*makePublic) || (flagWasSet(fs, "private") && !*makePrivate) {
		return fmt.Errorf("workspace update: use -public or -private, without a value")
	}
	if *makePublic && *makePrivate {
		return fmt.Errorf("-public and -private are mutually exclusive")
	}
	if *slug == "" {
		u, err := cliUsername()
		if err != nil {
			return err
		}
		*slug = u
	}
	body := map[string]any{}
	if *name != "" {
		body["display_name"] = *name
	}
	if fs.Lookup("description").Value.String() != "" || flagWasSet(fs, "description") {
		body["description"] = *desc
	}
	if *makePublic {
		body["public"] = true
	} else if *makePrivate {
		body["public"] = false
	}
	if len(body) == 0 {
		return fmt.Errorf("workspace update: nothing to change (pass -name / -description / -public / -private)")
	}
	resp, status, err := regCall(http.MethodPatch, "/v1/workspaces/"+url.PathEscape(*slug), body, nil)
	if err != nil {
		return err
	}
	return printOrFail(resp, status)
}

func cmdWorkspaceTransfer(args []string) error {
	fs := flag.NewFlagSet("workspace transfer", flag.ContinueOnError)
	slug := fs.String("slug", "", "workspace slug (defaults to caller's own)")
	to := fs.String("to", "", "new owner username (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *to == "" {
		return fmt.Errorf("workspace transfer: -to <username> required")
	}
	if *slug == "" {
		u, err := cliUsername()
		if err != nil {
			return err
		}
		*slug = u
	}
	body, status, err := regCall(http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(*slug)+"/transfer",
		map[string]string{"new_owner_username": *to}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

// ---- members ----------------------------------------------------------------

func cmdWorkspaceMember(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("workspace member: missing subcommand (list|add|remove)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return cmdWorkspaceMemberList(rest)
	case "add":
		return cmdWorkspaceMemberAdd(rest)
	case "remove":
		return cmdWorkspaceMemberRemove(rest)
	default:
		return fmt.Errorf("workspace member: unknown subcommand %q", sub)
	}
}

func resolveWorkspaceSlug(fsSlug *string) (string, error) {
	if *fsSlug != "" {
		return *fsSlug, nil
	}
	return cliUsername()
}

func cmdWorkspaceMemberList(args []string) error {
	fs := flag.NewFlagSet("workspace member list", flag.ContinueOnError)
	slug := fs.String("workspace", "", "workspace slug (defaults to caller's own)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	s, err := resolveWorkspaceSlug(slug)
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodGet, "/v1/workspaces/"+url.PathEscape(s)+"/members", nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdWorkspaceMemberAdd(args []string) error {
	fs := flag.NewFlagSet("workspace member add", flag.ContinueOnError)
	role := fs.String("role", "workspace.co_admin", "role slug to grant")
	wsslug := fs.String("workspace", "", "workspace slug (defaults to caller's own)")
	pos, err := parseArgs(fs, args, 1, 1, "workspace member add <username> [-role <slug>]")
	if err != nil {
		return err
	}
	username := pos[0]
	s, err := resolveWorkspaceSlug(wsslug)
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(s)+"/members",
		map[string]string{"username": username, "role_slug": *role}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdWorkspaceMemberRemove(args []string) error {
	fs := flag.NewFlagSet("workspace member remove", flag.ContinueOnError)
	wsslug := fs.String("workspace", "", "workspace slug (defaults to caller's own)")
	pos, err := parseArgs(fs, args, 1, 1, "workspace member remove <username>")
	if err != nil {
		return err
	}
	username := pos[0]
	s, err := resolveWorkspaceSlug(wsslug)
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodDelete,
		"/v1/workspaces/"+url.PathEscape(s)+"/members/"+url.PathEscape(username), nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

// ---- shared output helpers --------------------------------------------------

// printOrFail pretty-prints the JSON body. Non-2xx returns the body and exits
// the command with an error including the HTTP status.
func printOrFail(body []byte, status int) error {
	var any any
	if json.Unmarshal(body, &any) == nil {
		pretty, _ := json.MarshalIndent(any, "", "  ")
		fmt.Println(string(pretty))
	} else {
		fmt.Println(string(body))
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("HTTP %d", status)
	}
	return nil
}

// flagWasSet returns true if the named flag was explicitly passed on the
// command line. Stdlib flag has no built-in way to distinguish "not passed"
// from "passed with zero value."
func flagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}
