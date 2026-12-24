# provision-partner — tenant/partner provisioning one-shot (ADR-0112).
#
# Births collectives, hardens realms, and creates first owners. Run on the box
# (Postgres + Keycloak are on the compose network, not published) as a throwaway
# container — provision.sh drives it convergently each deploy, e.g.:
#   docker run --rm --network collective-prod_default --env-file /etc/collective/env \
#     -e KEYCLOAK_REALM=c1 -e OIDC_ISSUER_URL=http://keycloak:8080/auth/realms/c1 \
#     ghcr.io/eyelock/collective-provision-partner:<tag> direct --username … --password-file … --collective-admin
# Build context is the REPO ROOT (the go.work workspace), as with the other
# images. Build:  docker build -f tools/provision-partner/Dockerfile -t collective-provision-partner:dev .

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
RUN go build -trimpath -ldflags="-s -w" -o /out/provision-partner ./tools/provision-partner

# --- runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/provision-partner /usr/local/bin/provision-partner
USER nonroot
ENTRYPOINT ["/usr/local/bin/provision-partner"]
# No default subcommand: invoked explicitly (provision-collective | realm-init |
# direct | invite) by provision.sh / the operator.
