---
name: collective-docs
description: Documentation standards for the Collective platform — Diataxis quadrant map, type-classification rules, the E2E-double constraint on feature-reference/, image-placeholder policy, where new docs live, and the do-not-touch list. Load this before writing, reviewing, or restructuring any doc under docs/.
metadata:
  last-verified: "2026-06-24"
  audit-issue: "317"
---

# Collective Docs — standards and pattern

## The four Diataxis quadrants, mapped to this repo

Diataxis defines four documentation types by *need*:

| Quadrant | User need | Characteristic | Our folder |
|---|---|---|---|
| **Tutorial** | Learning a skill for the first time | Step-by-step, safe environment, beginner, web-UI only | `docs/tutorial/` |
| **How-to guide** | Get something specific done | Goal-directed, assumes competence, practical over complete | `docs/guides/`, `docs/runbooks/` |
| **Explanation** | Understand *why* / the conceptual model | Discursive, no steps, distance from active work | `docs/concepts/` |
| **Reference** | Look up a fact while working | Complete, neutral, describes machinery, mirrors product structure | `docs/protocol/`, `docs/architecture/schema.md` |

### Classifying a document — four questions

Ask these in order to assign a type:

1. **Is the reader a first-timer learning by doing?** → Tutorial. Keep it web-UI only, no curl/UUIDs, show every result, do not explain *why* mid-step.
2. **Does the reader already know what they want and just need the steps?** → How-to guide. Name it "How to X" or "X-setup". Omit context that doesn't help them finish.
3. **Is the reader trying to understand *why* things work this way?** → Explanation. No steps. Allowed to be conversational. Lives in `docs/concepts/`.
4. **Does the reader need to look up a specific value, shape, or contract?** → Reference. Neutral description only. Lives in `docs/protocol/` or `docs/architecture/schema.md`.

When a doc wants to be two types simultaneously, split it. The integration guides are a canonical example: `docs/guides/integrations.md` (explanation of the ownership model) + `docs/guides/slack-app-setup.md` (how-to).

---

## The `docs/feature-reference/` special case — E2E doubles

**`docs/feature-reference/` files are developer walkthroughs that double as E2E test specifications.** They serve two masters:

1. Human-readable walkthroughs of every platform capability (developer/contributor audience)
2. **E2E test specifications** — every T-numbered assertion (`T1.12`, `T3.4`) maps 1:1 to a line in `tests/e2e/NN-*.sh`. `manual-test-plan.md` is a CI failure index.

**Constraints that follow from this dual role:**
- T-numbers must never be renumbered — CI output references them
- The "Expected:" blocks must stay in sync with the actual E2E scripts
- When a platform behaviour changes, update BOTH the `.md` and the `.sh` in the same commit
- `docs/feature-reference/order.yaml` must match the actual files (`make docs-check` verifies this)
- These files are developer/contributor facing — raw `curl`, UUIDs, and SQL is appropriate here

**`docs/tutorial/` is the Diataxis tutorial section** — web-UI only, beginner-focused, no T-numbers. These are separate concerns now.

---

## Where new docs live

| What you're writing | Where it goes | Notes |
|---|---|---|
| Beginner learning arc, web-UI only | `docs/tutorial/` | No T-numbers, no curl, no UUIDs; `your-first-session.md` is the entry point |
| How to do one specific thing | `docs/guides/` for Partners; `docs/runbooks/` for operators | Name: "How to X" or "X setup" |
| Why something works the way it does | `docs/concepts/` | |
| Complete description of an HTTP endpoint / event / MCP tool | `docs/protocol/` | Mirror the product structure |
| Database table or schema shape | `docs/architecture/schema.md` | |
| Feature walkthrough with E2E assertions | `docs/feature-reference/` | See E2E constraints above |
| Operational runbook | `docs/runbooks/` | |

**Never touch:** `docs/architecture/adr/`. ADRs are immutable (superseded, never edited — ADR-0001).

---

## Audience tagging — the /help serve gate

Every `.md` file under `docs/` must declare its intended audience on its **first line**:

```
<!-- audience: user -->
```

Valid labels:

| Label | Who it's for | Served by /help? |
|---|---|---|
| `user` | Production Partners using the platform | **Yes** |
| `operator` | The person deploying and administering the installation | No |
| `contributor` | Platform developers — local dev, E2E, internals | No |

**Fail-closed rule:** the in-app Help button (`/help/`) serves **only** `audience: user` pages. A missing or wrong tag returns 404 — even if the page is in `guides/`, `tutorial/`, or `protocol/`. `make docs` (the full docsify site) shows everything regardless.

**A CI test enforces this:** `TestHelpAudienceTagsCoverage` in `services/web/helpdocs_test.go` walks every `.md` in the embedded paths and fails if any tag is absent or invalid. New pages that forget the tag are blocked at runtime AND caught in CI.

**Split mixed-audience pages.** If a page contains both user-facing steps and developer internals (like `make dev` commands, localhost ports, or E2E script references), split it into separate files — one per audience — rather than stripping content. The `email-setup.md` → `operator` + `runbooks/dev/email-dev.md` → `contributor` split is the canonical example.

**Where to put the tag:**

- Place `<!-- audience: X -->` on line 1, before the `#` title.
- It renders as an invisible HTML comment in docsify (both the full site and /help).
- Shell control files (`_sidebar.md`, `_navbar.md`, `_sidebar.help.md`) are exempt — they are not content pages.

---

## Content rules by type

### Tutorials (beginner learning arc in `docs/tutorial/`)

- Web UI only — no `curl`, no UUIDs, no psql
- Every step produces a visible, comprehensible result
- No explanations mid-step ("why" is a link, not a paragraph)
- No alternatives or options — pick the right path and walk it
- End with "What's next?" pointing to the natural follow-on
- Test it with a real account in a fresh browser session before marking done

### How-to guides

- Title names the goal: "How to…", "Setting up…", "Connecting…"
- Open with one sentence: what you'll have done when you finish
- State prerequisites explicitly
- Practical over complete — if a flag is rarely used, link to reference rather than listing it
- No history or context mid-guide — if it matters, it goes in a concepts doc
- CLI commands in "Going deeper" links, not mid-guide, unless the guide is explicitly CLI-only

### Explanation docs (`docs/concepts/`)

- No steps, no numbered lists, no "click X"
- Permitted: diagrams, tables for comparison, prose with sub-headings
- Answers "why" and "what does this mean" — not "how"
- Safe to read away from a running system
- Ends with links: "See how to do this" → relevant how-to or tutorial

### Reference docs (`docs/protocol/`)

- Neutral description only — no marketing, no opinion, no recipes
- Mirrors the product structure (one section per service, one row per endpoint)
- Every field documented; every status code explained
- When you change a handler, update the reference in the same commit

---

## Image placeholder policy

The Collective web UI is actively evolving. Use placeholders now; swap in screenshots once a surface stabilises.

**Standard format:**

```
> 📷 **[Screenshot: describe the page, its state, and what the reader should orient on]**
```

**Use for (high value, stable concepts):**
- Dashboard overview with real activity in the stream
- Agent detail tab row (Setup / Engage / Skills / Permissions / Compliance / Activity)
- ACL editor — the Edit ACLs form and the Preview panel
- Agent builder wizard progression (which step, what fields)
- Context Directory — the filterable list layout
- Sidebar structure (left-hand nav groups)

**Do not use for:**
- Modal forms (they change too often)
- Filter pill states or empty states
- Any surface currently mid-sprint
- Anything the surrounding text already describes clearly in words

---

## OpenAPI specs

The `docs/protocol/openapi/` directory holds machine-readable OpenAPI 3.0 specs per service. These are **generated**, not hand-written.

**Generation:** `swaggo/swag` reads `// @Summary`, `// @Router`, `// @Param`, `// @Success`, `// @Failure` comments from Go handlers. Run `make generate-api-spec` to regenerate.

**What belongs where:**
- `docs/protocol/api.md` — prose narrative: auth model, silent denial, pagination, the *why* behind shapes. For humans.
- `docs/protocol/openapi/<service>.yaml` — machine-readable contract: shapes, status codes, parameter types. For tooling.
- `docs/protocol/api-explorer.md` — the Scalar UI embed page

**When adding a new endpoint:** add handler annotations before opening the PR. A future CI job (`docs-api-check`) will validate specs are not stale.

**Never hand-edit the generated YAML files.** Fix the annotation in the handler instead, then regenerate.

---

## The `docs/guides/` type map (current state)

When editing an existing guide, know which type it is now:

| File | Actual type | Notes |
|---|---|---|
| `first-15-minutes.md` | Tutorial | Entry point; web-UI only; keep it beginner-clean |
| `publish-agent.md` | Tutorial | Follows first-15-minutes; keep the arc |
| `access-control.md` | How-to guide | Good as-is |
| `channels.md` | How-to guide | CLI commands belong in "Going deeper", not mid-guide |
| `compliance.md` | How-to guide | Good as-is |
| `email-setup.md` | How-to guide (operator) | Good as-is |
| `slack-app-setup.md` | How-to guide | Good as-is |
| `github-setup.md` | How-to guide | Good as-is |
| `s3-store-setup.md` | How-to guide | Good as-is |
| `jira-setup.md` | How-to guide | Good as-is |
| `engagement-types.md` | Mixed: how-to + explanation | The model description ("why five levels") belongs in `concepts/`; the "how to do each from the UI" belongs here |
| `integrations.md` | Explanation | The ownership model and mental model; keep as orientation doc, not steps |

---

## The `docs/concepts/` section

This section **exists** and holds the three foundational explanation docs:

1. **`docs/concepts/the-collective-model.md`** — what a Collective actually is: a group of trusted peers pooling expertise through agents; the cooperative metaphor; why agents instead of just APIs; attribution and billing as first principles.

2. **`docs/concepts/agents-and-engagement-levels.md`** — the conceptual model: what an agent is, the five engagement levels and when each is the right shape, the identity moment (your agent answers in your name). No steps.

3. **`docs/concepts/access-control-explained.md`** — the mental model: fail-closed, specific beats general, owner always through, what "live" means philosophically. Not the steps (those are in `guides/access-control.md`).

When adding a new concepts doc, keep it pure explanation (no steps) and link it from `_sidebar.md` under the **Concepts** group (between "Get started" and "Guides").

---

## Sidebar structure target

The `_sidebar.md` should reflect the Diataxis quadrants honestly:

```
Welcome
Get started (tutorials)
  Your first 15 minutes
  Publishing your first agent
Concepts (explanation)
  The Collective model
  Agents & engagement levels
  Access control, explained
Guides (how-to)
  [task-specific guides]
Feature reference (developer walkthroughs / E2E specs)
  [feature-reference/ section]
Contracts (reference)
  HTTP API
  Event stream
  MCP tools
Architecture
  Overview
  Database schema
  Decision records (ADRs)
Runbooks (operator how-to)
```

---

## Quality checks before committing a doc

Run through this before marking any doc PR-ready:

- [ ] **Type is clear** — the doc is one Diataxis type, not two. If you wrote steps AND explanation, split them.
- [ ] **Title names the type** — tutorials: "Your first X"; how-tos: "How to X" or "X setup"; concepts: "X, explained" or "Understanding X"; reference: the thing itself (e.g. "HTTP API Reference")
- [ ] **No cross-type pollution** — no "why" in a how-to, no steps in an explanation, no marketing in reference
- [ ] **Prerequisites stated** — every guide and tutorial opens with what the reader must already have done
- [ ] **"Going deeper" links** — every guide ends with 2–4 links to the feature-reference/ chapters that go deeper on the same topic
- [ ] **Image placeholders** — added at high-value orientation points per the policy above
- [ ] **E2E constraint respected** — if you touched a `feature-reference/` file, the T-numbers are intact and `tests/e2e/NN-*.sh` is updated in the same commit
- [ ] **ADRs not touched** — `docs/architecture/adr/` files are immutable; if a decision changed, write a new superseding ADR

---

## Common mistakes to avoid

- **Calling `feature-reference/` "tutorials"** — it's "Feature Reference" or "developer walkthroughs". The learning tutorials live in `tutorial/`.
- **Putting curl commands in Partner-facing guides** — Partners using the web UI don't need them. Link to the feature reference instead.
- **Mixing explanation into how-to guides** — if you wrote a paragraph about *why* the ACL model works a certain way inside a step-by-step guide, move it to the concepts doc.
- **Over-using image placeholders** — one per major orientation point, not one per section.
- **Writing concepts docs that drift into instructions** — if you find yourself writing "click X" in a concepts doc, stop and ask whether this is really a how-to.
- **Editing adr/ files** — leave them. They're historical record.
