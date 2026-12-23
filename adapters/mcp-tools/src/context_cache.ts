// MyContextCache — a process-level TTL cache for my_context results
// (ADR-0167 §3). Deliberately NOT per-request or per-conversation: it's
// constructed once by the long-running host process (adapters/collective-mcp)
// and shared across every session and tool call that process serves, keyed
// by partner (+ area). A repeat call within the Partner's configured TTL
// window is served from here instead of re-querying the backend services —
// this also covers the same-turn double-call case for free, with no
// separate dedupe mechanism needed.
//
// mcp-stdio (a short-lived, one-shot process) simply never constructs one —
// the my_context tool always fetches fresh there, which is correct since a
// fresh process has no state worth caching anyway.
type Entry = { value: unknown; expiresAt: number };

export class MyContextCache {
  private store = new Map<string, Entry>();

  get(key: string): unknown | undefined {
    const entry = this.store.get(key);
    if (!entry) return undefined;
    if (Date.now() > entry.expiresAt) {
      this.store.delete(key);
      return undefined;
    }
    return entry.value;
  }

  // ttlSeconds <= 0 means the Partner has tuned caching off — store nothing.
  set(key: string, value: unknown, ttlSeconds: number): void {
    if (ttlSeconds <= 0) return;
    this.store.set(key, { value, expiresAt: Date.now() + ttlSeconds * 1000 });
  }
}
