# syntax=docker/dockerfile:1
#
# Base image for ynf lane runs on Collective (.agents/factory/lanes.yaml, run.ynh.base).
# ynf builds each run's image with `ynh image --base <this>`, which bakes the harness on top,
# so this layer only adds what the harness's sensors shell out to: Go for build/unit-tests/
# coverage, golangci-lint for lint, pnpm for the concierge deps `make build` installs, make,
# python3 for docs-check, and jq + openssl for the prod shim tests `make test` runs, and
# git-daemon for the `git http-backend` the skill-import tests serve from.
#
# Versions track CI (.github/workflows/ci.yml) and the go line in go.work. Bump them together.
#
# Build: make factory-image

ARG YNH_VERSION=0.18.2
ARG GO_VERSION=1.26
ARG GOLANGCI_LINT_VERSION=v2.12.2

FROM golang:${GO_VERSION}-alpine AS go
FROM golangci/golangci-lint:${GOLANGCI_LINT_VERSION}-alpine AS golangci

FROM ghcr.io/eyelock/ynh:${YNH_VERSION}

ARG PNPM_VERSION=9.15.4

USER root
RUN apk add --no-cache git-daemon jq make openssl python3

COPY --link --from=go /usr/local/go /usr/local/go
COPY --link --from=golangci /usr/bin/golangci-lint /usr/local/bin/golangci-lint
RUN npm install -g "pnpm@${PNPM_VERSION}" && npm cache clean --force

# The run's egress allows the module proxy and the npm registry, not toolchain downloads,
# so Go must never try to fetch a newer toolchain than the one baked in.
ENV GOTOOLCHAIN=local \
    GOPATH=/home/ynh/go \
    GOFLAGS=-modcacherw \
    PATH=/usr/local/go/bin:/home/ynh/go/bin:$PATH

USER ynh
