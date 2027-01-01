// Billing cost-distribution verbs — CLI parity for the billing slice
// (FR46, ADR-0033/0037, true cost ADR-0118). The web + HTTP surface already exist
// (Tutorial 17); these verbs bring the same operations to the CLI.
//
//	collective billing policy
//	collective billing policy set -method <even|usage_proportional|agent_owner>
//	    [-markup <float>] [-collective-key-markup <float>] [-partner-key-markup <float>]
//	    [-concierge-allocation <even|per_caller>] [-currency <USD>]
//	collective billing distribution [-since YYYY-MM-DD]
//
// Distribution sums real cost (Σ computed_cost) — each key_source bills at its
// markup (platform=markup, collective/partner default 0). The policy lives at the
// registry (its domain owner) — collective_id rides on the JWT, never the URL
// (ADR-0021). The distribution is a live read against the meter (ADR-0037). All
// forward the cached JWT; the services enforce the billing permission slugs
// (billing:read to view, billing:configure to set — ADR-0015/0033). The CLI just
// sends the request.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"net/url"
)

// cmdBilling is the sub-dispatcher for `collective billing <verb>`.
func cmdBilling(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("billing: missing subcommand (policy|distribution)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "policy":
		return cmdBillingPolicy(rest)
	case "distribution":
		return cmdBillingDistribution(rest)
	default:
		return fmt.Errorf("billing: unknown subcommand %q", sub)
	}
}

// cmdBillingPolicy reads the policy (`billing policy`) or, with the `set`
// keyword, configures it (`billing policy set …`).
func cmdBillingPolicy(args []string) error {
	if len(args) > 0 && args[0] == "set" {
		return cmdBillingPolicySet(args[1:])
	}
	if err := noArgs("billing policy", args); err != nil {
		return err
	}
	body, status, err := regCall(http.MethodGet, "/v1/billing/policy", nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

// cmdBillingPolicySet PUTs the cost-distribution policy. The registry validates
// the method + markups and gates the write on billing:configure.
func cmdBillingPolicySet(args []string) error {
	fs := flag.NewFlagSet("billing policy set", flag.ContinueOnError)
	method := fs.String("method", "", "distribution method: even|usage_proportional|agent_owner (required)")
	markup := fs.Float64("markup", 1.0, "platform-key markup multiplier (1.0 = pass-through cost-sharing)")
	collectiveKeyMarkup := fs.Float64("collective-key-markup", 0, "markup on collective shared-key usage (0 = not re-billed)")
	partnerKeyMarkup := fs.Float64("partner-key-markup", 0, "markup on partner BYOK usage (0 = not re-billed)")
	concierge := fs.String("concierge-allocation", "even", "concierge-cost allocation: even|per_caller")
	currency := fs.String("currency", "USD", "ISO currency code")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *method == "" {
		return fmt.Errorf("billing policy set: -method is required (even|usage_proportional|agent_owner)")
	}
	body, status, err := regCall(http.MethodPut, "/v1/billing/policy", map[string]any{
		"method":                    *method,
		"markup_multiplier":         *markup,
		"collective_key_markup":     *collectiveKeyMarkup,
		"partner_key_markup":        *partnerKeyMarkup,
		"concierge_cost_allocation": *concierge,
		"currency":                  *currency,
	}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

// cmdBillingDistribution reads the live per-Partner cost split from the meter
// (billing:read). Cost is summed on every request from the llm_usage ledger
// (Σ computed_cost, ADR-0118) — true money, not the retired interaction proxy.
func cmdBillingDistribution(args []string) error {
	fs := flag.NewFlagSet("billing distribution", flag.ContinueOnError)
	since := fs.String("since", "", "only count usage on/after this date (YYYY-MM-DD)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	u := meterURL() + "/v1/usage/distribution"
	if *since != "" {
		u += "?" + url.Values{"since": {*since}}.Encode()
	}
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doAndPrint(req)
}
