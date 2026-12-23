// resolveServiceUrls picks the addresses collective-mcp uses for its own
// server-to-server calls to concierge and meter. collective-mcp runs INSIDE the
// service mesh, so it must reach peers by their INTERNAL *_URL: the public edge
// routes /v1/* to the gateway, which has no concierge BFF routes (discover,
// probe, broker), so a *_PUBLIC_URL here returns a plain-text 404 (ADR-0113,
// amends ADR-0155). *_PUBLIC_URL is kept only as a defensive fallback. Contrast
// mcp-stdio, which runs OUTSIDE the mesh and correctly prefers *_PUBLIC_URL.
export function resolveServiceUrls(env: Record<string, string | undefined>): {
  conciergeUrl: string;
  meterUrl: string;
} {
  return {
    conciergeUrl:
      env.CONCIERGE_URL ?? env.CONCIERGE_PUBLIC_URL ?? "http://localhost:7200",
    meterUrl: env.METER_URL ?? env.METER_PUBLIC_URL ?? "http://localhost:7300",
  };
}

export type NotifyPayload =
  | { type: "notification"; partner_id: string }
  | { type: "inbox"; partner_id: string }
  | { type: "request"; partner_id: string }
  | { type: "discussion_message"; discussion_id: string };

export function resourceUriForPayload(payload: NotifyPayload): string | null {
  switch (payload.type) {
    case "notification":
      return "collective://notifications";
    case "inbox":
      return "collective://inbox";
    case "request":
      return "collective://requests";
    case "discussion_message":
      return `collective://forums/discussions/${payload.discussion_id}`;
    default:
      return null;
  }
}
