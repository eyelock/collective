# Meter — usage projection (ADR-0076 containerization).
#
# Build context is the REPO ROOT (../../libs replace directive). Build with:
#   docker build -f services/meter/Dockerfile -t collective-meter:dev .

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
RUN go build -trimpath -ldflags="-s -w" -o /out/meter ./services/meter && \
    go build -trimpath -ldflags="-s -w" -o /out/healthcheck ./tools/healthcheck

# --- runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/meter /usr/local/bin/meter
COPY --from=build /out/healthcheck /usr/local/bin/healthcheck
EXPOSE 7300
USER nonroot
ENTRYPOINT ["/usr/local/bin/meter"]
