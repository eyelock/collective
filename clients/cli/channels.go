// channels.go — notification-routing CLI verbs (ADR-0122). Two primitives:
// delivery routes (outbound, via a carrier integration) and identity links
// (inbound attribution).
//
//	collective channels list                                              # delivery routes
//	collective channels carriers -adapter <email|slack|github|jira>       # carrier / integration choices
//	collective channels add -adapter <email|slack> -carrier <id> -address <addr>
//	collective channels remove <route_id>
//	collective channels test <route_id>
//	collective channels enable|disable <route_id>
//	collective channels identities                                        # inbound identity links
//	collective channels link -adapter <email|slack|github|jira> -address <addr> [-integration <id>]
//	collective channels prove <identity_id> [-code <code>]
//	collective channels unlink <identity_id>
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func cmdChannels(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: collective channels {list|carriers|add|remove|test|enable|disable|identities|link|prove|unlink}")
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case "list":
		if err := noArgs("channels list", rest); err != nil {
			return err
		}
		return cmdRoutesList()
	case "carriers":
		return cmdCarriersList(rest)
	case "add":
		return cmdRouteAdd(rest)
	case "remove":
		return cmdRouteRemove(rest)
	case "test":
		return cmdRouteTest(rest)
	case "enable":
		return cmdRouteEnable(rest, true)
	case "disable":
		return cmdRouteEnable(rest, false)
	case "identities":
		if err := noArgs("channels identities", rest); err != nil {
			return err
		}
		return cmdIdentitiesList()
	case "link":
		return cmdIdentityLink(rest)
	case "prove":
		return cmdIdentityProve(rest)
	case "unlink":
		return cmdIdentityUnlink(rest)
	default:
		return fmt.Errorf("unknown channels verb: %s", verb)
	}
}

func cmdRoutesList() error {
	username, err := cliUsername()
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodGet, "/v1/partners/"+url.PathEscape(username)+"/delivery-routes", nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("list failed (status %d): %s", status, string(body))
	}
	var resp map[string]any
	_ = json.Unmarshal(body, &resp)
	routes, _ := resp["routes"].([]any)
	if len(routes) == 0 {
		fmt.Println("No delivery routes configured.")
		return nil
	}
	for _, r := range routes {
		row, _ := r.(map[string]any)
		state := "on"
		if e, _ := row["enabled"].(bool); !e {
			state = "OFF"
		}
		carrier, _ := row["carrier_name"].(string)
		if carrier == "" {
			carrier = "(no carrier)"
		}
		fmt.Printf("  - %s  %s  via %s  %s  [%s]\n", row["adapter"], row["address"], carrier, row["route_id"], state)
	}
	return nil
}

func cmdCarriersList(args []string) error {
	fs := flag.NewFlagSet("channels carriers", flag.ContinueOnError)
	adapter := fs.String("adapter", "", "adapter: email | slack | github | jira")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *adapter == "" {
		return fmt.Errorf("usage: collective channels carriers -adapter <email|slack|github|jira>")
	}
	username, err := cliUsername()
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodGet, "/v1/partners/"+url.PathEscape(username)+"/carriers?adapter="+url.QueryEscape(*adapter), nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("carriers failed (status %d): %s", status, string(body))
	}
	var resp map[string]any
	_ = json.Unmarshal(body, &resp)
	carriers, _ := resp["carriers"].([]any)
	if len(carriers) == 0 {
		fmt.Printf("No %s carriers available. Register an integration, or ask a collective admin to offer one.\n", *adapter)
		return nil
	}
	for _, c := range carriers {
		row, _ := c.(map[string]any)
		fmt.Printf("  - %s  %s  [%s]\n", row["name"], row["id"], row["scope"])
	}
	return nil
}

func cmdRouteAdd(args []string) error {
	fs := flag.NewFlagSet("channels add", flag.ContinueOnError)
	adapter := fs.String("adapter", "", "adapter: email | slack")
	carrier := fs.String("carrier", "", "carrier integration id (see: collective channels carriers)")
	address := fs.String("address", "", "address (email / slack channel id)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *adapter == "" || *carrier == "" || *address == "" {
		return fmt.Errorf("usage: collective channels add -adapter <email|slack> -carrier <id> -address <addr>")
	}
	username, err := cliUsername()
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodPost, "/v1/partners/"+url.PathEscape(username)+"/delivery-routes",
		map[string]string{"adapter": *adapter, "carrier_id": *carrier, "address": *address}, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("add failed (status %d): %s", status, string(body))
	}
	var resp map[string]any
	_ = json.Unmarshal(body, &resp)
	fmt.Printf("Added %s route: %s\n", *adapter, resp["route_id"])
	return nil
}

func cmdRouteRemove(args []string) error {
	args, err := plainArgs("channels remove", args, 1, 1, "usage: collective channels remove <route_id>")
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodDelete, "/v1/delivery-routes/"+url.PathEscape(args[0]), nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("remove failed (status %d): %s", status, strings.TrimSpace(string(body)))
	}
	fmt.Println("Removed.")
	return nil
}

func cmdRouteTest(args []string) error {
	args, err := plainArgs("channels test", args, 1, 1, "usage: collective channels test <route_id>")
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodPost, "/v1/delivery-routes/"+url.PathEscape(args[0])+"/test", nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("test failed (status %d): %s", status, strings.TrimSpace(string(body)))
	}
	fmt.Println("Test notification queued. Check the channel (or the notifier log) to confirm delivery.")
	return nil
}

func cmdRouteEnable(args []string, enabled bool) error {
	verb := "enable"
	if !enabled {
		verb = "disable"
	}
	args, err := plainArgs("channels "+verb, args, 1, 1, "usage: collective channels "+verb+" <route_id>")
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodPatch, "/v1/delivery-routes/"+url.PathEscape(args[0]),
		map[string]bool{"enabled": enabled}, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("update failed (status %d): %s", status, strings.TrimSpace(string(body)))
	}
	fmt.Printf("Route %sd.\n", verb)
	return nil
}

func cmdIdentitiesList() error {
	username, err := cliUsername()
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodGet, "/v1/partners/"+url.PathEscape(username)+"/identity-links", nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("list failed (status %d): %s", status, string(body))
	}
	var resp map[string]any
	_ = json.Unmarshal(body, &resp)
	ids, _ := resp["identities"].([]any)
	if len(ids) == 0 {
		fmt.Println("No identity links configured.")
		return nil
	}
	for _, i := range ids {
		row, _ := i.(map[string]any)
		printIdentity(row)
	}
	return nil
}

// identityStates are the words for the states a link is listed in.
var identityStates = map[string]string{
	"proven":     "proven",
	"not_proven": "not proven",
	"waiting":    "waiting",
	"held":       "already proven by another member",
}

func printIdentity(row map[string]any) {
	adapter, _ := row["adapter"].(string)
	state, _ := row["state"].(string)
	name, _ := row["integration_name"].(string)
	integration, _ := row["integration_id"].(string)
	line := fmt.Sprintf("  - %s  %s  %s  [%s]", adapter, row["address"], row["identity_id"], identityStates[state])
	if name != "" {
		line += "  via " + name
	}
	if adapter != "email" && integration == "" && state != "proven" {
		line += "  (remove it and link again)"
	}
	fmt.Println(line)
}

func cmdIdentityLink(args []string) error {
	const usage = "usage: collective channels link -adapter <email|slack|github|jira> -address <addr> [-integration <id>]"
	fs := flag.NewFlagSet("channels link", flag.ContinueOnError)
	adapter := fs.String("adapter", "", "adapter: email | slack | github | jira")
	address := fs.String("address", "", "address (email / slack user id / github login / jira account id)")
	integration := fs.String("integration", "", "integration the handle is in, not for email (see: collective channels carriers)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *adapter == "" || *address == "" {
		return fmt.Errorf("%s", usage)
	}
	if *adapter != "email" && *integration == "" {
		return fmt.Errorf("-integration is needed for %s; list the choices with: collective channels carriers -adapter %s", *adapter, *adapter)
	}
	username, err := cliUsername()
	if err != nil {
		return err
	}
	req := map[string]string{"adapter": *adapter, "address": *address}
	if *integration != "" {
		req["integration_id"] = *integration
	}
	body, status, err := regCall(http.MethodPost, "/v1/partners/"+url.PathEscape(username)+"/identity-links", req, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("link failed (status %d): %s", status, refusalReason(body))
	}
	var resp map[string]any
	_ = json.Unmarshal(body, &resp)
	fmt.Printf("Linked %s identity: %s\n", *adapter, resp["identity_id"])
	fmt.Printf("It counts once proven: collective channels prove %s\n", resp["identity_id"])
	return nil
}

// cmdIdentityProve asks for a code or a line for one link, or, with -code,
// confirms the code that was sent to the handle.
func cmdIdentityProve(args []string) error {
	const usage = "usage: collective channels prove <identity_id> [-code <code>]"
	fs := flag.NewFlagSet("channels prove", flag.ContinueOnError)
	code := fs.String("code", "", "the code that was sent to the handle")
	ids, err := parseArgs(fs, args, 1, 1, usage)
	if err != nil {
		return err
	}
	path := "/v1/identity-links/" + url.PathEscape(ids[0]) + "/proof"
	var req any
	if *code != "" {
		path, req = path+"/confirm", map[string]string{"code": *code}
	}
	body, status, err := gwCall(http.MethodPost, path, req)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("prove failed (status %d): %s", status, refusalReason(body))
	}
	if *code != "" {
		fmt.Println("Proven.")
		return nil
	}
	var resp map[string]string
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("prove failed: unreadable answer: %w", err)
	}
	if resp["method"] == "comment" {
		fmt.Println("Post this line as a new comment, from the linked account, on a GitHub issue or discussion,")
		fmt.Println("or a Jira issue, that the integration covers. The line must be the whole comment.")
		fmt.Printf("\n  %s\n\n", resp["line"])
		fmt.Printf("It works until %s. Then check: collective channels identities\n", resp["expires_at"])
		return nil
	}
	fmt.Printf("A code was sent to the handle. It works until %s.\n", resp["expires_at"])
	fmt.Printf("Confirm it: collective channels prove %s -code <code>\n", ids[0])
	return nil
}

// refusalReason is the reason a service gave, or its whole answer.
func refusalReason(body []byte) string {
	var env struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(body, &env) == nil && env.Reason != "" {
		return env.Reason
	}
	return strings.TrimSpace(string(body))
}

func cmdIdentityUnlink(args []string) error {
	args, err := plainArgs("channels unlink", args, 1, 1, "usage: collective channels unlink <identity_id>")
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodDelete, "/v1/identity-links/"+url.PathEscape(args[0]), nil, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("unlink failed (status %d): %s", status, strings.TrimSpace(string(body)))
	}
	fmt.Println("Unlinked.")
	return nil
}
