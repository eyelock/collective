// llm_server.go — the operator's own OpenAI-compatible model server
// (ADR-0119 amendment, collective #39). When OPENAI_API_BASE is set, that
// server stands in for the openai vendor on the gateway: the address and the
// key (if the server wants one) are operator settings, and a key a member or a
// collective saved for OpenAI is never sent to it.
package main

import (
	"fmt"
	"net/url"
	"strings"
)

// useOpenAIServer points the openai vendor at the server whose API base is base
// (as the OpenAI SDKs and the concierge read OPENAI_API_BASE, e.g.
// http://localhost:11434/v1). apiKey may be empty: the server is then called
// without an Authorization header.
func (c *LLMClient) useOpenAIServer(base, apiKey string) error {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(base), "/"))
	// Neither error echoes the value: an address may carry a password.
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("the model server address must be a full http or https URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("the model server address must not hold a user, password, query or fragment; put a key in OPENAI_API_KEY")
	}
	p := newOpenAIProvider(u.String()+"/chat/completions", c.HTTP)
	p.operator = true
	c.providers[openAIVendor] = p
	c.openAIServer, c.openAIServerKey = u.String(), strings.TrimSpace(apiKey)
	return nil
}

// operatorServes reports whether vendor's calls go to the operator's server.
func (c *LLMClient) operatorServes(vendor string) bool {
	return c != nil && c.openAIServer != "" && vendor == openAIVendor
}

// canCall reports whether a call to vendor can be made with apiKey: the hosted
// vendors need a key, the operator's server may not.
func (c *LLMClient) canCall(vendor, apiKey string) bool {
	return apiKey != "" || c.operatorServes(vendor)
}
