# Partner Workspace

A Partner Workspace is the assistants-pattern instance owned by each Partner. Every Partner has exactly one workspace; every workspace belongs to exactly one Partner.

A workspace contains:

- **Plugins** — bundles of related agents, skills, and configuration (e.g., "event-planning" plugin)
- **Skills** — agentskills.io-compliant SKILL.md files describing a single capability
- **Personas** — composed agent definitions referencing skills via `includes`
- **Manifests** — vendor-neutral plugin manifests (.agents/harness/, .claude-plugin/, .cursor-plugin/)
- **Access policies** — per-consumer ACL rules for each published capability
- **Identity** — Partner profile metadata: name, domains, contact preferences

## Reference Implementation

`github.com/eyelock/assistants` is the eyelock team's own Partner Workspace — the "eating own cooking" reference. The patterns there feed the schema and starter template here.
