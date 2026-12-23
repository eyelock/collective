# Sensor reference fixtures

Each directory here is a **reference fixture**: a tree with a known answer that
`ynh check --calibrate` runs a sensor against, to prove the sensor still
detects what it claims to.

Why that needs proving at all: a sensor is a command plus an expectation about
its exit code. If the command quietly stops examining anything — a config
change excluding a directory, an upgrade renaming a rule, a path that no longer
matches — it exits 0 and the gate reports **green**. Everything else in the
harness depends on sensors telling the truth: the ratchet forgives against
their output, and any yield figure derives from their verdicts. A sensor that
has quietly stopped working makes every other control decorative while
appearing to function.

```bash
ynh check local/collective-dev --calibrate
```

## What is here

| Fixture | Sensor | Expect | The defect it contains |
|---|---|---|---|
| `lint-dirty/` | `lint` | `fail` | errcheck, ineffassign and a `%d`-with-a-string printf violation |
| `coverage-dirty/` | `coverage` | `fail` | a package with statements and no tests — 0% coverage |
| `suppressions-dirty/` | `suppressions` | `fail` | a `//nolint` directive |
| `docs-check-dirty/` | `docs-check` | `fail` | an `order.yaml` entry with no file, and a doc with no entry |
| `web-health-down/` | `web-health` | `fail` | a targets file naming ports nothing listens on |

`expect: "fail"` is the case that matters. A sensor that PASSES a fixture built
to trip it is a sensor that is no longer observing.

## How they are wired

Two things had to be true before any of this could work, and both are easy to
get wrong in a way that still looks like it works.

**The sensor must run the real script.** `--calibrate` executes the sensor with
the fixture as its working directory. The manifest therefore resolves each
script from the harness directory — `"$YNH_HARNESS_DIR/tools/sensors/lint.sh"` — rather than as `./tools/sensors/lint.sh`, which does not
exist relative to a fixture. With the relative form, `sh` exited 127, ynh read
that as a non-zero exit, and an **empty** fixture reported `calibrated`. That
is a calibration that proves nothing, dressed as one that proves something.

> **That prefix was a workaround for
> [ynh#293](https://github.com/eyelock/ynh/issues/293), which is now fixed.**
> ynh runs each sensor as `/bin/sh -c "<command>"`, and `/bin/sh` always
> starts, so a command that could not be found returned sh's 127 rather than
> reaching the "could not start" path. Any non-zero mapped to `fail`, which
> *matches* `expect: "fail"` — an empty or deleted sensor calibrated
> successfully, and a plain `ynh check` recorded the same 127 as accepted debt
> on the next `--update-baseline`. Green forever, having never run.
>
> [ynh#294](https://github.com/eyelock/ynh/pull/294) closed that on
> 2026-08-31. Both `ynh check` and `--calibrate` now treat 126 and 127 as a
> broken gate — exit 2, "the sensor's command did not run" — rather than a
> finding. Confirmed against the installed build by pointing a sensor at a
> path that does not exist; it errors instead of reporting `calibrated`.
>
> **The prefix stays, but as defence rather than necessity.** A sensor must
> still analyse the working directory it is pointed at (see below), and an
> absolute path to the script makes that separation obvious at a glance. If
> you add a sensor, use the same prefix for consistency. Dropping it across
> all five is now safe, and would be a legitimate cleanup — the empty-fixture
> check below is how you would confirm it.

**The sensor must analyse the working directory.** These scripts used to `cd`
to their own repository root, which would make them examine Collective no
matter what directory they were pointed at — the fixture would again be inert.
They now take the working directory as the tree under test.

Each Go fixture carries its **own `go.work`**, so Go resolves the module
against that rather than walking up to the repository's workspace and refusing
it. `gowork_flag` in `lib.sh` judges a module against the nearest `go.work`
above it and accepts both a `use ./mod` line and a `use ( ... )` block entry;
a workspace that does not list the module gets `GOWORK=off`. And `go_modules` in `lib.sh` skips `tools/sensors/fixtures/` during a
normal sweep, so these deliberately-broken modules are not reported as findings
against the repository — the exclusion is keyed on a path prefix that only
exists when the sweep starts at the repository root, so under `--calibrate` the
fixture is still observed.

## Changing a fixture

A fixture that no longer contains the defect it names silently stops proving
anything, so after any edit, check that it still bites:

```bash
# Break the sensor's detection on purpose, then calibrate. It must report
# FAILED — "the sensor passed a fixture built to trip it".
ynh check local/collective-dev --calibrate --only lint
```

That check is safe to run here precisely because these fixtures are read-only
inputs — nothing in the repository depends on their contents compiling or
passing.

## Why four sensors have no fixture

Not an oversight, and worth stating so nobody adds a fixture that proves
nothing:

- **`diff-coverage`** takes a *git range* as its input, not a directory. Its
  verdict comes from `git diff` against the merge-base with develop, so a
  static fixture directory cannot determine what it measures. A fixture would
  calibrate against whatever the current branch happens to have changed, which
  is not a known answer. Its gate logic is unit-tested in `tools/diffcov`.
- **`e2e-status`** is a `files` sensor. ynh derives no verdict from a file
  glob, so there is nothing for a reference to compare against; it is checked
  by the freshness gate instead.
- **`build`** and **`unit-tests`** run `make`, which does not exist relative to
  a fixture directory. They would "fail" a fixture because the command could
  not start, which is exactly the false positive described above. `make` fails
  honestly on a broken tree already, so the value here is low and the risk of a
  meaningless green is not.
