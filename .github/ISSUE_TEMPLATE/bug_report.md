---
name: Bug Report
about: Something behaves wrongly — a service, the web UI, the CLI, or an e2e chapter
title: "[Bug]: "
labels: bug
assignees: ''
---

## What happened

A clear description of the wrong behaviour. If an agent answered wrongly, quote the answer.

## Where

- **Service(s)/area**: <!-- gateway | registry | web | concierge | logger | meter | notifier | cli | adapters | infra -->
- **Branch + commit**: <!-- `git log --oneline -1` -->
- **Acting as**: <!-- partner username (kai/sam/noor/…) and role; never paste a raw UUID -->

## Reproduce

Prefer an executable reference over prose:

- **E2E test ID** if one covers the path (e.g. `T46.8c`), or the tutorial chapter it belongs in
- Otherwise, numbered steps from a fresh login

1.
2.

## Expected vs actual

- **Expected**:
- **Actual**:

## Evidence

Logs (service log lines, not screenshots of logs), DB rows (`make psql`), or UI screenshots.

```
paste logs here
```

## Standing-rules check (delete lines that don't apply)

- [ ] A raw UUID is shown to or requested from a user (always a bug — ADR rule: names everywhere)
- [ ] A description/body field is single-line (always a bug — rich-text multiline is the default)
- [ ] Work can land on a superseded collaboration rung
- [ ] An agent promised an action it cannot take

## Related decisions

ADRs/FRs this touches, if known (e.g. ADR-0074, FR31): <!-- docs/architecture/adr/ -->
