# ADR-0027: Claude Code hooks bridge YNH sensors into the active runtime

**Status:** Accepted
**Implementation:** Implemented — `tools/hooks/after-edit-sensor.sh` + `tools/hooks/on-stop-full-sensors.sh`, wired in `.claude/settings.json`.
**Date:** 2026-05-23
**Supersedes:** —
**Superseded by:** —

## Context

YNH (`.agents/harness/plugin.json`) declares the platform's sensors:

| Sensor | Source | Category |
|---|---|---|
| `build` | `make build` | maintainability |
| `unit-tests` | `make test` | behaviour |
| `e2e-status` | `tests/e2e/last-run.json` | behaviour |
| `coverage` | `./tools/sensors/coverage.sh` | maintainability |
| `web-health` | `./tools/sensors/web-health.sh` | maintainability |
| `lint` | `./tools/sensors/lint.sh` | maintainability |

These run, via YNH-defined hook wiring, in YNH's `strict` and `coverage` profiles. **But YNH isn't always the active runtime.** When developers (or a developer's Claude Code session) work via Claude Code directly, YNH never gets a hook into the loop — its profile-conditional `after_tool` hooks never fire. The sensor declarations are still authoritative; nothing actually invokes them.

Symptom: overall coverage can fall silently when nothing was running the coverage sensor between turns.

## Decision

**Claude Code's `.claude/settings.json` hooks call YNH's sensor scripts directly.** YNH remains the declarative source of truth (`plugin.json` lists what sensors exist and what each is for); Claude Code is the thin wiring that fires them in the active runtime.

Two wired hooks:

| Event | Hook | Behaviour |
|---|---|---|
| `after_tool` matching `Edit\|Write` | `tools/hooks/after-edit-sensor.sh` | Runs `go build` + `go vet` on the touched module. **Exit 2 + stderr on failure = Claude Code blocks** the agent's next step until the build is green. |
| `on_stop` | `tools/hooks/on-stop-full-sensors.sh` | Runs the full sensor suite (build / lint / unit-tests / coverage / web-health / e2e-status), writes per-sensor outputs to `tools/sensors/.last/`, surfaces a one-line-per-sensor summary on stdout. **Non-blocking** (informs, doesn't gate) — the agent is expected to bring red sensors to green before the user has to ask. |

The split is "fast-and-blocking vs. comprehensive-and-informing":

- After-edit must be cheap enough to run after every edit (one module's `go build` is ~1s) so a blocker is felt at the right moment.
- On-stop can be heavier (10–15s including coverage analysis) because it runs only once per turn.

## Consequences

### Positive

- **Sensor declarations stay in one place** (YNH `plugin.json`). When we add a new sensor, the YNH side updates; Claude Code automatically picks it up because the on-stop hook reads from the same script paths.
- **Coverage stops silently rotting.** Drift surfaces on every turn via the on-stop summary, with a delta vs the previous run.
- **Build breakage caught at the moment of introduction**, not at commit time, not at CI time.
- **Bridge works for any runtime**: same hook scripts could be invoked by YNH directly when YNH IS driving (the YNH `strict` profile's existing `build-touched.sh` is now redundant with this hook). We can deprecate the YNH-side `after_tool` in a follow-up.

### Negative

- **Two hook sources of truth** until we deprecate the YNH-side ones (`build-touched.sh` etc). Acceptable in the interim; clean up later.
- **on-stop runs every turn**, even when the agent only read a file. ~3–15s overhead per turn. Mitigated by: most sensors are fast; coverage is the slowest (~10s) but is worth it to catch drift.
- **No fan-out across modules** on after-edit: changing one module's API can break dependent modules and the per-module `go build` won't catch it. The on-stop full-build does. (Could be improved by detecting cross-module deps via `go list -deps`.)

### Neutral

- **Hooks are shell scripts** — consistent with the existing `tools/hooks/*.sh` family. New maintainers don't need new tooling.

## Alternatives considered

### Make YNH drive the loop directly

Run the developer's session via `ynh run collective-dev --profile strict`. Then YNH's profile-conditional hooks fire as designed.

Rejected:
- Adds an extra runtime layer for the most common workflow (Claude Code is the day-to-day tool)
- The aim is to use YNH's surfaces from the active Claude Code runtime, not to switch runtimes
- The bridge is one config block; the alternative is a workflow change for every contributor

### Make the sensor scripts themselves enforce gates

Have `coverage.sh` exit non-zero if overall coverage drops by more than 0.5pp vs the previous run.

Rejected:
- Sensors are *measurements*, not *policies*. Same script should be runnable in multiple contexts (manual debugging, CI report, gating) — coupling policy into the script forecloses the other uses.
- Policy belongs at the hook layer, where it's contextual ("during normal dev: warn; on git push: block"). The hook can make threshold decisions; the sensor stays a pure measurement.

### CI-only gating (no local hooks)

Let coverage / lint / etc. only enforce in CI on push.

Rejected:
- Round-trip is too slow (push → wait → CI → fail → fix → push again)
- The point is to catch the breakage at the moment of introduction
- CI runs have a cost — local enforcement reduces it

## References

- [`.agents/harness/plugin.json`](../../../.agents/harness/plugin.json) — authoritative sensor declarations
- [`tools/hooks/after-edit-sensor.sh`](../../../tools/hooks/after-edit-sensor.sh) — the after-edit gate
- [`tools/hooks/on-stop-full-sensors.sh`](../../../tools/hooks/on-stop-full-sensors.sh) — the on-stop sweep
- [`.claude/settings.json`](../../../.claude/settings.json) — the wiring
- ADR-0023 (htmx + Pico) — separate concern but illustrates the same "minimal layer" preference
