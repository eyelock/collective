# ADR-0198 — An access token that only runs evals

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2027-01-01
**Builds on:** ADR-0062 (access tokens), ADR-0177 section 7 (the agent eval routes), ADR-0156 §4 (who pays and the estimate)
**Supersedes:** —
**Superseded by:** —

---

## Context

A CI job or a script needs to run evals. The gateway takes only sign-ins: a Keycloak token or a member session, each of which can do everything its member can. Access tokens (ADR-0062) opened the skills git address only, and their scope was stored but never checked: any text was accepted.

## Decision

1. **A scope, `evals:run`, on the access tokens that exist.** It needs an end date at most 90 days ahead. A new token's scope must be `workspace:read` (the default), `workspace:write` or `evals:run`.
2. **It opens eight gateway routes:** for a skill and for an agent, get the estimate, start a run, list the runs and read a run. It reads and changes no suite, skill or agent.
3. **The scope is checked in both directions.** The git address refuses an `evals:run` token. The eval routes refuse every other scope. Tokens made before scopes were checked keep working on the git address. The migration moves one whose text was already `evals:run` to `workspace:read`, so it opens no eval route.
4. **A wrapper on those routes only,** not the shared sign-in check, which does not know these tokens. A new route is closed to them unless it is wrapped on purpose, and a test holds the list.
5. **The registry checks the token** on an internal route, with the token in the body, on every request: it has an end date that has not passed and is not more than 90 days after the token was made, and its member is active. Nothing is cached.
6. **The request then runs as the member,** on a sign-in the gateway makes for five minutes and never returns. The member must still be able to run that skill's or agent's evals, for reading runs too.
7. **A run started with the token must state `max_cost_usd`.** The gateway refuses it otherwise.
8. **The run keeps the token's id and name,** shown on the run, also after the token is revoked.

## Consequences

- **Accepted risk.** A person who steals the token can start runs until it ends or is revoked, and spend the payer's money. They can also read what a run stores: the answers and a copy of the agent's prompt. The maximum cost does not stop the spending, because the caller states it, and it is compared with the estimate only. No spending cap is built (ADR-0184 is only proposed).
- A token belongs to its member, not to a workspace: it runs the evals of every skill and agent that member may run.
- A run that has started is not stopped by revoking the token.
- The token does not work over MCP. A coding agent uses its member's sign-in.
- A request with a scope of any other text, which was accepted before, now makes no token.

## Alternatives considered

- **Letting the shared sign-in check accept the token and refusing it route by route.** One missed route would give a stolen token the whole account.
- **A member session as the CI credential.** It can do everything its member can.
