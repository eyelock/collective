// agent_nominations.go — `collective agent-nomination` admin sub-commands
// (ADR-0109). The owner nominates their agent via `workspace agent nominate`;
// a collective admin reviews and resolves here.
//
//	collective agent-nomination list
//	collective agent-nomination approve <id> [-template | -singleton]
//	collective agent-nomination decline <id>
package main

import (
	"flag"
	"fmt"
	"net/http"
	"net/url"
)

func cmdAgentNomination(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("agent-nomination: missing subcommand (list|approve|decline)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		if err := noArgs("agent-nomination list", rest); err != nil {
			return err
		}
		return regPrint(http.MethodGet, "/v1/ownership-transfers?status=pending", nil)
	case "approve":
		fs := flag.NewFlagSet("agent-nomination approve", flag.ContinueOnError)
		template := fs.Bool("template", false, "override: promote as a copied-per-partner template")
		singleton := fs.Bool("singleton", false, "override: promote as a shared collective singleton")
		pos, err := parseArgs(fs, rest, 1, 1, "usage: agent-nomination approve <id> [-template | -singleton]")
		if err != nil {
			return err
		}
		if (flagWasSet(fs, "template") && !*template) || (flagWasSet(fs, "singleton") && !*singleton) {
			return fmt.Errorf("agent-nomination approve: these flags take no value")
		}
		if *template && *singleton {
			return fmt.Errorf("agent-nomination approve: -template and -singleton are mutually exclusive")
		}
		var body any
		switch {
		case *template:
			body = map[string]any{"is_template": true}
		case *singleton:
			body = map[string]any{"is_template": false}
		}
		return regPrint(http.MethodPost, "/v1/ownership-transfers/"+url.PathEscape(pos[0])+"/approve", body)
	case "decline":
		rest, err := plainArgs("agent-nomination decline", rest, 1, 1, "usage: agent-nomination decline <id>")
		if err != nil {
			return err
		}
		return regPrint(http.MethodPost, "/v1/ownership-transfers/"+url.PathEscape(rest[0])+"/decline", nil)
	default:
		return fmt.Errorf("agent-nomination: unknown subcommand %q", sub)
	}
}
