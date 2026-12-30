# Gateway — sole token minter + agent-dispatch path (ADR-0076 containerization).
#
# Build context is the REPO ROOT, not this directory: the service go.mod uses
# ../../{libs,domain,adapters} replace directives, so the build needs those
# sibling modules present. Build with:
#   docker build -f services/gateway/Dockerfile -t collective-gateway:dev .

# --- build stage -------------------------------------------------------------
# --platform=$BUILDPLATFORM + GOARCH=$TARGETARCH cross-compiles natively (the Go
# toolchain runs on the builder's own arch) instead of emulating the target arch
# under QEMU — required for a fast linux/arm64 leg in the release matrix (S8,
# 0.6-closeout #435, the t4g.large Graviton cutover's prerequisite).
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETARCH
WORKDIR /src
# Copy the whole workspace; the .dockerignore keeps the context lean. go.work is
# present so the build resolves sibling modules the same way `make build` does.
COPY . .
ENV CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH}
# Static service binary + the shared distroless healthcheck probe.
RUN go build -trimpath -ldflags="-s -w" -o /out/gateway ./services/gateway && \
    go build -trimpath -ldflags="-s -w" -o /out/healthcheck ./tools/healthcheck

# --- runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/gateway /usr/local/bin/gateway
COPY --from=build /out/healthcheck /usr/local/bin/healthcheck
# The eval suites offered as starting points for an agent's own (ADR-0177 §3).
COPY --from=build /src/tests/evals/agents /usr/local/share/collective/tests/evals/agents
ENV AGENT_EVALS_REPO_ROOT=/usr/local/share/collective
EXPOSE 7100
USER nonroot
ENTRYPOINT ["/usr/local/bin/gateway"]
