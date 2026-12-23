# Mock partner runtime — ACCEPTANCE ONLY, never deploy (ADR-0076).
#
# Stands in for a partner-hosted runtime so the containerized e2e parity run
# can exercise the ADR-0038 dispatch + call-token path (chapter 27). Built by
# `make images` but referenced only from compose.acceptance.yml.
# Build context is the REPO ROOT. Build with:
#   docker build -f services/mock-runtime/Dockerfile -t collective-mock-runtime:dev .

# --- build stage -------------------------------------------------------------
FROM golang:1.27 AS build
WORKDIR /src
COPY . .
ENV CGO_ENABLED=0 GOOS=linux
RUN go build -trimpath -ldflags="-s -w" -o /out/mock-runtime ./services/mock-runtime && \
    go build -trimpath -ldflags="-s -w" -o /out/healthcheck ./tools/healthcheck

# --- runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/mock-runtime /usr/local/bin/mock-runtime
COPY --from=build /out/healthcheck /usr/local/bin/healthcheck
EXPOSE 7600
USER nonroot
ENTRYPOINT ["/usr/local/bin/mock-runtime"]
