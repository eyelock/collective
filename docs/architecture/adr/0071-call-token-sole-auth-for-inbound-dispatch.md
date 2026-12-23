# ADR-0071: Call-token as sole authentication for inbound dispatch

**Status:** Accepted
**Implementation:** Implemented — `INTERNAL_SERVICE_TOKEN` removed repo-wide; `COLLECTIVE_SIGNING_KEY_PEM` required at notifier + gateway startup; call-token verification in `services/gateway/internal_dispatch.go`.
**Date:** 2026-05-30
**Supersedes:** ADR-0038's shared-secret fallback (`INTERNAL_SERVICE_TOKEN`)
**Superseded by:** —

## Context

ADR-0038 introduced two authentication mechanisms for the notifier→gateway
`POST /v1/internal/dispatch` hop:

1. A per-request call-token minted by the notifier (using `libs/auth.Signer`,
   the same collective signing infrastructure as ADR-0026/0032), verified by
   the gateway against its own JWKS.
2. A shared `INTERNAL_SERVICE_TOKEN` secret compared constant-time — a
   backward-compat fallback for deployments without `COLLECTIVE_SIGNING_KEY_PEM`
   configured.

The fallback has served its purpose. All environments can now provision the
signing key. Retaining two auth paths adds code surface, complicates reasoning
about the trust model, and allows soft-skip behaviour (the notifier records
"dispatch skipped: INTERNAL_SERVICE_TOKEN not configured") that silently loses
inbound replies rather than failing loudly.

An additional correctness gap was identified: the notifier was minting tokens
with `GATEWAY_URL` as the issuer, while the gateway verified against
`GATEWAY_PUBLIC_URL`. In dev both default to `http://localhost:7100` so the
bug was latent; in production they can differ and verification would silently
fail.

## Decision

**Call-token is the sole authentication mechanism for the inbound-dispatch hop.**

1. `INTERNAL_SERVICE_TOKEN` and its alias `INBOUND_GATEWAY_TOKEN` are removed
   from all code, configuration, and documentation. No references remain except
   in superseded ADRs (0028, 0038) and this history note.

2. `COLLECTIVE_SIGNING_KEY_PEM` is now **required** on both gateway and
   notifier. Startup fails fast (non-zero exit) if the variable is unset.
   Ephemeral key generation at startup is no longer a permitted fallback.

3. The inbound-dispatch endpoint fails closed: a request without a valid
   call-token receives a 401. There is no fallback path, no soft-skip.

4. **Issuer alignment**: the notifier must sign with the same issuer the
   gateway verifies against. The gateway uses `GATEWAY_PUBLIC_URL` as the
   signer issuer; the notifier now reads `GATEWAY_PUBLIC_URL` (not
   `GATEWAY_URL`) for the same purpose. In dev both default to
   `http://localhost:7100`, so no configuration change is needed for local
   development.

5. Network isolation (ADR-0031 invariant 4) remains the backstop —
   `POST /v1/internal/dispatch` is never publicly routable.

## Dev workflow

`COLLECTIVE_SIGNING_KEY_PEM` is provisioned differently per environment:

- **Dev (local):** `make dev-keys` generates `infra/dev/collective-signing.pem`
  once per machine (gitignored via `*.pem`). `mprocs.yaml` reads it via shell
  command substitution so both gateway and notifier share the same key at
  startup.
- **CI:** The key is generated inline at the start of the "Start services"
  step (`openssl genpkey ...`) and exported as a shell variable used by both
  service start commands in the same script.
- **Production:** Provisioned as a secret and injected as an environment
  variable. The same PEM must be set on both gateway and notifier replicas.

## Consequences

- **Positive:** One auth path, one failure mode, no silent drops. Code size
  reduced (removed `authorizeInternalService`, `assertInboundSender`, and the
  fallback branch in `handleInternalDispatch`).
- **Positive:** Issuer alignment is enforced by configuration and tested.
- **Positive:** Fail-fast startup catches misconfiguration before the service
  accepts traffic.
- **Negative:** Operators who relied on `INTERNAL_SERVICE_TOKEN` as a
  standalone mechanism must provision `COLLECTIVE_SIGNING_KEY_PEM`. This is
  a one-time migration; `make dev-keys` makes it trivial for local dev.
- **Neutral:** `auth.GenerateSigner` is retained for test use only.
