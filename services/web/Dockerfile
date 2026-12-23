# Web — server-rendered UI (ADR-0076 containerization).
#
# The binary embeds templates/*.html + static/* at build time (//go:embed), so
# the build MUST happen inside the image against this source tree — a host-built
# binary would embed a stale asset set. Build context is the REPO ROOT
# (../../libs replace directive + the docs tree the /help drawer serves). Build:
#   docker build -f services/web/Dockerfile -t collective-web:dev .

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
ARG GIT_VERSION=dev
ARG GIT_COMMIT=unknown
ARG GIT_BRANCH=unknown
RUN go build -trimpath -ldflags="-s -w -X main.appVersion=${GIT_VERSION} -X main.appCommit=${GIT_COMMIT} -X main.appBranch=${GIT_BRANCH}" -o /out/web ./services/web && \
    go build -trimpath -ldflags="-s -w" -o /out/healthcheck ./tools/healthcheck

# --- runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/web /usr/local/bin/web
COPY --from=build /out/healthcheck /usr/local/bin/healthcheck
# The /help drawer is served from DOCS_DIR at runtime via http.FileServer, so the
# docs source tree must be present in the image (templates + static are embedded,
# docs are not).
COPY --from=build /src/docs /docs
ENV DOCS_DIR=/docs
EXPOSE 7500
USER nonroot
ENTRYPOINT ["/usr/local/bin/web"]
