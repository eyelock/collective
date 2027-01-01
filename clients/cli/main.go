// collective — Partner-facing CLI for the Phase 1 walking-skeleton platform.
//
// File layout:
//
//	main.go           usage, main dispatcher, token/env helpers
//	cmd_interact.go   login, whoami, discover, interact, ask, inbox, usage, etc.
//	workspace.go      workspace + agent sub-commands (registry calls)
//
// Config:
//
//	Token cached at ~/.collective/token (mode 0600). Override with
//	COLLECTIVE_CONFIG_DIR.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultKeycloakURL = "http://localhost:8080"
	defaultRealm       = "c0" // the development stack's realm; realms are named per collective
	defaultClientID    = "collective-platform"
	defaultConcierge   = "http://localhost:7200"
	defaultMeter       = "http://localhost:7300"
)

func usage() {
	fmt.Fprint(os.Stderr, `collective — Phase 1 CLI

usage:
  Flags may come before or after the other arguments; after "--" nothing is
  read as a flag. An argument a command cannot use is refused.

  collective login [-user <name>] [-password <pw>]
  collective whoami
  collective discover [-q <term>]
  collective gaps [-since YYYY-MM-DD] [-limit N]
                                          collective-wide capability-gap report (FR24)
  collective suggestions [-min N] [-limit N]
                                          your own recurring-demand prompts (FR25)
  collective interact <agent_id> [-payload '{…}'] [-engagement assistant|probe|question|consultancy]
  collective interactions pending         interactions on your agents awaiting your approval (FR31)
  collective interaction approve <id>     run a parked interaction + record the result (FR31)
  collective interaction stop <id>        terminate a parked interaction (FR31)
  collective usage [-partner <uuid>] [-agent <uuid>] [-since YYYY-MM-DD] [-status <s>]
                                          usage: your agents, your own calls and collective-owned agents; admins see all
  collective analytics [-since YYYY-MM-DD] [-to YYYY-MM-DD]
                                          per-agent analytics: your agents and collective-owned ones; admins see all (FR73)
  collective recognition                  your recognition signals + badges (FR52)
  collective member handles               handles deactivated members hold, and past releases (admin)
  collective member release-handle <id>   let another member prove one of them (admin)
  collective ask <agent_id> -text "the question"
  collective inbox
  collective question <question_id>
  collective answer <question_id> -text "the answer"
  collective notifications [-include-seen]
  collective mark-seen <notification_id|-all>
  collective workspace list
  collective workspace create -slug <slug> -name "<display>" [-description "..."]
  collective workspace show [<slug>]
  collective workspace update [-name "..."] [-description "..."] [-public|-private]
  collective workspace transfer -to <username>
  collective workspace member list
  collective workspace member add <username> [-role workspace.co_admin]
  collective workspace member remove <username>
  collective workspace agent list
  collective workspace agent create -name <name> [-prompt "..."] [-classification ...] [-requires-approval]
  collective workspace agent update <agent_name> -requires-approval | -no-requires-approval
  collective workspace agent acl <agent_name> show
  collective workspace agent acl <agent_name> set <subject> <level> [-reason "..."]
  collective workspace agent acl <agent_name> preview <file.json|->
  collective workspace agent acl <agent_name> history
  collective workspace agent acl <agent_name> effective
  collective workspace agent access test <agent_name> -caller <username>
  collective workspace agent nominate <agent_name> [-template] [-rationale "..."]
  collective project list
  collective project create -slug <slug> -name "<display>" [-description "..."]
  collective project show <slug>
  collective project suggest                the Concierge's multi-Partner project hint (FR23)
  collective project member add <slug> <username> [-role project.member]
  collective project member remove <slug> <username>
  collective project agent add <slug> <agent_id>
  collective project agent remove <slug> <agent_id>
  collective project task add <slug> -title "..." -description "..." [-assignee-agent <uuid>] [-assignee-partner <uuid>]
  collective project task status <slug> <task_id> <status>
  collective review start -agent <id> -topic "..." -text "..."
  collective review reply -thread <id> -text "..."
  collective review show <thread_id>
  collective review list [-status open|resolved|expired]
  collective review resolve <thread_id>
  collective consultancy-intent submit -use-case "..." [-agent <uuid>] [-value "..."]

  collective consultancy propose -agent <id> -client <uuid> -topic "..." -scope "..." [-amount 500] [-sla "..."]
  collective consultancy accept|decline|resolve <engagement_id>
  collective consultancy reply -engagement <id> -text "..."
  collective consultancy show <engagement_id>
  collective consultancy list [-status proposed|accepted|declined|resolved|expired]

  collective forum list
  collective forum show <forum_id>
  collective forum start <forum_id> -topic "..." -text "..."
  collective discussion show <discussion_id>
  collective discussion post <discussion_id> -text "...  (@mention an agent to bring it in)"

  collective publish <agent_id> [-out <dir>]
  collective unpublish <agent_id>
  collective marketplace [-partner <username>] [-url <collective-base-url>]

  collective channels list
  collective channels carriers -adapter <email|slack|github|jira>
  collective channels add -adapter <email|slack> -carrier <id> -address <addr>
  collective channels remove <route_id>
  collective channels test <route_id>
  collective channels enable|disable <route_id>
  collective channels identities
  collective channels link -adapter <email|slack|github|jira> -address <addr> [-integration <id>]
  collective channels prove <identity_id> [-code <code>]
  collective channels unlink <identity_id>

  collective card list|add -name "..." [-skills a,b] [-contact ...] [-annotation ...]
  collective card edit <card_id> ...|remove <card_id>
  collective network list|annotate <edge_id> "<note>"|remove <edge_id>
  collective network message <edge_id> ["<body>"]
  collective project share list <slug>|add <slug> -agent <id> -member <u> [-level]|remove <slug> -agent <id> -member <u>
  collective invite create -card <card_id>
  collective invite list|revoke <id>|accept -token <raw>
  collective profile show [<username>]|set [-availability ...] [-skills a,b] [-contact ...] [-bio ...]
  collective nomination create <username> [-rationale "..."]|list|approve <id>|decline <id>
  collective agent-nomination list|approve <id> [-template|-singleton]|decline <id>
  collective member deactivate <username> -reason <category> [-note "..."]
                                            disable a member's login (collective:admin); category is one of
                                            voluntary_departure, misconduct, inactivity, gdpr_request, other
  collective member reactivate <username>   restore a deactivated member's login (collective:admin)
  collective member remove <username>       permanently delete a member with no history (collective:admin)

  collective billing policy                 read the cost-distribution policy (billing:read)
  collective billing policy set -method <even|usage_proportional|agent_owner> [-unit-cost <float>] [-currency <USD>]
                                            configure the policy (billing:configure)
  collective billing distribution [-since YYYY-MM-DD]
                                            live per-Partner cost split (billing:read)

  collective plugin create -name <n> [-description <d>] [-version <v>] [-workspace <slug>]
  collective plugin list [-workspace <slug>]
  collective plugin skill create -plugin <id> -name <n> -body-file <path> [-frontmatter <json>]
  collective plugin skill list   -plugin <id>
  collective plugin skill attach -agent <id> -skill <id>
  collective plugin skill detach -agent <id> -skill <id>
  collective plugin skill import -url <git-url> [-ref <ref>] [-path <dir>] [-workspace <slug>]
                                          fetch + quarantine + scan (ADR-0152); NOT monitored for upstream changes
  collective plugin skill reimport -skill <id> [-ref <ref>] [-workspace <slug>]
                                          re-fetch the same source, re-scan; replaces current content
  collective workspace token create -name <n> [-scope workspace:read|workspace:write|evals:run] [-expires <RFC3339>]
  collective workspace token list
  collective workspace token revoke -id <id>

  collective eval run  -skill <id> | -agent <id> [-tier silver|bronze] [-max-cost <dollars>]
                       [-timeout <duration>] [-ignore-hints] [-json]
                                          estimate, start and wait for an eval run. -max-cost is
                                          compared with the estimate only; it is not a spending limit.
                                          Exit: 0 passed, 1 could not run or finish, 2 wrong usage, 3 failed
  collective eval list -skill <id> | -agent <id> [-json]
  collective eval show -skill <id> | -agent <id> <run id> [-json]

  collective store list   [-workspace <slug>]
  collective store create -name <n> [-backend native|github-repo] [-repo o/r] [-integration <id>]
  collective store rename -store <id> -name <n>
  collective store delete -store <id>
  collective store items  -store <id>
  collective store upload -store <id> -file <path> [-title <t>]   (native, ≤25MB)
  collective store link   -store <id> -url <u> [-title <t>]
  collective store item-delete -item <id>                          reports removed references
  collective store bind   -store <id> -context-kind collaboration|project -context-id <id> [-item <id>]
  collective store unbind -binding <id>
  collective store bindings -store <id>

env:
  COLLECTIVE_TOKEN  used before the saved sign-in, by every command. An evals
                    token (cpt_…) can only run the eval commands
  KEYCLOAK_URL, REALM, CLIENT_ID, CONCIERGE_URL, METER_URL, REGISTRY_URL, GATEWAY_URL
  COLLECTIVE_CONFIG_DIR  (defaults to ~/.collective)
`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "login":
		err = cmdLogin(args)
	case "whoami":
		if err = noArgs("whoami", args); err == nil {
			err = cmdWhoami()
		}
	case "discover":
		err = cmdDiscover(args)
	case "gaps":
		err = cmdGaps(args)
	case "suggestions":
		err = cmdSuggestions(args)
	case "interact", "broker":
		err = cmdInteract(args)
	case "interactions":
		err = cmdInteractions(args)
	case "interaction":
		err = cmdInteraction(args)
	case "usage":
		err = cmdUsage(args)
	case "analytics":
		err = cmdAnalytics(args)
	case "recognition":
		err = cmdRecognition(args)
	case "ask":
		err = cmdAsk(args)
	case "inbox":
		if err = noArgs("inbox", args); err == nil {
			err = cmdInbox()
		}
	case "question":
		err = cmdReadQuestion(args)
	case "answer":
		err = cmdAnswer(args)
	case "notifications":
		err = cmdNotifications(args)
	case "mark-seen":
		err = cmdMarkSeen(args)
	case "workspace":
		err = cmdWorkspace(args)
	case "project":
		err = cmdProject(args)
	case "review":
		err = cmdReview(args)
	case "forum":
		err = cmdForum(args)
	case "discussion":
		err = cmdDiscussion(args)
	case "consultancy-intent":
		err = cmdConsultancyIntent(args)
	case "consultancy":
		err = cmdConsultancy(args)
	case "publish":
		err = cmdPublish(args)
	case "unpublish":
		err = cmdUnpublish(args)
	case "marketplace":
		err = cmdMarketplace(args)
	case "channels":
		err = cmdChannels(args)
	case "network":
		err = cmdNetwork(args)
	case "card":
		err = cmdCard(args)
	case "invite":
		err = cmdInvite(args)
	case "profile":
		err = cmdProfile(args)
	case "nomination":
		err = cmdNomination(args)
	case "agent-nomination":
		err = cmdAgentNomination(args)
	case "member":
		err = cmdMember(args)
	case "billing":
		err = cmdBilling(args)
	case "plugin":
		err = cmdPlugin(args)
	case "store":
		err = cmdStore(args)
	case "bundle":
		err = cmdBundle(args)
	case "eval":
		err = cmdEval(args)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		var coded exitError
		if errors.As(err, &coded) {
			os.Exit(coded.code)
		}
		os.Exit(1)
	}
}

// ---- token storage --------------------------------------------------------

func configDir() string {
	if v := os.Getenv("COLLECTIVE_CONFIG_DIR"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".collective")
}

func tokenPath() string { return filepath.Join(configDir(), "token") }

func saveToken(token string) error {
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(tokenPath(), []byte(token), 0o600)
}

// envToken is COLLECTIVE_TOKEN, which wins over the saved sign-in.
func envToken() string { return strings.TrimSpace(os.Getenv("COLLECTIVE_TOKEN")) }

// isAccessToken tells a cpt_ access token from a sign-in.
func isAccessToken(token string) bool { return strings.HasPrefix(token, "cpt_") }

// loadToken is the sign-in for every command but eval. An access token is not
// one: of the CLI's commands, an evals token can run only those.
func loadToken() (string, error) {
	token, err := bearerToken()
	if err == nil && isAccessToken(token) {
		return "", fmt.Errorf("an access token (cpt_…) is not a sign-in: an evals token can only run evals (`collective eval`). Unset COLLECTIVE_TOKEN to use your saved sign-in")
	}
	return token, err
}

// bearerToken is COLLECTIVE_TOKEN or the saved sign-in, whatever its kind.
func bearerToken() (string, error) {
	if token := envToken(); token != "" {
		return token, nil
	}
	b, err := os.ReadFile(tokenPath())
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("not logged in (run `collective login`)")
		}
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// ---- env helpers ----------------------------------------------------------

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func keycloakURL() string { return env("KEYCLOAK_URL", defaultKeycloakURL) }
func realm() string       { return env("REALM", defaultRealm) }
func clientID() string    { return env("CLIENT_ID", defaultClientID) }
func conciergeURL() string {
	return strings.TrimRight(env("CONCIERGE_URL", defaultConcierge), "/")
}
func meterURL() string {
	return strings.TrimRight(env("METER_URL", defaultMeter), "/")
}
