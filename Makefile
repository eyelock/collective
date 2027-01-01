.PHONY: help dev dev-deps dev-infra dev-detached dev-web dev-down dev-reset dev-keys dev-seeded dev-fresh dev-c1 seed-c1-dev build images factory-image split split-down vendor-assets concierge-deps collective-mcp-deps build-cli install-cli uninstall-cli test migrate-status migrate-down migrate-create erd fk-preflight diff-cover inspect-mcp-stdio inspect-mcp-http test-e2e test-e2e-00 test-e2e-01 test-e2e-02 test-e2e-03 test-e2e-11 test-e2e-12 test-e2e-13 test-e2e-15 test-e2e-16 test-e2e-17 test-e2e-18 test-e2e-19 test-e2e-20 test-e2e-21 test-e2e-22 test-e2e-23 test-e2e-24 test-e2e-25 test-e2e-26 test-e2e-27 test-e2e-28 test-e2e-29 test-e2e-30 test-e2e-31 test-e2e-32 test-e2e-33 test-e2e-34 test-e2e-35 test-e2e-36 test-e2e-37 test-e2e-38 test-e2e-39 test-e2e-40 test-e2e-44 test-e2e-45 test-e2e-46 test-e2e-47 test-e2e-48 test-e2e-51 test-e2e-52 test-e2e-53 test-e2e-54 test-e2e-55 test-e2e-56 test-e2e-57 test-e2e-58 test-e2e-59 test-e2e-60 test-e2e-61 test-e2e-62 test-e2e-63 test-e2e-64 test-e2e-65 test-e2e-66 test-e2e-67 test-e2e-68 test-e2e-70 test-e2e-71 test-e2e-72 test-e2e-73 test-e2e-74 test-e2e-75 test-e2e-76 test-e2e-77 test-e2e-78 test-e2e-W0 test-reset test-status e2e-order-check ci smoke ps psql interactions usage reconcile-llm-usage docs docs-check check-skills adr-index adr-index-check api-lint check-aws-abstraction check-collective-css-regrow generate-api-spec clean install fmt format fmt-check lint gowork-sum-check check hooks demo-seed seed-c0 prod-shim-tests node-dist-smoke tenant-fk-check

# Make `go install`-managed tools (air, mprocs-via-go, etc.) reachable from
# every recipe and any subshell we spawn (mprocs, pnpm scripts, …) without
# requiring the developer to alter their shell rc.
GOBIN := $(shell go env GOPATH)/bin
export PATH := $(GOBIN):$(PATH)

GIT_VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GIT_COMMIT  := $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
GIT_BRANCH  := $(shell git rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)

# --- Code-quality tooling (see `make fmt`, `make lint`) ---------------------
# Every Go module in the workspace (the go.work `use` list). adapters/termq is
# an orphaned stub (a lone broken test, not in go.work) — excluded everywhere.
GO_MODULES := adapters clients/cli domain libs \
	services/gateway services/logger services/meter services/mock-runtime \
	services/notifier services/registry services/web tools/diffcov tools/fk-preflight \
	tools/migrate tools/provision-partner tools/rewrap-root-key
# TypeScript packages carrying a tsconfig (for `tsc --noEmit` in `make lint`).
TS_PACKAGES := services/concierge adapters/mcp-tools adapters/collective-mcp adapters/mcp-stdio
# Prettier scope: code only. Go html/template files and markdown are out of
# scope by design (no robust Go-template formatter) — see .prettierignore.
PRETTIER_GLOBS := "**/*.{ts,tsx,js,mjs,cjs,css}"
# goimports, version-pinned and run from the module cache (no install step).
GOIMPORTS := go run golang.org/x/tools/cmd/goimports@v0.42.0 -local github.com/eyelock/collective
# All tracked Go files — formatting operates file-by-file across every module.
GO_FILES := $(shell git ls-files '*.go')

help:
	@echo "Common targets:"
	@echo "  make install        Install dev tooling (air, mprocs) and node deps"
	@echo "  make dev            Boot infra + run all services + docs under mprocs"
	@echo "  make dev-seeded     dev + ngrok tunnel + demo seed (data is preserved; seed is idempotent)"
	@echo "  make dev-fresh      Full reset → dev-seeded (wiped slate + lived-in c0 seed)"
	@echo "  make seed-c0        Seed the LIVE c0 collective on a prod box (requires SSM port-forward; see infra/prod/seed-c0.sh)"
	@echo "  make seed-c0 RESEED=1 DEMO_SEED_DSN=...   Wipe c0's demo-seed content and recreate it (not personas, not integrations)"
	@echo "  make dev-tunnel     make dev + an ngrok tunnel to the gateway (inbound-webhook testing)"
	@echo "  make dev-c1         dev + ngrok tunnel to the web service (c1 multi-tenant browsing)"
	@echo "  make seed-c1-dev    Provision c1 into the running dev stack (requires COLLECTIVE_TUNNEL=<domain>)"
	@echo "  make dev-infra      Boot Postgres + Keycloak only"
	@echo "  make dev-down       Stop all docker-managed infra"
	@echo "  make dev-reset      Tear down infra + wipe the Postgres volume (full clean slate)"
	@echo "  make build          Build every service"
	@echo "  make images         Build all container images locally (collective-<svc>:dev)"
	@echo "  make split          Prod-shaped ADR-0163 split locally: infra + prod/edge channels (needs 'make images'; ports offset to 1xxxx — coexists with make dev)"
	@echo "  make split-down     Tear down the split + drop its databases"
	@echo "  make build-cli      Build the 'collective' CLI to ./bin/ (add ./bin to PATH for bleeding-edge use)"
	@echo "  make install-cli    Install the 'collective' CLI to ~/.collective/bin/ (Homebrew-style; add to PATH once)"
	@echo "  make uninstall-cli  Remove the installed CLI from ~/.collective/bin/"
	@echo "  make test           Per-service unit tests (go test, vitest)"
	@echo "  make fmt            Format the whole repo (Go: goimports+gofmt -s; TS/CSS: prettier)"
	@echo "  make fmt-check      Check formatting without writing (CI gate + pre-commit hook)"
	@echo "  make lint           Static analysis: golangci-lint (Go) + tsc --noEmit (TS)"
	@echo "  make check          Local CI rehearsal: fmt-check + lint + test"
	@echo "  make hooks          Install the pre-commit hook (runs fmt-check)"
	@echo "  make migrate-status Show goose migration status against the dev DB"
	@echo "  make migrate-down   Roll back the most recent migration"
	@echo "  make migrate-create Scaffold a migration: make migrate-create NAME=add_widgets"
	@echo "  make erd            Regenerate docs/diagrams/erd.md from the live dev DB schema"
	@echo "  make fk-preflight   ADR-0067 read-only cross-tenant FK gate against the dev DB"
	@echo "  make diff-cover     Diff-coverage gate vs develop (changed Go lines >=60%, ADR-0036)"
	@echo "  make test-e2e       Run the tutorial E2E suite (all tutorials)"
	@echo "  make test-e2e-NN    Run a single E2E script (00 / 01 / 02 / 03 / 06 / 07 / 08 / 09 / 10 / 11 / 12 / 13 / W0)"
	@echo "  make test-reset     Truncate transient state (outbox, interactions, usage)"
	@echo "  make test-status    Print tests/e2e/last-run.json (the YNH-sensor surface)"
	@echo "  make ci             Local CI rehearsal: unit + e2e"
	@echo "  make smoke          Exercise the loop end-to-end via curl + psql"
	@echo "  make ps             Show what's running (docker + listening ports)"
	@echo "  make psql           Open a psql shell into the collective DB"
	@echo "  make interactions   Show the most recent interactions"
	@echo "  make usage          Show per-(caller, agent, day, status) usage rollups"
	@echo "  make docs               Serve docs (docsify) on http://localhost:3000"
	@echo "  make docs-check         Validate docs/feature-reference/ against order.yaml (runs in CI)"
	@echo "  make generate-api-spec  Regenerate docs/protocol/openapi/gateway.yaml from handler annotations"
	@echo "  make inspect-mcp-stdio  Launch MCP Inspector against the stdio transport (builds first)"
	@echo "  make inspect-mcp-http   Launch MCP Inspector against the HTTP transport (stack must be running)"
	@echo "  make clean          Remove tmp/build artifacts + docker volumes"

smoke:
	@./tools/smoke.sh

ps:
	@echo "=== Docker containers ==="
	@docker compose ps
	@echo ""
	@echo "=== Listening ports (gateway 7100, registry 7101, concierge 7200, collective-mcp 7201, meter 7300, notifier 7400, web 7500) ==="
	@lsof -nP -iTCP -sTCP:LISTEN 2>/dev/null | grep -E '7100|7101|7200|7201|7300|7400|7500|5432|8080' || echo "(none of the expected ports are listening)"

psql:
	@docker compose exec postgres psql -U collective -d collective

interactions:
	@docker compose exec -T postgres psql -U collective -d collective -c "\
		SELECT \
			(SELECT username FROM partners WHERE id = caller_partner) AS caller, \
			agent_name, engagement_level, status, \
			to_char(occurred_at, 'YYYY-MM-DD HH24:MI:SS') AS at \
		FROM interactions ORDER BY occurred_at DESC LIMIT 20;"

usage:
	@docker compose exec -T postgres psql -U collective -d collective -c "\
		SELECT \
			(SELECT username FROM partners WHERE id = caller_partner) AS caller, \
			(SELECT name     FROM agents   WHERE id = agent_id)       AS agent, \
			period_day, status, interaction_count \
		FROM usage_aggregates ORDER BY period_day DESC, caller, agent, status;"

# Re-arm llm.usage outbox events that were processed but never reached the
# llm_usage ledger (ADR-0129 reconcile — e.g. drained by a stale logger build
# predating the projection). Resets processed_at so the running logger
# re-projects them; ON CONFLICT (outbox_id) keeps the re-insert a no-op for any
# that did land, so it is always safe to re-run. Dead-lettered events are left
# alone (fix the payload/cause first).
reconcile-llm-usage:
	@docker compose exec -T postgres psql -U collective -d collective -c "\
		UPDATE outbox_events SET processed_at = NULL, consumer = NULL \
		WHERE event_type = 'llm.usage' \
		  AND processed_at IS NOT NULL \
		  AND failed_at IS NULL \
		  AND NOT EXISTS (SELECT 1 FROM llm_usage lu WHERE lu.outbox_id = outbox_events.id);"

dev: dev-deps collective-mcp-deps dev-infra dev-keys
	@for port in 7100 7101 7200 7201 7300 7400 7500 3000; do \
		PID=$$(lsof -nP -iTCP:$$port -sTCP:LISTEN -t 2>/dev/null); \
		if [ -n "$$PID" ]; then echo "Releasing :$$port from PID $$PID"; kill $$PID; fi; \
	done; sleep 1
	@# tsx watch (concierge, collective-mcp) forks a child worker distinct from
	@# whatever PID mprocs/the port-release loop above catches — a prior session
	@# whose terminal was force-quit (bypassing the EXIT trap below) can leave
	@# that child running without ever holding its port again. Pattern-killed as
	@# a hard backstop so it can never fight this session for :7200/:7201.
	@pkill -f "tsx.*watch.*src/index\.ts" 2>/dev/null || true
	@trap 'echo "Stopping infra..."; docker compose down' EXIT INT TERM; mprocs

# dev-tunnel = dev with an ngrok tunnel to the gateway, for inbound-webhook
# testing (Slack/GitHub events). COLLECTIVE_TUNNEL=1 → random ephemeral URL;
# set it to your reserved ngrok domain instead for a stable one. The detected
# URL feeds the WEB pane's GATEWAY_PUBLIC_URL (display only — see mprocs.yaml).
dev-tunnel: export COLLECTIVE_TUNNEL ?= 1
dev-tunnel: dev

# dev-c1 = dev with ngrok tunnelling to the web service (port 7500) instead of
# the gateway. The static domain becomes c1's routable hostname; run
# `make seed-c1-dev` once after `make dev-infra` to provision the c1 row.
# COLLECTIVE_TUNNEL must be your reserved ngrok domain (not 1) — a stable URL
# is required so the hostname stored in the DB matches what the browser sends.
# OIDC_ISSUER_URLS is exported so all services trust both realms on startup.
dev-c1: export COLLECTIVE_TUNNEL_PORT = 7500
dev-c1: export OIDC_ISSUER_URLS = http://localhost:8080/realms/c0,http://localhost:8080/realms/c1
dev-c1: dev-deps collective-mcp-deps dev-infra dev-keys
	@if [ -z "$(COLLECTIVE_TUNNEL)" ]; then \
		echo "COLLECTIVE_TUNNEL must be set to your reserved ngrok domain for dev-c1."; \
		echo "Example: COLLECTIVE_TUNNEL=your-domain.ngrok-free.app make dev-c1"; \
		exit 1; \
	fi
	@for port in 7100 7101 7200 7201 7300 7400 7500 3000; do \
		PID=$$(lsof -nP -iTCP:$$port -sTCP:LISTEN -t 2>/dev/null); \
		if [ -n "$$PID" ]; then echo "Releasing :$$port from PID $$PID"; kill $$PID; fi; \
	done; sleep 1
	@trap 'echo "Stopping infra..."; docker compose down' EXIT INT TERM; COLLECTIVE_TUNNEL=$(COLLECTIVE_TUNNEL) mprocs

# seed-c1-dev = provision the c1 collective row + its founding partner (owner)
# into the running dev stack. Idempotent. Requires COLLECTIVE_TUNNEL to be set
# so the hostname stored in the DB matches the ngrok domain the web resolver
# will see. Run once after `make dev-infra` before using `make dev-c1`.
seed-c1-dev:
	@if [ -z "$(COLLECTIVE_TUNNEL)" ]; then \
		echo "COLLECTIVE_TUNNEL must be set to your reserved ngrok domain."; \
		echo "Example: COLLECTIVE_TUNNEL=your-domain.ngrok-free.app make seed-c1-dev"; \
		exit 1; \
	fi
	@./tools/dev/seed-c1.sh "$(COLLECTIVE_TUNNEL)"

dev-deps:
	@command -v pnpm >/dev/null 2>&1 || { echo "pnpm not found — run 'make install' first."; exit 1; }
	@if [ ! -d services/concierge/node_modules ] || [ ! -d adapters/collective-mcp/node_modules ] || [ package.json -nt services/concierge/node_modules ] || [ pnpm-lock.yaml -nt services/concierge/node_modules ]; then \
		echo "Installing node deps..."; pnpm install; \
	fi

dev-infra:
	docker compose up -d --remove-orphans postgres greenmail security-scanner
	@echo "Waiting for Postgres..."
	@until docker compose exec -T postgres pg_isready -U collective >/dev/null 2>&1; do sleep 1; done
	@echo "Running migrations..."
	cd tools/migrate && go run . up
	@./tools/dev/seed-platform-admin.sh
	@echo "Starting Keycloak (after migrate creates its keycloak schema -- ADR-0123)..."
	docker compose up -d --remove-orphans keycloak
	@echo "Waiting for Keycloak realm 'c0' (this can take up to 60s on first boot)..."
	@until curl -sf http://localhost:8080/realms/c0/.well-known/openid-configuration >/dev/null 2>&1; do sleep 2; done
	@echo "Waiting for GreenMail SMTP :1025..."
	@until nc -z localhost 1025 >/dev/null 2>&1; do sleep 1; done
	@echo "Infrastructure ready. Postgres :5432, Keycloak :8080 (realms /realms/c0 + /realms/c1), GreenMail SMTP :1025 + IMAP :3143"

# dev-detached = headless dev stack (no mprocs/air): infra + migrate + Go
# services + web as background processes. For non-interactive runs (agent-driven
# UI work, or leaving the stack up while away). See tools/dev/stack.sh.
dev-detached:
	@./tools/dev/stack.sh up

# Rebuild + restart ONLY the detached web service (fast template/CSS/Go iteration).
dev-web:
	@./tools/dev/stack.sh web

# dev-down stops the detached Go services (no-op under mprocs) AND brings the
# docker infra down — works whether the stack was started by `make dev` or
# `make dev-detached`.
dev-down:
	@./tools/dev/stack.sh down

# Wipe the Postgres volume for a completely clean slate.
# Does NOT restart anything — run `make dev-infra` afterwards.
dev-reset:
	docker compose down
	docker volume rm collective_postgres-data 2>/dev/null || true
	@echo "Dev environment reset. Run 'make dev-infra' to bring it back up."

# dev-seeded = dev-tunnel + the seed pane enabled.
# Idempotent: running against a live stack just skips what already exists.
# Postgres data is preserved — use dev-fresh for a wiped slate.
dev-seeded: export COLLECTIVE_TUNNEL ?= 1
dev-seeded: export COLLECTIVE_SEED ?= 1
dev-seeded: dev

# Full wipe then dev-seeded: clean slate + lived-in c0 seed in one shot.
dev-fresh:
	@$(MAKE) dev-reset
	@$(MAKE) dev-seeded

# dev-keys generates the RSA signing key used by gateway + notifier for the
# inbound-dispatch call-token hop (ADR-0071). Run once per dev machine; the
# file is gitignored (*.pem). mprocs.yaml reads it via $(cat ...) so both
# services share the same key.
dev-keys: infra/dev/collective-signing.pem

infra/dev/collective-signing.pem:
	@mkdir -p infra/dev
	@openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out $@ 2>/dev/null
	@echo "Generated dev signing key: $@ (gitignored — do not commit)"

# split / split-down — the ADR-0163 three-layer split, run LOCALLY. Prod-shaped:
# built collective-<svc>:dev images, health gates, no hot-reload — an ACCEPTANCE
# vehicle, NOT the dev loop. For fast iteration use `make dev` (air + mprocs).
# Prereqs: the :dev images (`make images`) and a signing key (dev-keys, chained).
# Coexists with `make dev`: host ports are offset into 1xxxx (postgres 15432,
# keycloak 18080, prod channel 17xxx, edge channel 18xxx) — internal container ports
# are unchanged. Note Keycloak here runs on its OWN database (ADR-0163 §5) while the
# dev stack still uses the in-app schema — the two local paths differ until the
# deferred §5 moves the dev stack too. See docs/runbooks/change/containerized-acceptance.md.
split: dev-keys
	@infra/prod/up-split-local.sh

split-down:
	@infra/prod/down-split-local.sh -v

concierge-deps:
	@if [ ! -d services/concierge/node_modules ]; then \
		echo "Installing concierge node deps (fresh worktree)..."; \
		cd services/concierge && pnpm install; \
	fi

vendor-assets: ## Download vendored frontend JS/CSS into services/web/static/vendor/
	@./scripts/vendor-assets.sh

collective-mcp-deps:
	@if [ ! -d adapters/collective-mcp/node_modules ] || [ ! -d adapters/mcp-tools/node_modules ] || [ ! -d adapters/mcp-stdio/node_modules ]; then \
		echo "Installing MCP adapter node deps (fresh worktree)..."; \
		pnpm install; \
	fi
	@if [ ! -f adapters/mcp-tools/dist/index.js ] || [ adapters/mcp-tools/src/tools.ts -nt adapters/mcp-tools/dist/index.js ]; then \
		echo "Building @collective/mcp-tools..."; \
		cd adapters/mcp-tools && pnpm run build; \
	fi

build: concierge-deps collective-mcp-deps build-cli
	cd libs && go build ./...
	cd services/gateway && go build ./...
	cd services/registry && go build ./...
	cd services/logger && go build ./...
	cd services/meter && go build ./...
	cd services/notifier && go build ./...
	cd services/mock-runtime && go build ./...
	cd services/web && go build -ldflags="-X main.appVersion=$(GIT_VERSION) -X main.appCommit=$(GIT_COMMIT) -X main.appBranch=$(GIT_BRANCH)" ./...
	cd tools/diffcov && go build ./...
	cd tools/fk-preflight && go build ./...
	cd tools/migrate && go build ./...
	cd tools/demo-seed && GOWORK=off go build ./...
	cd tools/provision-partner && go build ./...
	cd tools/rewrap-root-key && go build ./...
	cd services/concierge && pnpm run build
	cd adapters/mcp-tools && pnpm run build
	cd adapters/mcp-stdio && pnpm run build
	cd adapters/collective-mcp && pnpm run build

# Build every container image locally, tagged collective-<svc>:dev (ADR-0076).
# Build context is the REPO ROOT for all of them: the Go service modules use
# ../../{libs,domain,adapters} replace directives, and the node services are
# members of the root pnpm workspace — each Dockerfile is selected with -f. This
# is the local twin of the GHCR build slice 3 wires into CI.
IMAGE_TAG ?= dev
images:
	docker build -f services/gateway/Dockerfile        -t collective-gateway:$(IMAGE_TAG)        .
	docker build -f services/registry/Dockerfile       -t collective-registry:$(IMAGE_TAG)       .
	docker build -f services/logger/Dockerfile         -t collective-logger:$(IMAGE_TAG)         .
	docker build -f services/meter/Dockerfile          -t collective-meter:$(IMAGE_TAG)          .
	docker build -f services/notifier/Dockerfile       -t collective-notifier:$(IMAGE_TAG)       .
	docker build -f services/web/Dockerfile            -t collective-web:$(IMAGE_TAG)            --build-arg GIT_VERSION=$(GIT_VERSION) --build-arg GIT_COMMIT=$(GIT_COMMIT) --build-arg GIT_BRANCH=$(GIT_BRANCH) .
	docker build -f services/concierge/Dockerfile      -t collective-concierge:$(IMAGE_TAG)      .
	docker build -f adapters/collective-mcp/Dockerfile -t collective-collective-mcp:$(IMAGE_TAG) .
	docker build -f tools/migrate/Dockerfile           -t collective-migrate:$(IMAGE_TAG)        .
	docker build -f tools/rewrap-root-key/Dockerfile   -t collective-rewrap-root-key:$(IMAGE_TAG) .
	docker build -f infra/prod/postgres/Dockerfile     -t collective-postgres:$(IMAGE_TAG)       .
	docker build -f services/mock-runtime/Dockerfile   -t collective-mock-runtime:$(IMAGE_TAG)   .
	docker build -f services/security-scanner/Dockerfile -t collective-security-scanner:$(IMAGE_TAG) .
	@echo "✓ built: gateway registry logger meter notifier web concierge collective-mcp migrate rewrap-root-key postgres mock-runtime security-scanner (tag :$(IMAGE_TAG))"

# Base image for ynf lane runs (.agents/factory/lanes.yaml names it as run.ynh.base).
# Context is its own folder: the image carries tools, never repo content.
FACTORY_IMAGE ?= collective-factory-agent:dev
factory-image:
	docker build -t $(FACTORY_IMAGE) .agents/factory/agent

# Build the partner-facing CLI to <repo>/bin/collective.
# Add <repo>/bin to your PATH to run bleeding-edge builds straight from the checkout.
build-cli:
	@mkdir -p bin
	cd clients/cli && go build -o ../../bin/collective .
	@echo "Built ./bin/collective"
	@command -v collective >/dev/null 2>&1 || echo "  Add to PATH: export PATH=\"$(CURDIR)/bin:\$$PATH\""

# Install the partner-facing CLI to ~/.collective/bin/collective.
# Mirrors the YNH layout (~/.ynh/bin/) — one PATH entry, survives `git clean`,
# is also where a future `brew install collective` would symlink.
COLLECTIVE_INSTALL_DIR := $(HOME)/.collective/bin
install-cli: build-cli
	@mkdir -p $(COLLECTIVE_INSTALL_DIR)
	cp bin/collective $(COLLECTIVE_INSTALL_DIR)/collective
	@echo "Installed collective to $(COLLECTIVE_INSTALL_DIR)/collective"
	@if ! echo "$$PATH" | tr ':' '\n' | grep -qx "$(COLLECTIVE_INSTALL_DIR)"; then \
		echo "  Add to PATH (once): export PATH=\"$(COLLECTIVE_INSTALL_DIR):\$$PATH\""; \
	fi

uninstall-cli:
	@rm -f $(COLLECTIVE_INSTALL_DIR)/collective
	@echo "Removed $(COLLECTIVE_INSTALL_DIR)/collective"

# Database migrations (goose, embedded in tools/migrate). `dev-infra` runs
# `migrate up` automatically; these are the manual operator verbs.
migrate-status:
	cd tools/migrate && go run . status

migrate-down:
	cd tools/migrate && go run . down

migrate-create:
	@if [ -z "$(NAME)" ]; then echo "Usage: make migrate-create NAME=<migration_name>"; exit 1; fi
	cd tools/migrate && go run . create $(NAME) sql

# Regenerate the ER diagram from the live schema. Requires the dev DB up and
# migrated (make dev-infra). Generated, never hand-edited — a hand-kept ERD is
# what drifted ~1/3 out of date and prompted ADR-0067.
erd:
	cd tools/migrate && go run . erd > $(CURDIR)/docs/diagrams/erd.md
	@echo "Wrote docs/diagrams/erd.md from the live schema. Review the diff and commit."

# Narrative demo seed — "c0 at day 60" (ADR-0100).
# Drives the real gateway + registry APIs to produce a lived-in collective.
# Prerequisite: a freshly-migrated dev stack (make dev-reset && make dev-infra).
# DEMO_SEED_DSN defaults to the standard dev Postgres DSN for the backdating pass.
DEMO_SEED_DSN ?= postgres://collective:dev@localhost:5432/collective?sslmode=disable
demo-seed:
	cd tools/demo-seed && GOWORK=off go run . -db "$(DEMO_SEED_DSN)"

# Seed the maintainer's user-facing starter agents and skills (from .agents/) into c0's
# collective-owned workspace (__collective__) as collective skills + agents
# (ADR-0134). Direct-to-DB + idempotent; safe to re-run. COLLECTIVE_ROOT_KEY is
# the dev all-zeros key (matches the registry's), needed to encrypt skill bodies.
# Runs in the dev-fresh seed pane and again whenever you re-run it by hand.
SEED_ROOT_KEY ?= 0000000000000000000000000000000000000000000000000000000000000000
seed-collective-fixtures:
	cd tools/provision-partner && COLLECTIVE_ROOT_KEY="$(SEED_ROOT_KEY)" \
	  go run . seed-fixtures --database-url "$(DEMO_SEED_DSN)" --repo-root "$(CURDIR)"

# Seed the live c0 collective on a prod installation.
# Requires: SSM port-forward to registry:7101 (see infra/prod/seed-c0.sh header).
# DOMAIN defaults to c0.collectives.eyelock.net; passwords fetched from SSM if
# DEMO_*_PASSWORD env vars are not already set.
# RESEED=1 wipes the collective's demo-seed narrative content first (not the
# base personas, not integrations) — requires DEMO_SEED_DSN; see the script header.
seed-c0:
	DOMAIN="$(DOMAIN)" RESEED="$(RESEED)" DEMO_SEED_DSN="$(DEMO_SEED_DSN)" infra/prod/seed-c0.sh

# ADR-0067 composite-FK preflight: read-only gate that checks live data for
# cross-tenant FK anomalies before applying the composite-FK migration. Exits
# non-zero on any cross-tenant find. Honours DATABASE_URL (default: dev DSN).
# See docs/runbooks/change/fk-preflight.md.
fk-preflight:
	cd tools/fk-preflight && go run . --json $(CURDIR)/fk-preflight-report.json

test: concierge-deps collective-mcp-deps
	cd libs && go test ./...
	cd adapters && go test ./...
	cd services/gateway && go test ./...
	cd services/registry && go test ./...
	cd services/logger && go test ./...
	cd services/meter && go test ./...
	cd services/notifier && go test ./...
	cd services/mock-runtime && go test ./...
	cd services/web && go test ./...
	cd clients/cli && go test ./...
	cd tools/diffcov && go test -count=1 ./...
	cd tools/fk-preflight && go test ./...
	cd tools/migrate && go test ./...
	cd tools/demo-seed && GOWORK=off go build ./...
	cd tools/provision-partner && go test ./...
	cd tools/rewrap-root-key && go test ./...
	cd services/concierge && pnpm test -- --run
	cd adapters/mcp-tools && pnpm test -- --run
	cd adapters/collective-mcp && pnpm test -- --run
	$(MAKE) prod-shim-tests

# ADR-0067 guard (#931): fail on any single-column FK between tenant-scoped
# tables. Needs the dev Postgres up (make dev-infra); PSQL overrides the client.
tenant-fk-check:
	./tools/tenant-fk-check.sh

# Start the tsc-BUILT dist/ of the MCP adapters that ship (#887): vitest runs
# source, so this is what proves the compiled JavaScript boots. No services.
node-dist-smoke:
	./tools/node-dist-smoke.sh

# Offline tests for the prod boot/deploy shell shims (no AWS, no infra): they
# mock `aws` on PATH and assert the env-file merge logic; caddy-routes runs the
# real Caddy config in Docker (skipped without Docker, except in CI). Cheap, so
# they ride `make test` and run as a dedicated CI step (the boot path used to be
# untested — fetch-secrets / render-config / fetch-backup-config all gate here).
prod-shim-tests:
	infra/prod/fetch-secrets.test.sh
	infra/prod/render-config.test.sh
	infra/prod/fetch-backup-config.test.sh
	infra/prod/seed.test.sh
	infra/prod/deploy.test.sh
	infra/prod/provision.test.sh
	infra/prod/deploy-infra.test.sh
	infra/prod/restore-drill.test.sh
	infra/prod/caddy-routes.test.sh
	infra/prod/release-lib.test.sh
	infra/prod/autoupdate.test.sh
	infra/prod/backup-verify.test.sh

# ---------------------------------------------------------------------------
# Code quality. `make fmt` is the single formatter for the whole repo; CI runs
# the no-write twin `fmt-check` plus `lint`, and the pre-commit hook (installed
# by `make hooks`) runs `fmt-check`. Fix lint at the source — never add
# //nolint (see .golangci.yml).
# ---------------------------------------------------------------------------

# Format everything: Go (goimports import-grouping, then gofmt -s) and
# TypeScript/JS/CSS (prettier). Idempotent — a no-op once clean.
# Depends on dev-deps so `prettier` (a root pnpm-workspace devDependency) is
# installed first — otherwise a fresh worktree fails with "prettier not found".
fmt: dev-deps
	@echo "→ goimports (Go import grouping)"
	@$(GOIMPORTS) -w $(GO_FILES)
	@echo "→ gofmt -s (Go)"
	@gofmt -s -w $(GO_FILES)
	@echo "→ prettier (TypeScript/JS/CSS)"
	@pnpm exec prettier --log-level warn --write $(PRETTIER_GLOBS)
	@echo "✓ formatted"

# Alias: the go-lang skill and CONTRIBUTING both reference `make format`.
format: fmt

# No-write twin of `fmt`. Non-zero (listing offenders) if anything is
# unformatted. This is the CI format gate and the pre-commit hook.
# Depends on dev-deps so `prettier` is present on a fresh worktree (see `fmt`).
fmt-check: dev-deps
	@bad=$$(gofmt -s -l $(GO_FILES)); [ -z "$$bad" ] || { echo "✗ gofmt — run 'make fmt':"; echo "$$bad"; exit 1; }
	@bad=$$($(GOIMPORTS) -l $(GO_FILES)); [ -z "$$bad" ] || { echo "✗ goimports — run 'make fmt':"; echo "$$bad"; exit 1; }
	@pnpm exec prettier --log-level warn --check $(PRETTIER_GLOBS)
	@echo "✓ formatting clean"

# Static analysis: golangci-lint per Go module (.golangci.yml) + tsc --noEmit
# per TypeScript package. Depends on collective-mcp-deps so the @collective/
# mcp-tools workspace package is built first — collective-mcp's typecheck
# resolves its types from mcp-tools/dist.
# golangci-lint shares ONE cache across all git worktrees by default
# (~/Library/Caches/golangci-lint, keyed by absolute file path). Parallel
# worktrees therefore poison each other: after a worktree is removed post-merge,
# its stale entries bleed into surviving trees as "no such file or directory"
# warnings followed by a phantom errcheck failure. Scope the cache to THIS
# checkout instead — $(CURDIR) is absolute, so it survives the `cd $$m` below —
# giving each worktree a cache that dies with it. GOLANGCI_LINT_CACHE is the env
# var golangci-lint v2 honors for its cache dir (falls back to GOCACHE/XDG).
lint: export GOLANGCI_LINT_CACHE := $(CURDIR)/.golangci-cache
lint: collective-mcp-deps
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint not found — see https://golangci-lint.run/welcome/install/ (v2.x)"; exit 1; }
	@cleaned=0; [ -t 1 ] && color=always || color=never; \
	for m in $(GO_MODULES); do \
		echo "→ golangci-lint $$m"; \
		out=$$( cd $$m && golangci-lint run --color $$color ./... 2>&1 ); rc=$$?; \
		if [ $$rc -ne 0 ] && [ $$cleaned = 0 ] && printf '%s' "$$out" | grep -q 'no such file or directory'; then \
			echo "  ↳ stale cross-worktree cache entry — clearing golangci cache, retrying once"; \
			golangci-lint cache clean; cleaned=1; \
			out=$$( cd $$m && golangci-lint run --color $$color ./... 2>&1 ); rc=$$?; \
		fi; \
		[ -n "$$out" ] && printf '%s\n' "$$out"; \
		[ $$rc = 0 ] || exit 1; \
	done
	@for p in $(TS_PACKAGES); do echo "→ tsc $$p"; ( cd $$p && pnpm exec tsc --noEmit ) || exit 1; done
	@echo "✓ lint clean"

# Local rehearsal of the CI quality gates (no infra needed).
check: gowork-sum-check fmt-check lint test

# go.work.sum must already hold every checksum a workspace build asks for, or
# any go command appends the missing lines and they ride along in unrelated
# commits. Loading every module's packages shows it. It comes first in `check`:
# lint would update the file before the check looked.
gowork-sum-check:
	@before=$$(git hash-object go.work.sum); \
	mods=$$(go list -m -f '{{.Dir}}/...') || exit 1; \
	go list -deps -test $$mods >/dev/null || exit 1; \
	[ "$$before" = "$$(git hash-object go.work.sum)" ] || { \
		echo "✗ go.work.sum was incomplete and Go has updated it. Commit it with the change that needs it."; \
		git --no-pager diff -- go.work.sum; exit 1; }

# Install the version-controlled git hooks (pre-commit → fmt-check). Idempotent.
hooks:
	@git config core.hooksPath .githooks
	@echo "✓ git hooks installed (core.hooksPath=.githooks); pre-commit now runs 'make fmt-check'"

test-e2e:
	@./tests/e2e/run-all.sh

test-e2e-W0:
	@./tests/e2e/W0-tenant-and-rbac.sh

test-e2e-00:
	@./tests/e2e/00-health.sh

test-e2e-01:
	@./tests/e2e/01-first-interaction.sh

test-e2e-02:
	@./tests/e2e/02-access-control.sh

test-e2e-03:
	@./tests/e2e/03-observability.sh

test-e2e-06:
	@./tests/e2e/06-capability-probes.sh

test-e2e-07:
	@./tests/e2e/07-questions.sh

test-e2e-08:
	@./tests/e2e/08-notifications.sh

test-e2e-09:
	@./tests/e2e/09-safety-wrapping.sh

test-e2e-10:
	@./tests/e2e/10-llm-agents.sh

test-e2e-11:
	@./tests/e2e/11-workspace-management.sh

test-e2e-12:
	@./tests/e2e/12-permission-changes-live.sh

test-e2e-13:
	@./tests/e2e/13-review-level.sh

test-e2e-15:
	@./tests/e2e/15-agent-builder.sh

test-e2e-16:
	@./tests/e2e/16-ynh-export.sh

test-e2e-17:
	@./tests/e2e/17-billing-reports.sh

test-e2e-18:
	@./tests/e2e/18-channels.sh

test-e2e-19:
	@./tests/e2e/19-onboarding.sh

test-e2e-20:
	@./tests/e2e/20-inbound-channels.sh

test-e2e-21:
	@./tests/e2e/21-demand-signals.sh

test-e2e-22:
	@./tests/e2e/22-billing-admin-rbac.sh

test-e2e-23:
	@./tests/e2e/23-gap-reports.sh

test-e2e-24:
	@./tests/e2e/24-agent-suggestions.sh

test-e2e-25:
	@./tests/e2e/25-demand-retention.sh

test-e2e-26:
	@./tests/e2e/26-agent-recommendations.sh

test-e2e-27:
	@./tests/e2e/27-partner-runtime.sh

test-e2e-28:
	@./tests/e2e/28-recognition-dashboards.sh

test-e2e-29:
	@./tests/e2e/29-admin-console.sh

test-e2e-30:
	@./tests/e2e/30-consultancy-level.sh

test-e2e-31:
	@./tests/e2e/31-collaboration-workspaces.sh

test-e2e-32:
	@./tests/e2e/32-contractor-network.sh

test-e2e-34:
	@./tests/e2e/34-consultancy-sla.sh
	@./tests/e2e/33-discussion-forums.sh

test-e2e-35:
	@./tests/e2e/35-billing-cli.sh

test-e2e-36:
	@./tests/e2e/36-interaction-deletion.sh

test-e2e-37:
	@./tests/e2e/37-consent-management.sh

test-e2e-38:
	@./tests/e2e/38-agent-withdrawal.sh

test-e2e-39:
	@./tests/e2e/39-fr31-intervene.sh

test-e2e-40:
	@./tests/e2e/40-concierge-tool-use.sh

test-e2e-60:
	@./tests/e2e/60-runtime-skill-injection.sh

test-e2e-61:
	@./tests/e2e/61-bronze-smoke-run.sh

test-e2e-62:
	@./tests/e2e/62-silver-evals.sh

test-e2e-63:
	@./tests/e2e/63-trigger-evals.sh

test-e2e-64:
	@./tests/e2e/64-gold-regression.sh

test-e2e-65:
	@./tests/e2e/65-skill-marketplace.sh

test-e2e-66:
	@./tests/e2e/66-skill-import-provenance.sh

test-e2e-67:
	@./tests/e2e/67-member-offboarding.sh

test-e2e-68:
	@./tests/e2e/68-schedule-spine.sh

test-e2e-70:
	@./tests/e2e/70-external-skill-drift-lifecycle.sh

test-e2e-71:
	@./tests/e2e/71-agent-evals.sh

test-e2e-72:
	@./tests/e2e/72-concierge-journey-evals.sh

test-e2e-73:
	@./tests/e2e/73-primary-skill-classification.sh

test-e2e-74:
	@./tests/e2e/74-routing-candidates.sh

test-e2e-75:
	@./tests/e2e/75-inbound-webhook-trust.sh

test-e2e-76:
	@./tests/e2e/76-workspace-ownership.sh

test-e2e-77:
	@./tests/e2e/77-proving-handles.sh

test-e2e-78:
	@./tests/e2e/78-evals-token.sh

test-e2e-79:
	@./tests/e2e/79-evals-from-ci-and-agent.sh

test-e2e-44:
	@./tests/e2e/44-tasks-first-class.sh

test-e2e-45:
	@./tests/e2e/45-identity-moment.sh

test-e2e-46:
	@./tests/e2e/46-deepen-and-graduate.sh

test-e2e-47:
	@./tests/e2e/47-store-spine.sh

test-e2e-48:
	@./tests/e2e/48-forum-retention.sh

test-e2e-51:
	@./tests/e2e/51-template-agents.sh

test-e2e-52:
	@./tests/e2e/52-associate-visibility.sh

test-e2e-53:
	@./tests/e2e/53-email-integration.sh

test-e2e-54:
	@./tests/e2e/54-agent-ownership-transfer.sh

test-e2e-55:
	@./tests/e2e/55-partner-invite.sh

test-e2e-56:
	@./tests/e2e/56-cost-metering.sh

test-e2e-57:
	@./tests/e2e/57-multi-vendor-byok.sh

test-e2e-58:
	@./tests/e2e/58-true-cost-distribution.sh

test-e2e-59:
	@./tests/e2e/59-external-identity-resolution.sh

test-reset:
	@./tests/e2e/reset.sh

test-status:
	@if [ -f tests/e2e/last-run.json ]; then \
		cat tests/e2e/last-run.json; \
	else \
		echo '{"ok": null, "reason": "no run yet — run make test-e2e first"}'; \
	fi

ci: test test-reset test-e2e
	@echo "✓ CI rehearsal complete"

# Local mirror of CI's diff-coverage gate (#58 / ADR-0036): fails if <60% of the
# Go statement-lines this branch changed (vs develop) are unit-covered. Excludes
# the *_store.go + main.go seam/wiring. Runs only the changed modules, so it's fast.
diff-cover:
	@./tools/sensors/diff-coverage.sh

install:
	@command -v air >/dev/null 2>&1 || { echo "Installing air..."; go install github.com/air-verse/air@latest; }
	@command -v mprocs >/dev/null 2>&1 || { \
		command -v brew >/dev/null 2>&1 || { echo "mprocs is missing and Homebrew isn't installed — install Homebrew (https://brew.sh) or install mprocs manually."; exit 1; }; \
		echo "Installing mprocs via Homebrew..."; brew install mprocs; \
	}
	@command -v pnpm >/dev/null 2>&1 || { \
		echo "Activating pnpm via corepack..."; \
		command -v corepack >/dev/null 2>&1 || { echo "corepack not found — install Node 16.10+ or run 'npm install -g pnpm' manually."; exit 1; }; \
		corepack enable && corepack prepare pnpm@latest --activate; \
	}
	pnpm install

docs:
	@PID=$$(lsof -nP -iTCP:3000 -sTCP:LISTEN -t 2>/dev/null); \
	  if [ -n "$$PID" ]; then echo "Releasing port 3000 from stale PID $$PID"; kill $$PID; sleep 1; fi
	@echo "Serving Collective docs on http://localhost:3000"
	@echo "  Open the URL in a browser. Ctrl-C to stop."
	@echo
	@cd docs && python3 -m http.server 3000 --bind 127.0.0.1

docs-check:
	@./tools/docs-check.sh

# 1:1 check between tests/e2e/*.sh chapter scripts and docs/feature-reference/order.yaml
# e2e entries (ADR-0117/0118 cost-split closeout, #432): catches a script added
# without a manifest entry, a manifest entry with no script, a chapter-number
# collision (the #450 footgun), or two entries pointing at the same script.
e2e-order-check:
	@./tools/e2e-order-check.sh

# Validate every skill and agent under .agents/: frontmatter, referenced paths,
# evals, plugin manifests, marketplaces and (user-facing) CLI-verb drift. Always
# runs in CI.
check-skills:
	@./tools/skills-check.sh

# Enforce the mechanically-decidable ADR-0157 path-convention rules (S3 no
# snake_case, S4 no bare top-level RPC verbs) against every registered /v1
# route. Grandfathers today's known offenders; only fails on new/changed
# violations. Always runs in CI — see docs/architecture/adr/0157-http-api-path-conventions.md.
api-lint:
	@./tools/api-lint.sh

# Lock in the abstraction line (0.6-closeout S8, #435): AWS must stay in
# infra/deploy — services/, libs/, adapters/, and domain/ may never import
# aws-sdk-go(-v2) or aws-sdk/@aws-sdk. Always runs in CI (abstraction-check job).
check-aws-abstraction:
	@./tools/aws-abstraction-check.sh

check-collective-css-regrow:
	@./tools/collective-css-regrow-check.sh

# Regenerate docs/architecture/adr/INDEX.md — a derived, flat index of every ADR
# (number, title, status, supersedes/superseded-by) parsed from the ADR headers.
# Review the diff and commit. See docs/architecture/adr/README.md.
adr-index:
	@./tools/adr-index.sh

# CI gate: fail if two ADRs share a number, or if INDEX.md is stale vs the ADR
# files. Cheap; always runs in CI.
adr-index-check:
	@./tools/adr-index.sh --check

# ADR-0178 Part 1 §4 moratorium lint: flags new top-level services/gateway/*.go
# files whose prefix isn't in services/gateway/DOMAINS.md's allow-list.
# Advisory only (always exits 0) — visible in CI, doesn't hard-block, matching
# the ADR-0157 phase-in precedent.
gateway-domain-check:
	@./tools/gateway-domain-check.sh

# Regenerate the Gateway Swagger 2.0 spec from swaggo/swag handler annotations.
# Installs swag automatically if not present. Output: docs/protocol/openapi/gateway.yaml.
# See docs/protocol/openapi/README.md for how to add annotations to new endpoints.
generate-api-spec:
	@echo "→ generating OpenAPI spec (gateway)"
	@command -v swag >/dev/null 2>&1 || go install github.com/swaggo/swag/cmd/swag@latest
	@cd services/gateway && swag init \
		-g main.go \
		-d . \
		-o ../../docs/protocol/openapi \
		--outputTypes yaml \
		--parseDependency \
		--parseInternal \
		--quiet
	@mv docs/protocol/openapi/swagger.yaml docs/protocol/openapi/gateway.yaml
	@echo "✓ docs/protocol/openapi/gateway.yaml"

# ---- MCP Inspector -----------------------------------------------------------
#
# inspect-mcp-stdio: build the stdio adapter then open the MCP Inspector
#   pointed at it. The inspector launches a browser UI on a random port.
#   Token is read from ~/.collective/token (run `collective login` first).
#
# inspect-mcp-http: open the MCP Inspector pointed at the running HTTP adapter
#   on :7201. Requires `make dev` (or at least `make dev-infra` + the services).
#   Auth via Bearer token — get one with: collective login  (or see instructions below).

inspect-mcp-stdio: collective-mcp-deps
	@echo "Building mcp-tools + mcp-stdio..."
	@cd adapters/mcp-tools && pnpm run build
	@cd adapters/mcp-stdio && pnpm run build
	@echo "Launching MCP Inspector → stdio transport"
	@echo "  Token source: \$$COLLECTIVE_TOKEN or ~/.collective/token"
	@echo "  Ctrl-C to stop."
	@echo
	npx --yes @modelcontextprotocol/inspector $(CURDIR)/adapters/mcp-stdio/dist/collective-mcp

inspect-mcp-http:
	@if ! curl -sf http://localhost:7201/health >/dev/null 2>&1; then \
		echo "collective-mcp HTTP adapter is not running on :7201."; \
		echo "Run 'make dev' (or 'make dev-infra' + start the services) first."; \
		exit 1; \
	fi
	@echo "Launching MCP Inspector (HTTP transport)"
	@echo ""
	@echo "  In the Inspector UI:"
	@echo "    1. Transport:  Streamable HTTP"
	@echo "    2. URL:        http://localhost:7201/mcp"
	@echo "    3. Authentication → Bearer Token"
	@echo "       Get a token:"
	@echo "         curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \\"
	@echo "           -d 'grant_type=password&client_id=collective-platform&username=kai&password=dev&scope=openid' \\"
	@echo "           | python3 -c \"import json,sys; print(json.load(sys.stdin)['access_token'])\""
	@echo "    4. Paste the token into the Bearer Token field, then Connect."
	@echo ""
	npx --yes @modelcontextprotocol/inspector

clean:
	docker compose down -v
	rm -rf services/*/tmp services/*/node_modules services/*/dist
