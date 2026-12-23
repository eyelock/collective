// GrantAgentAclTokenStore — the propose/confirm state for grant_agent_acl
// (#571, ADR-0170 candidate backlog, closing open question 5). Same shape
// and rationale as InviteOrAssignRoleTokenStore/EscalateEngagementTokenStore:
// a process-level map held by the long-running collective-mcp host. A
// propose call mints a short-lived, single-use token holding the exact
// (agent_id, subject, level, reason) that was shown to the Partner as a
// diff; a confirm call redeems it. Losing the token (process restart,
// replica failover, TTL expiry) just means "that offer's gone, ask again" —
// the same acceptable failure mode ADR-0167/ADR-0170 accepted for their own
// state.
import { randomUUID } from "node:crypto";

export type GrantAgentAclPatch = {
  agent_name?: string;
  subject_type?: string;
  partner_username?: string;
  level?: string;
  reason?: string;
  // agent_id/subject are internal round-trip values the propose route
  // attaches after resolving agent_name/partner_username — never accepted
  // directly from a chat-supplied patch (see routes_grant_agent_acl.ts).
  agent_id?: string;
  subject?: string;
};

type Entry = {
  partnerId: string;
  patch: GrantAgentAclPatch;
  expiresAt: number;
};

const TTL_MS = 5 * 60 * 1000;

export class GrantAgentAclTokenStore {
  private store = new Map<string, Entry>();

  // issue mints a new token for this exact patch, scoped to the partner who
  // proposed it — consume() below refuses to redeem it for anyone else.
  issue(partnerId: string, patch: GrantAgentAclPatch): string {
    const token = randomUUID();
    this.store.set(token, {
      partnerId,
      patch,
      expiresAt: Date.now() + TTL_MS,
    });
    return token;
  }

  // consume is single-use: the token is deleted on the first lookup
  // regardless of outcome, so a leaked or guessed token can't be replayed by
  // retrying with a different partnerId.
  consume(token: string, partnerId: string): GrantAgentAclPatch | undefined {
    const entry = this.store.get(token);
    this.store.delete(token);
    if (!entry) return undefined;
    if (Date.now() > entry.expiresAt) return undefined;
    if (entry.partnerId !== partnerId) return undefined;
    return entry.patch;
  }
}
