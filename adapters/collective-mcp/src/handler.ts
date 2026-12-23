import { type IncomingMessage, type ServerResponse } from "node:http";

export type AuthResult = { token: string; partnerId: string };

interface TransportLike {
  handleRequest(req: IncomingMessage, res: ServerResponse): Promise<void>;
}

export type SessionLike = { transport: TransportLike };

export interface HandlerConfig {
  baseUrl: string;
  oidcIssuer: string;
}

export interface HandlerDeps {
  validateToken: (req: IncomingMessage) => Promise<AuthResult | null>;
  getOrMakeSession: (auth: AuthResult, sessionId?: string) => SessionLike;
}

function send(res: ServerResponse, status: number, body: unknown): void {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(body));
}

export function createHttpHandler(
  config: HandlerConfig,
  deps: HandlerDeps,
): (req: IncomingMessage, res: ServerResponse) => Promise<void> {
  const { baseUrl, oidcIssuer } = config;
  const { validateToken, getOrMakeSession } = deps;

  const oauthMetadata = {
    issuer: oidcIssuer,
    authorization_endpoint: `${oidcIssuer}/protocol/openid-connect/auth`,
    token_endpoint: `${oidcIssuer}/protocol/openid-connect/token`,
    jwks_uri: `${oidcIssuer}/protocol/openid-connect/certs`,
    response_types_supported: ["code"],
    grant_types_supported: ["authorization_code", "refresh_token"],
    code_challenge_methods_supported: ["S256"],
  };

  return async (req, res) => {
    const url = new URL(req.url ?? "/", baseUrl);

    if (req.method === "GET" && url.pathname === "/health") {
      send(res, 200, { ok: true });
      return;
    }

    if (
      req.method === "GET" &&
      url.pathname === "/.well-known/oauth-authorization-server"
    ) {
      send(res, 200, oauthMetadata);
      return;
    }

    if (
      req.method === "GET" &&
      url.pathname === "/.well-known/oauth-protected-resource"
    ) {
      send(res, 200, {
        resource: baseUrl,
        authorization_servers: [oidcIssuer],
      });
      return;
    }

    if (url.pathname === "/mcp") {
      const auth = await validateToken(req);
      if (!auth) {
        res.writeHead(401, {
          "Content-Type": "application/json",
          "WWW-Authenticate": `Bearer realm="${oidcIssuer}", resource_metadata="${baseUrl}/.well-known/oauth-protected-resource"`,
        });
        res.end(
          JSON.stringify({ error: "missing or invalid Authorization header" }),
        );
        return;
      }

      const sessionId = req.headers["mcp-session-id"] as string | undefined;
      const session = getOrMakeSession(auth, sessionId);

      try {
        await session.transport.handleRequest(req, res);
      } catch (err) {
        console.error("MCP transport error", err);
        if (!res.headersSent) send(res, 500, { error: "internal error" });
      }
      return;
    }

    send(res, 404, { error: "not found" });
  };
}
