// channels.go — notification-routing CLI verbs (ADR-0122). Two primitives:
// delivery routes (outbound, via a carrier integration) and identity links
// (inbound attribution).
//
//	collective channels list                                              # delivery routes
//	collective channels carriers -adapter <email|slack>                   # carrier choices
//	collective channels add -adapter <email|slack> -carrier <id> -address <addr>
//	collective channels remove <route_id>
//	collective channels test <route_id>
//	collective channels enable|disable <route_id>
//	collective channels identities                                        # inbound identity links
//	collective channels link -adapter <email|slack|github> -address <addr>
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
		return fmt.Errorf("usage: collective channels {list|carriers|add|remove|test|enable|disable|identities|link|unlink}")
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case "list":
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
		return cmdIdentitiesList()
	case "link":
		return cmdIdentityLink(rest)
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
	adapter := fs.String("adapter", "", "adapter: email | slack")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *adapter == "" {
		return fmt.Errorf("usage: collective channels carriers -adapter <email|slack>")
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
	if err := fs.Parse(args); err != nil {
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
	if len(args) != 1 {
		return fmt.Errorf("usage: collective channels remove <route_id>")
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
	if len(args) != 1 {
		return fmt.Errorf("usage: collective channels test <route_id>")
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
	if len(args) != 1 {
		return fmt.Errorf("usage: collective channels %s <route_id>", verb)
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
		fmt.Printf("  - %s  %s  %s\n", row["adapter"], row["address"], row["identity_id"])
	}
	return nil
}

func cmdIdentityLink(args []string) error {
	fs := flag.NewFlagSet("channels link", flag.ContinueOnError)
	adapter := fs.String("adapter", "", "adapter: email | slack | github")
	address := fs.String("address", "", "address (email / slack user id / github login)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *adapter == "" || *address == "" {
		return fmt.Errorf("usage: collective channels link -adapter <email|slack|github> -address <addr>")
	}
	username, err := cliUsername()
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodPost, "/v1/partners/"+url.PathEscape(username)+"/identity-links",
		map[string]string{"adapter": *adapter, "address": *address}, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("link failed (status %d): %s", status, strings.TrimSpace(string(body)))
	}
	var resp map[string]any
	_ = json.Unmarshal(body, &resp)
	fmt.Printf("Linked %s identity: %s\n", *adapter, resp["identity_id"])
	return nil
}

func cmdIdentityUnlink(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: collective channels unlink <identity_id>")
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
