# Concierge — MCP discovery + brokerage (ADR-0076 / ADR-0061).
#
# Node/pnpm build. Build context is the REPO ROOT: concierge is a member of the
# root pnpm workspace (pnpm-workspace.yaml + pnpm-lock.yaml live at the root) and
# pnpm needs the full workspace graph to install. Deps are installed at build
# time and the TypeScript is compiled to dist/ in the image. Build with:
#   docker build -f services/concierge/Dockerfile -t collective-concierge:dev .

# --- build stage -------------------------------------------------------------
FROM node:24-slim AS build
WORKDIR /src
# Pin pnpm to the `packageManager` version in package.json (the one CI and
# Dependabot use; the fast-uri override lives in pnpm-workspace.yaml, which
# pnpm 9 does not read).
RUN corepack enable && corepack prepare pnpm@11.29.1 --activate
# Copy the workspace manifests first so dependency install is cached separately
# from source changes.
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY services/concierge/package.json services/concierge/
COPY adapters/mcp-tools/package.json adapters/mcp-tools/
COPY adapters/mcp-stdio/package.json adapters/mcp-stdio/
COPY adapters/collective-mcp/package.json adapters/collective-mcp/
RUN pnpm install --frozen-lockfile
# Bring in the sources concierge compiles against, then build.
COPY services/concierge services/concierge
COPY adapters/mcp-tools adapters/mcp-tools
RUN pnpm --filter @collective/concierge run build

# --- runtime stage -----------------------------------------------------------
FROM node:24-slim
WORKDIR /app/services/concierge
ENV NODE_ENV=production
# Carry the resolved workspace node_modules (hoisted at the root + concierge's
# own) verbatim rather than a --prod reinstall, which can break workspace:*
# symlinks. dist/ is the compiled entrypoint.
COPY --from=build /src/node_modules /app/node_modules
COPY --from=build /src/services/concierge/node_modules /app/services/concierge/node_modules
COPY --from=build /src/services/concierge/dist /app/services/concierge/dist
COPY --from=build /src/services/concierge/package.json /app/services/concierge/package.json
EXPOSE 7200
USER node
ENTRYPOINT ["node", "dist/index.js"]
