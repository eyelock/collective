// EscalateEngagementTokenStore — the propose/confirm state for
// escalate_engagement (#569, ADR-0170 candidate backlog). Same shape and
// rationale as WorkspaceDefaultsTokenStore/ProfileEditTokenStore: a
// process-level map held by the long-running collective-mcp host, not
// per-request or per-conversation state. A propose call mints a
// short-lived, single-use token holding the exact escalation that was
// shown to the Partner as a diff card; a confirm call redeems it. Losing
// the token (process restart, replica failover, TTL expiry) just means
// "that offer's gone, ask again" — the same acceptable failure mode
// ADR-0167/ADR-0170 accepted for their own state.
//
// Unlike the self-mutation stores this mirrors, the patch held here can
// name a target agent NOT owned by the token's partner (that's the whole
// point of escalate_engagement) — ownership is validated at propose time
// by routes_escalate_engagement.ts, not here; this store only guards
// against replay/cross-partner-redemption of the token itself, exactly
// like its siblings.
import { randomUUID } from "node:crypto";

export type EscalateEngagementPatch = {
  target_level?: string;
  agent_id?: string;
  topic?: string;
  text?: string;
  use_case?: string;
  expected_value?: string;
  source_kind?: string;
  source_id?: string;
};

type Entry = {
  partnerId: string;
  patch: EscalateEngagementPatch;
  expiresAt: number;
};

const TTL_MS = 5 * 60 * 1000;

export class EscalateEngagementTokenStore {
  private store = new Map<string, Entry>();

  // issue mints a new token for this exact patch, scoped to the partner who
  // proposed it — consume() below refuses to redeem it for anyone else.
  issue(partnerId: string, patch: EscalateEngagementPatch): string {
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
  consume(
    token: string,
    partnerId: string,
  ): EscalateEngagementPatch | undefined {
    const entry = this.store.get(token);
    this.store.delete(token);
    if (!entry) return undefined;
    if (Date.now() > entry.expiresAt) return undefined;
    if (entry.partnerId !== partnerId) return undefined;
    return entry.patch;
  }
}
