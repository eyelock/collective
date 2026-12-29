import { describe, it, expect, vi, afterEach } from "vitest";
import Fastify, { type FastifyInstance } from "fastify";
import { registerEscalateEngagementRoutes } from "./routes_escalate_engagement.js";
import { registerGrantAgentAclRoutes } from "./routes_grant_agent_acl.js";
import { registerInviteOrAssignRoleRoutes } from "./routes_invite_or_assign_role.js";
import { registerMyContextRoutes } from "./routes_my_context.js";
import { registerNotificationPrefsRoutes } from "./routes_notification_prefs.js";
import { registerUpdateProfileRoutes } from "./routes_update_profile.js";
import { registerWorkspaceDefaultsRoutes } from "./routes_workspace_defaults.js";

const REGISTRY = "http://fake-registry";
const GATEWAY = "http://fake-gateway";
const AGENT_ID = "11111111-1111-4111-8111-111111111111";
const P = "/v1/concierge/proposals";

interface Case {
  file: string;
  register: (app: FastifyInstance) => void;
  method: "GET" | "POST";
  url: string;
  patch?: Record<string, unknown>;
  // The upstream path of the lookup that fails.
  lookup: string;
  // The status answered today for a failure that is not a refusal.
  otherwise: number;
}

const profile = (app: FastifyInstance) =>
  registerUpdateProfileRoutes(app, REGISTRY);
const workspace = (app: FastifyInstance) =>
  registerWorkspaceDefaultsRoutes(app, REGISTRY);
const prefs = (app: FastifyInstance) =>
  registerNotificationPrefsRoutes(app, REGISTRY);
const invite = (app: FastifyInstance) =>
  registerInviteOrAssignRoleRoutes(app, REGISTRY);
const acl = (app: FastifyInstance) =>
  registerGrantAgentAclRoutes(app, REGISTRY);
const escalate = (app: FastifyInstance) =>
  registerEscalateEngagementRoutes(app, REGISTRY, GATEWAY);
const context = (app: FastifyInstance) =>
  registerMyContextRoutes(app, REGISTRY, GATEWAY);

const inviteByName = { action: "invite", card_name: "Kai" };
const assignRole = {
  action: "assign_role",
  username: "kai",
  role_slug: "workspace.co_admin",
};
const grant = {
  agent_name: "faq-bot",
  subject_type: "partner",
  partner_username: "kai",
  level: "full",
};

const cases: Case[] = [
  // update profile
  ...(
    [
      ["GET", "/v1/me/profile"],
      ["POST", `${P}/profile`],
      ["POST", `${P}/profile/confirm`],
    ] as const
  ).map(([method, url]) => ({
    file: "routes_update_profile",
    register: profile,
    method,
    url,
    patch: { bio: "new" },
    lookup: "/v1/partners/sam/profile",
    otherwise: 502,
  })),
  // workspace defaults
  ...(
    [
      ["GET", "/v1/me/workspace-defaults"],
      ["POST", `${P}/workspace-defaults`],
    ] as const
  ).map(([method, url]) => ({
    file: "routes_workspace_defaults",
    register: workspace,
    method,
    url,
    patch: { timezone: "UTC" },
    lookup: "/v1/workspaces/sam",
    otherwise: 502,
  })),
  // notification preferences
  ...(
    [
      ["GET", "/v1/me/notification-prefs"],
      ["POST", `${P}/notification-prefs`],
    ] as const
  ).map(([method, url]) => ({
    file: "routes_notification_prefs",
    register: prefs,
    method,
    url,
    patch: { digest_frequency: "daily" },
    lookup: "/v1/me/preferences",
    otherwise: 502,
  })),
  // invite or assign role
  {
    file: "routes_invite_or_assign_role",
    register: invite,
    method: "POST",
    url: `${P}/invite-or-assign-role`,
    patch: inviteByName,
    lookup: "/v1/workspaces/sam/cards",
    otherwise: 502,
  },
  {
    file: "routes_invite_or_assign_role",
    register: invite,
    method: "POST",
    url: `${P}/invite-or-assign-role`,
    patch: assignRole,
    lookup: "/v1/workspaces/sam/members",
    otherwise: 502,
  },
  {
    file: "routes_invite_or_assign_role",
    register: invite,
    method: "POST",
    url: `${P}/invite-or-assign-role/confirm`,
    patch: inviteByName,
    lookup: "/v1/workspaces/sam/cards",
    otherwise: 404,
  },
  // grant agent ACL
  ...(
    [
      ["", "/v1/workspaces/sam/agents", 502],
      ["", "/v1/members", 502],
      ["", `/v1/agents/${AGENT_ID}/acls`, 502],
      ["/confirm", "/v1/workspaces/sam/agents", 404],
      ["/confirm", "/v1/members", 404],
      ["/confirm", `/v1/agents/${AGENT_ID}/acls`, 502],
    ] as const
  ).map(([suffix, lookup, otherwise]) => ({
    file: "routes_grant_agent_acl",
    register: acl,
    method: "POST" as const,
    url: `${P}/grant-agent-acl${suffix}`,
    patch: grant,
    lookup,
    otherwise,
  })),
  // escalate engagement
  {
    file: "routes_escalate_engagement",
    register: escalate,
    method: "POST",
    url: `${P}/escalate-engagement`,
    patch: { target_level: "consultancy", use_case: "x", agent_id: AGENT_ID },
    lookup: `/v1/agents/${AGENT_ID}`,
    otherwise: 404,
  },
  // my context: every lookup, on the summary and on the drill-downs
  ...(
    [
      ["", "/v1/me/concierge-settings"],
      ["", "/v1/projects"],
      ["", "/v1/tickets"],
      ["", "/v1/reviews"],
      ["", "/v1/consultancies"],
      ["?area=projects", "/v1/projects"],
      ["?area=tasks", "/v1/tickets"],
      ["?area=reviews", "/v1/reviews"],
      ["?area=consultancies", "/v1/consultancies"],
    ] as const
  ).map(([query, lookup]) => ({
    file: "routes_my_context",
    register: context,
    method: "GET" as const,
    url: `/v1/me/context${query}`,
    lookup,
    // A failed area is an error; the summary names it and still answers.
    otherwise: query ? 502 : 200,
  })),
];

// The bodies the lookups ahead of the failing one need.
function okBody(path: string): unknown {
  if (path === "/v1/workspaces/sam/agents") {
    return { agents: [{ agent_id: AGENT_ID, name: "faq-bot" }] };
  }
  if (path === "/v1/members") {
    return [{ partner_id: "p-kai", username: "kai" }];
  }
  return {};
}

async function call(c: Case, status: number) {
  const fetchMock = vi.fn(async (url: string, _init?: RequestInit) => {
    const path = new URL(url).pathname;
    const failed = path === c.lookup;
    return {
      ok: !failed,
      status: failed ? status : 200,
      json: async () => (failed ? {} : okBody(path)),
    };
  });
  vi.stubGlobal("fetch", fetchMock);

  const app = Fastify();
  app.addHook("preHandler", async (req) => {
    (req as any).rawToken = "test-bearer-token";
    (req as any).username = "sam";
    (req as any).partnerId = "p-sam";
  });
  c.register(app);
  const res = await app.inject({
    method: c.method,
    url: c.url,
    ...(c.method === "POST" ? { payload: { patch: c.patch } } : {}),
  });
  const writes = fetchMock.mock.calls.filter(([, init]) => init?.method);
  return { res, writes };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe.each(cases)("$file: $method $url, $lookup fails", (c) => {
  it.each([
    [401, "account not active"],
    [503, "account check unavailable"],
  ])("answers %i as %s and writes nothing", async (status, reason) => {
    const { res, writes } = await call(c, status);
    expect(res.statusCode).toBe(status);
    expect(res.json()).toEqual({ status: "denied", reason });
    expect(writes).toEqual([]);
  });

  it(`answers any other failure with ${c.otherwise}, as before`, async () => {
    const { res } = await call(c, 500);
    expect(res.statusCode).toBe(c.otherwise);
  });
});
