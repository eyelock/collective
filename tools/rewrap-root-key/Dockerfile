# rewrap-root-key — COLLECTIVE_ROOT_KEY rotation one-shot (ADR-0101).
#
# Re-wraps every workspace_keys row from COLLECTIVE_ROOT_KEY to
# COLLECTIVE_ROOT_KEY_NEW against DATABASE_URL. Run on the box (Postgres is on the
# compose network, not published), e.g.:
#   docker run --rm --network collective-prod_default --env-file /etc/collective/env \
#     ghcr.io/eyelock/collective-rewrap-root-key:<tag> --dry-run     # rehearse
#   ... --yes                                                        # commit
# Build context is the REPO ROOT (the go.work workspace), as with the other
# images. Build:  docker build -f tools/rewrap-root-key/Dockerfile -t collective-rewrap-root-key:dev .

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
RUN go build -trimpath -ldflags="-s -w" -o /out/rewrap-root-key ./tools/rewrap-root-key

# --- runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/rewrap-root-key /usr/local/bin/rewrap-root-key
USER nonroot
ENTRYPOINT ["/usr/local/bin/rewrap-root-key"]
# Safe default: a non-committing rehearsal. Add `--yes` to actually rotate.
CMD ["--dry-run"]
