# demo-seed — "c0 at day 60" narrative seeder (ADR-0100 / ADR-0112 P4).
#
# Drives the live gateway/registry/keycloak HTTP endpoints to produce a lived-in
# c0. Run on the box by seed.sh as a throwaway container on the compose network:
# registry + Postgres are reached internally; keycloak + gateway are reached at
# the PUBLIC host (so minted user tokens carry the public issuer the gateway
# expects) via `--add-host <host>:<caddy-ip>` — see infra/prod/seed.sh.
#
# Build context is the REPO ROOT (demo-seed is its own module with replace
# directives into ../../libs). Build:
#   docker build -f tools/demo-seed/Dockerfile -t collective-demo-seed:dev .

# --- build stage -------------------------------------------------------------
# --platform=$BUILDPLATFORM + GOARCH=$TARGETARCH cross-compiles natively instead
# of emulating the target arch under QEMU — needed for a fast linux/arm64
# release leg (S8, 0.6-closeout #435, the t4g.large Graviton cutover's
# prerequisite).
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETARCH
WORKDIR /src
COPY . .
# demo-seed is intentionally OUT of the go.work workspace (its test deps need a
# newer toolchain); GOWORK=off builds it standalone against its own go.mod.
RUN cd tools/demo-seed && GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/demo-seed .

# --- runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/demo-seed /usr/local/bin/demo-seed
# A fallback scenario beside the binary; seed.sh mounts a live one (real
# passwords + box URLs) and passes -scenario, so this is only a default.
COPY --from=build /src/tools/demo-seed/scenario.yaml /usr/local/bin/scenario.yaml
USER nonroot
ENTRYPOINT ["/usr/local/bin/demo-seed"]
