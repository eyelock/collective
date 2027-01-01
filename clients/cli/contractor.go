// Contractor cards + Associate network + membership verbs (ADR-0077).
//
//	collective card list
//	collective card add -name "..." [-skills a,b,c] [-contact ...] [-annotation ...]
//	collective card edit <card_id> -name "..." [-skills ...] [-contact ...] [-annotation ...]
//	collective card remove <card_id>
//	collective network list                               (durable Associate relationships)
//	collective network annotate <edge_id> "<note>"
//	collective network remove <edge_id>                   (drops the edge + cascade-revokes)
//	collective network message <edge_id> ["<body>"]       (no body → list the thread)
//	collective invite create -card <card_id>              (bring a card on board → an Associate)
//	collective invite list
//	collective invite revoke <invitation_id>
//	collective invite accept -token <raw>                 (anonymous; saves the member session token)
//	collective profile show [<username>]
//	collective profile set [-availability ...] [-skills a,b,c] [-contact ...] [-bio ...]
//	collective nomination create <username> [-rationale "..."]
//	collective nomination list
//	collective nomination approve <id> | decline <id>
//
// Registry verbs go direct (regCall); accept hits the gateway (sole minter,
// ADR-0045). Matches the workspace-verb conventions.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// meWorkspace returns the caller's own workspace path prefix.
func meWorkspacePath() (string, error) {
	me, err := cliUsername()
	if err != nil {
		return "", err
	}
	return "/v1/workspaces/" + url.PathEscape(me), nil
}

// ---- network ---------------------------------------------------------------

func cmdNetwork(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("network: missing subcommand (list|annotate|remove|message)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		if err := noArgs("network list", rest); err != nil {
			return err
		}
		base, err := meWorkspacePath()
		if err != nil {
			return err
		}
		return regPrint(http.MethodGet, base+"/network", nil)
	case "annotate":
		rest, err := plainArgs("network annotate", rest, 2, 2, "usage: network annotate <edge_id> \"<note>\"")
		if err != nil {
			return err
		}
		return regPrint(http.MethodPatch, "/v1/network/"+url.PathEscape(rest[0]), map[string]string{"annotation": rest[1]})
	case "remove":
		rest, err := plainArgs("network remove", rest, 1, 1, "usage: network remove <edge_id>")
		if err != nil {
			return err
		}
		return regPrint(http.MethodDelete, "/v1/network/"+url.PathEscape(rest[0]), nil)
	case "message":
		rest, err := plainArgs("network message", rest, 1, 2, "usage: network message <edge_id> [\"<body>\"]")
		if err != nil {
			return err
		}
		path := "/v1/network/" + url.PathEscape(rest[0]) + "/messages"
		if len(rest) >= 2 {
			return regPrint(http.MethodPost, path, map[string]string{"body": rest[1]})
		}
		return regPrint(http.MethodGet, path, nil)
	default:
		return fmt.Errorf("network: unknown subcommand %q", sub)
	}
}

// ---- card (rolodex) --------------------------------------------------------

func cmdCard(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("card: missing subcommand (list|add|edit|remove)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		if err := noArgs("card list", rest); err != nil {
			return err
		}
		base, err := meWorkspacePath()
		if err != nil {
			return err
		}
		return regPrint(http.MethodGet, base+"/cards", nil)
	case "add":
		body, _, err := parseCardFlags("card add", rest, 0, "")
		if err != nil {
			return err
		}
		base, err := meWorkspacePath()
		if err != nil {
			return err
		}
		return regPrint(http.MethodPost, base+"/cards", body)
	case "edit":
		body, pos, err := parseCardFlags("card edit", rest, 1,
			"usage: card edit <card_id> -name \"...\" [-skills ...] [-contact ...] [-annotation ...]")
		if err != nil {
			return err
		}
		return regPrint(http.MethodPatch, "/v1/cards/"+url.PathEscape(pos[0]), body)
	case "remove":
		rest, err := plainArgs("card remove", rest, 1, 1, "usage: card remove <card_id>")
		if err != nil {
			return err
		}
		return regPrint(http.MethodDelete, "/v1/cards/"+url.PathEscape(rest[0]), nil)
	default:
		return fmt.Errorf("card: unknown subcommand %q", sub)
	}
}

// parseCardFlags builds a contractor-card body from the shared add/edit flags.
func parseCardFlags(name string, args []string, ids int, usage string) (map[string]any, []string, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	cardName := fs.String("name", "", "contact name")
	skills := fs.String("skills", "", "comma-separated skills")
	contact := fs.String("contact", "", "outbound contact (email etc.)")
	annotation := fs.String("annotation", "", "your private note")
	pos, err := parseArgs(fs, args, ids, ids, usage)
	if err != nil {
		return nil, nil, err
	}
	skillList := []string{}
	for _, s := range strings.Split(*skills, ",") {
		if t := strings.TrimSpace(s); t != "" {
			skillList = append(skillList, t)
		}
	}
	return map[string]any{
		"name": *cardName, "skills": skillList,
		"contact": *contact, "annotation": *annotation,
	}, pos, nil
}

// ---- invite ----------------------------------------------------------------

func cmdInvite(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("invite: missing subcommand (create|list|revoke|accept)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "create":
		// Bring a card on board (ADR-0077): an invite is struck FROM a contractor
		// card; acceptance mints the Associate. The invitee names themselves on
		// activation (ADR-0069), so no username here.
		fs := flag.NewFlagSet("invite create", flag.ContinueOnError)
		cardID := fs.String("card", "", "contractor card id to bring on board")
		if _, err := parseArgs(fs, rest, 0, 0, ""); err != nil {
			return err
		}
		if *cardID == "" {
			return fmt.Errorf("usage: invite create -card <card_id>")
		}
		base, err := meWorkspacePath()
		if err != nil {
			return err
		}
		return regPrint(http.MethodPost, base+"/invitations", map[string]string{"card_id": *cardID})
	case "list":
		if err := noArgs("invite list", rest); err != nil {
			return err
		}
		base, err := meWorkspacePath()
		if err != nil {
			return err
		}
		return regPrint(http.MethodGet, base+"/invitations", nil)
	case "revoke":
		rest, err := plainArgs("invite revoke", rest, 1, 1, "usage: invite revoke <invitation_id>")
		if err != nil {
			return err
		}
		base, err := meWorkspacePath()
		if err != nil {
			return err
		}
		return regPrint(http.MethodPost, base+"/invitations/"+url.PathEscape(rest[0])+"/revoke", nil)
	case "accept":
		fs := flag.NewFlagSet("invite accept", flag.ContinueOnError)
		token := fs.String("token", "", "the raw invitation token")
		username := fs.String("username", "", "the username to claim")
		display := fs.String("display-name", "", "your display name (optional)")
		password := fs.String("password", "", "the password for your new login (min 8)")
		if _, err := parseArgs(fs, rest, 0, 0, ""); err != nil {
			return err
		}
		return cmdInviteAccept(*token, *username, *display, *password)
	default:
		return fmt.Errorf("invite: unknown subcommand %q", sub)
	}
}

// cmdInviteAccept calls the gateway's anonymous accept (ADR-0120): it creates a
// real Keycloak login from the chosen username + password, then the invitee logs
// in normally. No session token is returned/saved — run `collective login` next.
func cmdInviteAccept(token, username, display, password string) error {
	if strings.TrimSpace(token) == "" || strings.TrimSpace(username) == "" || len(password) < 8 {
		return fmt.Errorf("usage: invite accept -token <raw> -username <name> -password <min 8> [-display-name <name>]")
	}
	reqBody, _ := json.Marshal(map[string]string{
		"token":        token,
		"username":     username,
		"display_name": display,
		"password":     password,
	})
	// Anonymous — the invite token is the credential; no bearer.
	req, err := http.NewRequest(http.MethodPost, gatewayURL()+"/v1/invitations/accept", bytes.NewReader(reqBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return printOrFail(body, resp.StatusCode)
	}
	fmt.Printf("Account created. Log in with:\n  collective login -user %s -password <your password>\n", username)
	return printOrFail(body, resp.StatusCode)
}

// ---- profile ---------------------------------------------------------------

func cmdProfile(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("profile: missing subcommand (show|set)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "show":
		rest, err := plainArgs("profile show", rest, 0, 1, "usage: profile show [<username>]")
		if err != nil {
			return err
		}
		who := ""
		if len(rest) >= 1 {
			who = rest[0]
		} else {
			u, err := cliUsername()
			if err != nil {
				return err
			}
			who = u
		}
		return regPrint(http.MethodGet, "/v1/partners/"+url.PathEscape(who)+"/profile", nil)
	case "set":
		fs := flag.NewFlagSet("profile set", flag.ContinueOnError)
		avail := fs.String("availability", "", "available|limited|unavailable")
		skills := fs.String("skills", "", "comma-separated skills")
		contact := fs.String("contact", "", "contact info")
		bio := fs.String("bio", "", "short bio")
		if _, err := parseArgs(fs, rest, 0, 0, ""); err != nil {
			return err
		}
		me, err := cliUsername()
		if err != nil {
			return err
		}
		skillList := []string{}
		for _, s := range strings.Split(*skills, ",") {
			if t := strings.TrimSpace(s); t != "" {
				skillList = append(skillList, t)
			}
		}
		return regPrint(http.MethodPut, "/v1/partners/"+url.PathEscape(me)+"/profile",
			map[string]any{"availability": *avail, "skills": skillList, "contact": *contact, "bio": *bio})
	default:
		return fmt.Errorf("profile: unknown subcommand %q", sub)
	}
}

// ---- nomination ------------------------------------------------------------

func cmdNomination(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("nomination: missing subcommand (create|list|approve|decline)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "create":
		fs := flag.NewFlagSet("nomination create", flag.ContinueOnError)
		rationale := fs.String("rationale", "", "why this Associate should be a Partner")
		pos, err := parseArgs(fs, rest, 1, 1, "usage: nomination create <username> [-rationale \"...\"]")
		if err != nil {
			return err
		}
		base, err := meWorkspacePath()
		if err != nil {
			return err
		}
		return regPrint(http.MethodPost, base+"/nominations", map[string]string{"username": pos[0], "rationale": *rationale})
	case "list":
		if err := noArgs("nomination list", rest); err != nil {
			return err
		}
		return regPrint(http.MethodGet, "/v1/nominations?status=pending", nil)
	case "approve":
		rest, err := plainArgs("nomination approve", rest, 1, 1, "usage: nomination approve <id>")
		if err != nil {
			return err
		}
		return regPrint(http.MethodPost, "/v1/nominations/"+url.PathEscape(rest[0])+"/approve", nil)
	case "decline":
		rest, err := plainArgs("nomination decline", rest, 1, 1, "usage: nomination decline <id>")
		if err != nil {
			return err
		}
		return regPrint(http.MethodPost, "/v1/nominations/"+url.PathEscape(rest[0])+"/decline", nil)
	default:
		return fmt.Errorf("nomination: unknown subcommand %q", sub)
	}
}

// regPrint is regCall + printOrFail — the shape every contractor-network verb uses.
func regPrint(method, path string, body any) error {
	resp, status, err := regCall(method, path, body, nil)
	if err != nil {
		return err
	}
	return printOrFail(resp, status)
}
