// embed.go — the metered Embed call (RAG wave 1, collective #991). One entry
// point for every caller that needs vectors: it resolves the catalogue model
// (capability 'embeddings'), resolves whose key pays on the ADR-0119 ladder,
// dispatches to the vendor adapter, checks the vector width against the
// catalogue, and records the spend as an llm.usage ledger event stamped with
// key_source (ADR-0117/0118/0119).
package main

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const embeddingCapability = "embeddings"

// embedMetered embeds inputs with the catalogue model (vendor, model) for the
// caller in collectiveID. The result has one vector per input, each exactly
// the catalogue's width. A retired model still embeds: retirement hides it from
// pickers but never blocks dispatch (ADR-0149), and an index built with it
// must keep answering queries.
func (s *server) embedMetered(ctx context.Context, collectiveID, callerID, vendor, model string, inputs []string) (*EmbedResponse, error) {
	if s.llmDispatch == nil {
		return nil, errors.New("embed: no model catalogue configured")
	}
	m, found, err := s.llmDispatch.GetLLMModelByVendorModel(ctx, vendor, model)
	if err != nil {
		return nil, fmt.Errorf("embed: catalogue lookup: %w", err)
	}
	if !found || m.Capability != embeddingCapability || m.Dimensions <= 0 {
		return nil, fmt.Errorf("embed: %s/%s is not an embedding model in the catalogue", vendor, model)
	}
	apiKey, keySource := s.resolveLLMKeyForVendor(ctx, collectiveID, callerID, m.Vendor)
	if !s.llm.canCall(m.Vendor, apiKey) {
		return nil, fmt.Errorf("embed: no working %s API key is configured for this caller", m.Vendor)
	}
	resp, err := s.llm.embed(ctx, m.Vendor, EmbedRequest{Model: m.Model, APIKey: apiKey, Inputs: inputs})
	if err != nil {
		return nil, err
	}
	for i, v := range resp.Vectors {
		if len(v) != m.Dimensions {
			return nil, fmt.Errorf("embed: %s/%s returned a vector of width %d for input %d; the catalogue says %d", m.Vendor, m.Model, len(v), i, m.Dimensions)
		}
	}
	resp.KeySource = keySource
	// Meter under the catalogue model id, not the vendor's echoed snapshot, so
	// the price book matches exactly. No agent: the ledger row's agent/owner
	// are NULL/caller, as for concierge spend (ADR-0117 §5).
	s.emitLLMUsage(ctx, collectiveID, "", registryAgent{}, callerID, time.Now().UTC().Format(time.RFC3339Nano), &LLMResponse{
		Vendor:    m.Vendor,
		Model:     m.Model,
		KeySource: keySource,
		Tokens:    LLMTokenUsage{Input: resp.InputTokens, Total: resp.InputTokens},
	})
	return resp, nil
}
