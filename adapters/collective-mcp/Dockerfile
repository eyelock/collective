# collective-mcp — MCP HTTP adapter concierge depends on (ADR-0076 / ADR-0063).
#
# Node/pnpm build. Concierge reaches this over HTTP (COLLECTIVE_MCP_URL) for its
# tool catalogue, so it is a runtime peer of the deployed stack — not a
# client-spawned adapter like mcp-stdio. It pulls tool logic from the workspace
# package @collective/mcp-tools, which is compiled to dist/ during the build.
# Build context is the REPO ROOT (root pnpm workspace). Build with:
#   docker build -f adapters/collective-mcp/Dockerfile -t collective-collective-mcp:dev .

# --- build stage -------------------------------------------------------------
FROM node:24-slim AS build
WORKDIR /src
# Pin pnpm to the `packageManager` version in package.json (CI and Dependabot use it).
# The fast-uri override lives in pnpm-workspace.yaml, which pnpm 9 does not read.
RUN corepack enable && corepack prepare pnpm@11.29.1 --activate
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY services/concierge/package.json services/concierge/
COPY adapters/mcp-tools/package.json adapters/mcp-tools/
COPY adapters/mcp-stdio/package.json adapters/mcp-stdio/
COPY adapters/collective-mcp/package.json adapters/collective-mcp/
RUN pnpm install --frozen-lockfile
# @collective/mcp-tools must be built first — collective-mcp imports it from dist.
COPY adapters/mcp-tools adapters/mcp-tools
COPY adapters/collective-mcp adapters/collective-mcp
RUN pnpm --filter @collective/mcp-tools run build && \
    pnpm --filter @collective/collective-mcp run build

# --- runtime stage -----------------------------------------------------------
FROM node:24-slim
WORKDIR /app/adapters/collective-mcp
ENV NODE_ENV=production
# Carry the resolved workspace node_modules verbatim. collective-mcp's own
# node_modules holds the @collective/mcp-tools symlink → ../../mcp-tools, so the
# built mcp-tools package must sit at the matching path.
COPY --from=build /src/node_modules /app/node_modules
COPY --from=build /src/adapters/mcp-tools/dist /app/adapters/mcp-tools/dist
COPY --from=build /src/adapters/mcp-tools/node_modules /app/adapters/mcp-tools/node_modules
COPY --from=build /src/adapters/mcp-tools/package.json /app/adapters/mcp-tools/package.json
COPY --from=build /src/adapters/collective-mcp/dist /app/adapters/collective-mcp/dist
COPY --from=build /src/adapters/collective-mcp/node_modules /app/adapters/collective-mcp/node_modules
COPY --from=build /src/adapters/collective-mcp/package.json /app/adapters/collective-mcp/package.json
EXPOSE 7201
USER node
ENTRYPOINT ["node", "dist/index.js"]
