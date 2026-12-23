// WorkspaceDefaultsTokenStore — the propose/confirm state for
// set_workspace_defaults (ADR-0170 candidate backlog, #568). Same shape and
// rationale as ProfileEditTokenStore (profile_edit_tokens.ts): a process-level
// map held by the long-running collective-mcp host, not per-request or
// per-conversation state. A propose call mints a short-lived, single-use
// token holding the exact patch that was shown to the Partner as a diff; a
// confirm call redeems it. Losing the token (process restart, replica
// failover, TTL expiry) just means "that offer's gone, ask again" — the same
// acceptable failure mode ADR-0167/ADR-0170 accepted for their own state.
//
// mcp-stdio doesn't wire a shared instance through at all (tools.ts falls
// back to a throwaway store scoped to that process's own session) — propose
// and confirm both still work there since one mcp-stdio process serves a
// whole conversation, but a token can't survive that process being
// restarted, which is fine: same "ask again" failure mode as above.
import { randomUUID } from "node:crypto";

export type WorkspaceDefaultsPatch = {
  timezone?: string;
  default_engagement_level?: string;
};

type Entry = {
  partnerId: string;
  patch: WorkspaceDefaultsPatch;
  expiresAt: number;
};

const TTL_MS = 5 * 60 * 1000;

export class WorkspaceDefaultsTokenStore {
  private store = new Map<string, Entry>();

  // issue mints a new token for this exact patch, scoped to the partner who
  // proposed it — consume() below refuses to redeem it for anyone else.
  issue(partnerId: string, patch: WorkspaceDefaultsPatch): string {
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
  ): WorkspaceDefaultsPatch | undefined {
    const entry = this.store.get(token);
    this.store.delete(token);
    if (!entry) return undefined;
    if (Date.now() > entry.expiresAt) return undefined;
    if (entry.partnerId !== partnerId) return undefined;
    return entry.patch;
  }
}
