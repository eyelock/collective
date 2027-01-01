// ProposalStore — the propose/confirm state of run_evals and save_skill_draft,
// with the same rules as the other confirm tools: a token lasts 5 minutes,
// works once, and only for the Partner who proposed. Held in the adapter's
// process, so a restart loses it.
import { randomUUID } from "node:crypto";

const TTL_MS = 5 * 60 * 1000;

export class ProposalStore {
  private store = new Map<
    string,
    { partnerId: string; patch: Record<string, unknown>; expiresAt: number }
  >();

  issue(partnerId: string, patch: Record<string, unknown>): string {
    const token = randomUUID();
    this.store.set(token, { partnerId, patch, expiresAt: Date.now() + TTL_MS });
    return token;
  }

  // consume deletes on the first lookup whatever the outcome.
  consume(
    token: string,
    partnerId: string,
  ): Record<string, unknown> | undefined {
    const entry = this.store.get(token);
    this.store.delete(token);
    if (!entry || Date.now() > entry.expiresAt) return undefined;
    if (entry.partnerId !== partnerId) return undefined;
    return entry.patch;
  }
}
