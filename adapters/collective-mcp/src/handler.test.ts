import { describe, it, expect, vi } from "vitest";
import {
  createServer,
  type Server,
  type IncomingMessage,
  type ServerResponse,
} from "node:http";
import {
  createHttpHandler,
  type AuthResult,
  type SessionLike,
} from "./handler.js";

const OIDC = "http://keycloak/realms/test";
const BASE_URL = "http://localhost:9999";

function makeSession(): SessionLike {
  return {
    transport: {
      handleRequest: vi.fn(
        async (_req: IncomingMessage, res: ServerResponse) => {
          res.writeHead(200, { "Content-Type": "application/json" });
          res.end("{}");
        },
      ),
    },
  };
}

async function startServer(opts: {
  validateToken?: (req: IncomingMessage) => Promise<AuthResult | null>;
  getOrMakeSession?: (auth: AuthResult, sessionId?: string) => SessionLike;
}): Promise<{ url: string; server: Server }> {
  const handler = createHttpHandler(
    { baseUrl: BASE_URL, oidcIssuer: OIDC },
    {
      validateToken: opts.validateToken ?? (() => Promise.resolve(null)),
      getOrMakeSession: opts.getOrMakeSession ?? (() => makeSession()),
    },
  );
  const server = createServer(handler);
  return new Promise((resolve) => {
    server.listen(0, () => {
      const addr = server.address() as { port: number };
      resolve({ url: `http://localhost:${addr.port}`, server });
    });
  });
}

// ── Health ────────────────────────────────────────────────────────────────

describe("GET /health", () => {
  it("returns 200 { ok: true }", async () => {
    const { url, server } = await startServer({});
    try {
      const res = await fetch(`${url}/health`);
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ ok: true });
    } finally {
      server.close();
    }
  });

  it("does not call validateToken", async () => {
    const validateToken = vi.fn(async () => null);
    const { url, server } = await startServer({ validateToken });
    try {
      await fetch(`${url}/health`);
      expect(validateToken).not.toHaveBeenCalled();
    } finally {
      server.close();
    }
  });
});

// ── OAuth metadata ─────────────────────────────────────────────────────────

describe("GET /.well-known/oauth-authorization-server", () => {
  it("returns 200 with OIDC endpoint fields", async () => {
    const { url, server } = await startServer({});
    try {
      const res = await fetch(`${url}/.well-known/oauth-authorization-server`);
      expect(res.status).toBe(200);
      const body = (await res.json()) as Record<string, unknown>;
      expect(body.issuer).toBe(OIDC);
      expect(body.token_endpoint).toBe(`${OIDC}/protocol/openid-connect/token`);
      expect(body.authorization_endpoint).toBe(
        `${OIDC}/protocol/openid-connect/auth`,
      );
      expect(body.jwks_uri).toBe(`${OIDC}/protocol/openid-connect/certs`);
    } finally {
      server.close();
    }
  });
});

describe("GET /.well-known/oauth-protected-resource", () => {
  it("returns resource + authorization_servers pointing at the OIDC issuer", async () => {
    const { url, server } = await startServer({});
    try {
      const res = await fetch(`${url}/.well-known/oauth-protected-resource`);
      expect(res.status).toBe(200);
      const body = (await res.json()) as Record<string, unknown>;
      expect(body.resource).toBe(BASE_URL);
      expect(body.authorization_servers).toContain(OIDC);
    } finally {
      server.close();
    }
  });
});

// ── /mcp auth guard ────────────────────────────────────────────────────────

describe("/mcp — unauthenticated", () => {
  it("returns 401 when no Authorization header is present", async () => {
    const { url, server } = await startServer({});
    try {
      const res = await fetch(`${url}/mcp`, { method: "POST", body: "{}" });
      expect(res.status).toBe(401);
    } finally {
      server.close();
    }
  });

  it("returns 401 when validateToken returns null", async () => {
    const { url, server } = await startServer({
      validateToken: async () => null,
    });
    try {
      const res = await fetch(`${url}/mcp`, {
        method: "POST",
        headers: { Authorization: "Bearer expired-token" },
        body: "{}",
      });
      expect(res.status).toBe(401);
    } finally {
      server.close();
    }
  });

  it("includes a WWW-Authenticate: Bearer header on 401", async () => {
    const { url, server } = await startServer({});
    try {
      const res = await fetch(`${url}/mcp`, { method: "POST", body: "{}" });
      expect(res.headers.get("www-authenticate")).toMatch(/^Bearer /);
    } finally {
      server.close();
    }
  });

  it("401 body names the error", async () => {
    const { url, server } = await startServer({});
    try {
      const res = await fetch(`${url}/mcp`, { method: "POST", body: "{}" });
      const body = (await res.json()) as Record<string, unknown>;
      expect(typeof body.error).toBe("string");
    } finally {
      server.close();
    }
  });
});

// ── /mcp authenticated ─────────────────────────────────────────────────────

describe("/mcp — authenticated", () => {
  it("delegates to transport.handleRequest on valid token", async () => {
    const handleRequest = vi.fn(
      async (_req: IncomingMessage, res: ServerResponse) => {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ jsonrpc: "2.0", id: 1 }));
      },
    );
    const { url, server } = await startServer({
      validateToken: async () => ({ token: "tok", partnerId: "p-1" }),
      getOrMakeSession: () => ({ transport: { handleRequest } }),
    });
    try {
      const res = await fetch(`${url}/mcp`, {
        method: "POST",
        headers: { Authorization: "Bearer tok" },
        body: "{}",
      });
      expect(res.status).toBe(200);
      expect(handleRequest).toHaveBeenCalledOnce();
    } finally {
      server.close();
    }
  });

  it("passes mcp-session-id header to getOrMakeSession", async () => {
    const getOrMakeSession = vi.fn((_auth: AuthResult, _sid?: string) =>
      makeSession(),
    );
    const { url, server } = await startServer({
      validateToken: async () => ({ token: "t", partnerId: "p-1" }),
      getOrMakeSession,
    });
    try {
      await fetch(`${url}/mcp`, {
        method: "POST",
        headers: {
          Authorization: "Bearer t",
          "mcp-session-id": "sess-abc",
        },
        body: "{}",
      });
      expect(getOrMakeSession).toHaveBeenCalledWith(
        { token: "t", partnerId: "p-1" },
        "sess-abc",
      );
    } finally {
      server.close();
    }
  });

  it("calls getOrMakeSession with undefined sessionId when header is absent", async () => {
    const getOrMakeSession = vi.fn((_auth: AuthResult, _sid?: string) =>
      makeSession(),
    );
    const { url, server } = await startServer({
      validateToken: async () => ({ token: "t", partnerId: "p-1" }),
      getOrMakeSession,
    });
    try {
      await fetch(`${url}/mcp`, {
        method: "POST",
        headers: { Authorization: "Bearer t" },
        body: "{}",
      });
      expect(getOrMakeSession).toHaveBeenCalledWith(
        { token: "t", partnerId: "p-1" },
        undefined,
      );
    } finally {
      server.close();
    }
  });

  it("returns 500 when transport.handleRequest throws", async () => {
    const { url, server } = await startServer({
      validateToken: async () => ({ token: "t", partnerId: "p-1" }),
      getOrMakeSession: () => ({
        transport: {
          handleRequest: async () => {
            throw new Error("transport exploded");
          },
        },
      }),
    });
    try {
      const res = await fetch(`${url}/mcp`, {
        method: "POST",
        headers: { Authorization: "Bearer t" },
        body: "{}",
      });
      expect(res.status).toBe(500);
    } finally {
      server.close();
    }
  });
});

// ── Unknown routes ─────────────────────────────────────────────────────────

describe("unknown routes", () => {
  it("returns 404", async () => {
    const { url, server } = await startServer({});
    try {
      const res = await fetch(`${url}/not-a-real-path`);
      expect(res.status).toBe(404);
    } finally {
      server.close();
    }
  });

  it("404 body has an error field", async () => {
    const { url, server } = await startServer({});
    try {
      const res = await fetch(`${url}/not-a-real-path`);
      const body = (await res.json()) as Record<string, unknown>;
      expect(typeof body.error).toBe("string");
    } finally {
      server.close();
    }
  });
});
