// Pure assembly of the YNH marketplace/bundle shapes, extracted from the C5
// handlers so the (non-trivial, contract-bearing) JSON construction can be
// unit-tested without a database.
package main

import (
	"net"
	"net/url"
	"strings"
	"time"
)

const ynhPluginSchema = "https://eyelock.github.io/ynh/schema/plugin.schema.json"

// collectivePublicBase rewrites the registry's primary public base
// (REGISTRY_PUBLIC_URL, e.g. https://c0.collectives.eyelock.net) onto the given
// collective's host, so marketplace/bundle URLs for a c1 agent read c1's host —
// not the primary (c0) host baked into the scalar field. This is the registry
// twin of the web's publicBaseFor/gatewayBaseFor host-swap (the recurring
// #216/#274 leak). render-config lays hosts out as <slug>.<INSTALLATION_DOMAIN>,
// so swapping the first DNS label with the slug yields the per-collective host;
// scheme + port are preserved. Dev hosts without a subdomain (e.g. localhost) and
// unparseable inputs are returned unchanged.
func collectivePublicBase(baseURL, slug string) string {
	base := strings.TrimRight(baseURL, "/")
	if slug == "" {
		return base
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return base
	}
	host := u.Hostname()
	dot := strings.IndexByte(host, '.')
	if dot <= 0 { // no subdomain (localhost, bare host) — nothing to swap
		return base
	}
	newHost := slug + host[dot:]
	if port := u.Port(); port != "" {
		newHost = net.JoinHostPort(newHost, port)
	}
	u.Host = newHost
	return strings.TrimRight(u.String(), "/")
}

// bundleURL is the public URL of an agent's downloadable bundle.
func bundleURL(baseURL, agentID string) string {
	return baseURL + "/v1/agents/" + agentID + "/bundle"
}

// buildBundle assembles the YNH plugin.json shape for a published agent from
// its metadata. withPrompt adds the system prompt; without it the key is left
// out, so that it never reads as "none set".
func buildBundle(b bundleRow, withPrompt bool, agentID, baseURL string) map[string]any {
	behaviour := map[string]any{
		"response_field": b.ResponseField,
		"classification": b.Classification,
	}
	if withPrompt {
		behaviour["system_prompt"] = b.SystemPrompt
	}
	return map[string]any{
		"$schema":     ynhPluginSchema,
		"name":        b.Name,
		"version":     "1.0.0",
		"description": b.Description,
		"author":      map[string]string{"name": b.OwnerUsername, "url": baseURL + "/v1/partners/" + b.OwnerUsername},
		"collective_agent": map[string]any{
			"origin": map[string]any{
				"collective_url":  baseURL,
				"collective_slug": b.CollectiveSlug,
				"agent_id":        agentID,
				"owner_username":  b.OwnerUsername,
				"published_at":    b.PublishedAt.UTC().Format(time.RFC3339),
			},
			"behaviour": behaviour,
		},
	}
}

// buildMarketplaceEntries projects publication rows into the marketplace
// listing shape.
func buildMarketplaceEntries(rows []marketplaceRow, baseURL string) []map[string]any {
	out := []map[string]any{}
	for _, m := range rows {
		out = append(out, map[string]any{
			"name":           m.OwnerUsername + "/" + m.Name,
			"source":         bundleURL(baseURL, m.AgentID),
			"description":    m.Description,
			"published_at":   m.PublishedAt.UTC().Format(time.RFC3339),
			"owner_username": m.OwnerUsername,
		})
	}
	return out
}
