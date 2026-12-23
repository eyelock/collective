# Migrate — one-shot goose runner (ADR-0076 / ADR-0046).
#
# `docker run collective-migrate up` applies all pending migrations against
# DATABASE_URL. Migrations are embedded into the binary (//go:embed migrations/
# *.sql), so this image is self-contained. Build context is the REPO ROOT (the
# go.work workspace) for parity with the other images; this module has no
# replace directives. Build with:
#   docker build -f tools/migrate/Dockerfile -t collective-migrate:dev .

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
RUN go build -trimpath -ldflags="-s -w" -o /out/migrate ./tools/migrate

# --- runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/migrate /usr/local/bin/migrate
USER nonroot
ENTRYPOINT ["/usr/local/bin/migrate"]
# Default to applying pending migrations; override with `status`, `version`, etc.
CMD ["up"]
