# Logger — outbox→interactions drain (ADR-0076 containerization).
#
# No HTTP server, so no healthcheck probe is bundled: liveness is "process is
# running" and compose orders it after postgres + migrate. Build context is the
# REPO ROOT (../../libs replace directive). Build with:
#   docker build -f services/logger/Dockerfile -t collective-logger:dev .

# --- build stage -------------------------------------------------------------
# --platform=$BUILDPLATFORM + GOARCH=$TARGETARCH cross-compiles natively (the
# Go toolchain runs on the builder's own arch) instead of emulating the target
# arch under QEMU — needed for a fast linux/arm64 release leg (S8, 0.6-closeout
# #435, the t4g.large Graviton cutover's prerequisite).
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETARCH
WORKDIR /src
COPY . .
ENV CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH}
RUN go build -trimpath -ldflags="-s -w" -o /out/logger ./services/logger

# --- runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/logger /usr/local/bin/logger
USER nonroot
ENTRYPOINT ["/usr/local/bin/logger"]
