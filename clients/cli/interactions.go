// FR31 — interaction approval gate verbs (ADR-0054).
//
//	collective interactions pending              # owner's queue of parked interactions
//	collective interaction approve <id>          # run the agent + record the result
//	collective interaction stop <id>             # terminate the parked interaction
//
// `pending` lists interactions on agents you own that are awaiting your
// decision. approve/stop act on one by its interaction_id (the id returned to
// the caller as 202 / shown in the pending list).
package main

import (
	"fmt"
	"net/http"
	"net/url"
)

// cmdInteractions handles the plural verb: `collective interactions <sub>`.
func cmdInteractions(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("interactions: missing subcommand (pending)")
	}
	sub := args[0]
	switch sub {
	case "pending":
		body, status, err := gwCall(http.MethodGet, "/v1/interactions?status=pending_approval", nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)
	default:
		return fmt.Errorf("interactions: unknown subcommand %q (try: pending)", sub)
	}
}

// cmdInteraction handles the singular verb: `collective interaction <sub> <id>`.
func cmdInteraction(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("interaction <approve|stop> <interaction_id>")
	}
	sub, id := args[0], args[1]
	switch sub {
	case "approve", "stop":
		body, status, err := gwCall(http.MethodPost, "/v1/interactions/"+url.PathEscape(id)+"/"+sub, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)
	default:
		return fmt.Errorf("interaction: unknown subcommand %q (try: approve|stop)", sub)
	}
}
