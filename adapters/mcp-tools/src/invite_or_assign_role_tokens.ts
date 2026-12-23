// InviteOrAssignRoleTokenStore — the propose/confirm state for
// invite_or_assign_role (#570, ADR-0170 candidate backlog). Same shape and
// rationale as EscalateEngagementTokenStore/WorkspaceDefaultsTokenStore: a
// process-level map held by the long-running collective-mcp host. A propose
// call mints a short-lived, single-use token holding the exact patch that
// was shown to the Partner as a diff; a confirm call redeems it. Losing the
// token (process restart, replica failover, TTL expiry) just means "that
// offer's gone, ask again" — the same acceptable failure mode ADR-0167/
// ADR-0170 accepted for their own state.
import { randomUUID } from "node:crypto";

export type InviteOrAssignRolePatch = {
  action?: string;
  card_name?: string;
  username?: string;
  role_slug?: string;
  card_id?: string;
};

type Entry = {
  partnerId: string;
  patch: InviteOrAssignRolePatch;
  expiresAt: number;
};

const TTL_MS = 5 * 60 * 1000;

export class InviteOrAssignRoleTokenStore {
  private store = new Map<string, Entry>();

  // issue mints a new token for this exact patch, scoped to the partner who
  // proposed it — consume() below refuses to redeem it for anyone else.
  issue(partnerId: string, patch: InviteOrAssignRolePatch): string {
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
  ): InviteOrAssignRolePatch | undefined {
    const entry = this.store.get(token);
    this.store.delete(token);
    if (!entry) return undefined;
    if (Date.now() > entry.expiresAt) return undefined;
    if (entry.partnerId !== partnerId) return undefined;
    return entry.patch;
  }
}
