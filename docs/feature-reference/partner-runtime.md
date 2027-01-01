# Tutorial 27: Partner-hosted runtimes — your agent, your infrastructure

Until now every agent ran *inside* the Collective: a canned response or an LLM call the gateway makes on your behalf. Phase 3 opens the other door. A Partner can host the agent on **their own infrastructure** and have the gateway dispatch interactions to it over HTTP — without ever handing the Partner a user's credentials.

The trick is the **call-token** ([ADR-0026](../architecture/adr/0026-call-token-not-jwt-forwarding-for-partner-hosted-runtimes.md)): a short-lived, collective-signed assertion of *who is calling*, that the Partner runtime verifies against the collective's published JWKS. No shared secret, no forwarded Keycloak JWT, no per-Partner onboarding. This tutorial walks the round-trip end to end, using `mock-runtime` — a tiny stand-in that does exactly what a real Partner runtime would: verify the token, then answer.

## The flow

```
1. Register: an agent gets a runtime_url (empty = local path; set = Partner-hosted).

2. Interact: Kai calls the agent through the gateway as usual.

3. Dispatch (the gateway):
   resolve agent + ACL (unchanged) →
   runtime_url set? →
     mint a call-token:
       iss = this collective, aud = <runtime_url>/v1/invoke, ttl 60s
       claims: collective_id, caller_partner_id, agent_id, engagement_level
     POST <runtime_url>/v1/invoke  (Authorization: Bearer <call-token>)

4. Verify (the Partner runtime):
   fetch the collective's JWKS (/v1/.well-known/jwks.json) →
   verify signature + issuer + audience + expiry →
   run the agent → return {status, result, usage, safeguards}

5. Record (the gateway):
   map the runtime's status into the interaction →
   record usage (model/tokens/cost/duration) like the local path →
   attach the gateway's authoritative safeguards envelope (FR35/36/37).
```

Who mints? **Only the gateway** ([ADR-0032](../architecture/adr/0032-collective-signing-key-and-call-token-minting.md)). Everyone else only verifies. A leaked call-token is good for ≤60s against one endpoint — not a standing credential.

## Walkthrough

Agent Setup tab: description, system prompt, model, visibility, scheduling front desk and runtime settings.

![Agent Setup tab: description, system prompt, model, visibility, scheduling front desk and runtime settings](images/partner-runtime-runtime.png)

### 1. Register an agent with a runtime_url

`runtime_url` is owner metadata on the agent, alongside `system_prompt` and `response_field`. Set it and the gateway dispatches there; leave it empty and nothing changes — the local/concierge path still runs. Only those who can edit the agent can read the address back; other members see that it is `hosted`, not where.

The gateway connects only to a public address, unless the installation lists the runtime's host in
[`OUTBOUND_ALLOWED_HOSTS`](../runbooks/lifecycle/secrets-setup.md).

```bash
source tests/e2e/lib.sh   # from the repository root; defines acquire_token
SAM_TOKEN=$(acquire_token sam dev)
curl -s -X POST http://localhost:7101/v1/workspaces/sam/agents \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"runtime-echo","description":"Partner-hosted echo agent",
       "response_field":"answer","runtime_url":"http://localhost:7600"}'
```

The URL must be a well-formed `http(s)` URL — the registry rejects anything else at create time. Then open it up so Kai can reach it:

```bash
AGENT_ID=...   # from the create response
curl -s -X PUT http://localhost:7101/v1/agents/$AGENT_ID/acls \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"acls":[{"subject":"open","level":"full"}]}'
```

### 2. Interact — exactly as you would with any agent

Nothing in the call surface changes. The dispatch decision is the gateway's.

```bash
KAI_TOKEN=$(acquire_token kai dev)
curl -s -X POST http://localhost:7100/v1/interactions \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$AGENT_ID\",\"engagement_level\":\"assistant\",
       \"payload\":{\"query\":\"hello runtime\"}}"
```

The response comes back from the mock runtime:

```json
{
  "status": "ok",
  "result": {
    "answer": "Hello from the Partner-hosted mock runtime. I verified the call-token minted for partner 00000000-0000-0000-0000-000000000001.",
    "model": "mock-runtime/echo-1",
    "tokens": {"input_tokens": 12, "output_tokens": 24, "total_tokens": 36},
    "cost_usd": 0.0003, "duration_ms": 7,
    "runtime_safeguards": { "...": "the runtime's self-attested safeguards" }
  },
  "safeguards": { "ai_declaration": "…", "...": "the gateway's authoritative envelope" }
}
```

The `answer` text is the proof: the mock **only** responds after `VerifyCallToken` succeeds, and it echoes the verified caller partner from the token claims. If the signature, audience, or expiry didn't check out, you'd have gotten a `denied:partner_auth` status instead.

### 3. What got recorded

The `model`/`tokens` land in the interaction's response payload exactly as the local LLM path records them, so the meter and billing need no special case:

```bash
make psql
SELECT agent_id, status FROM interactions WHERE agent_id = '<AGENT_ID>';
SELECT interaction_count FROM usage_aggregates
  WHERE caller_partner = '00000000-0000-0000-0000-000000000001' AND agent_id = '<AGENT_ID>';
```

## Why a call-token, not the user's JWT

Forwarding the caller's Keycloak JWT would let a Partner runtime act *as* the user against anything that token permits — including the gateway. The caller never consented to that. The call-token instead asserts identity for **one call, one audience, ≤60s** — and the Partner verifies it the same way they'd verify any third-party-signed token, with no integration into our IdP. See [ADR-0026](../architecture/adr/0026-call-token-not-jwt-forwarding-for-partner-hosted-runtimes.md) for the full rationale and the alternatives (JWT forwarding, static credentials, mTLS) we rejected.

## Safety is still a Gateway Behaviour

A Partner-hosted agent can't opt out of the safety envelope. The contract *requires* the runtime to return its own `safeguards` block — the gateway downgrades a safeguard-less success to `error` (FR35/36/37) — and on top of that the gateway attaches its **own** authoritative envelope (AI declaration, disclaimer, attribution, escalation) just as it does for local agents. The runtime's self-attestation is surfaced as `runtime_safeguards` for transparency; it never replaces the gateway's.

## The mock runtime

`services/mock-runtime` is the verifier half of the contract in ~150 lines: prime the gateway's JWKS at startup (fail closed if unreachable), verify each call-token against it, return a canned response with safeguards. It's the E2E stand-in for a real Partner runtime and a faithful reference for what one must do. Run the full round-trip:

```bash
make test-e2e-27
```

---

**Related:** [ADR-0038](../architecture/adr/0038-partner-runtime-dispatch-and-inbound-call-token.md) records the dispatch + registration design (and the inbound-dispatch resolution it shares the call-token mechanism with). The same signing key that powers this path also closed the inbound-channel dispatch caveat from [Tutorial 20](./inbound-channels.md).
