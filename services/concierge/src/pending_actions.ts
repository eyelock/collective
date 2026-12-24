// pending_actions.ts — the Concierge's own actions waiting for the Partner.
//
// A tool with an effect outside the conversation is never run by the model.
// The exact call is held here and shown on a confirmation card; confirming it
// runs that stored call, so what is sent is what was shown. In memory with a
// short TTL, like the confirm tokens of the propose tools.
import { randomUUID } from "node:crypto";

export const PENDING_ACTION_TTL_MS = 10 * 60 * 1000;

export interface PendingAction {
  partnerId: string;
  tool: string;
  args: Record<string, unknown>;
}

export class PendingActionStore {
  private readonly entries = new Map<
    string,
    PendingAction & { expiresAt: number }
  >();

  constructor(private readonly ttlMs: number = PENDING_ACTION_TTL_MS) {}

  put(action: PendingAction): string {
    const now = Date.now();
    for (const [token, entry] of this.entries) {
      if (entry.expiresAt <= now) this.entries.delete(token);
    }
    const token = randomUUID();
    this.entries.set(token, { ...action, expiresAt: now + this.ttlMs });
    return token;
  }

  // take returns the action once, and only to the Partner it was shown to.
  take(token: string, partnerId: string): PendingAction | undefined {
    const entry = this.entries.get(token);
    if (!entry || entry.partnerId !== partnerId) return undefined;
    this.entries.delete(token);
    return entry.expiresAt > Date.now() ? entry : undefined;
  }
}
