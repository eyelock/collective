# Domain

Core domain concepts that live inside Collective — schemas, lifecycles, validation, starter templates.

## Concepts

| Concept | Description |
|---|---|
| `partner-workspace/` | The assistants-pattern instance owned by each Partner. Their plugins, skills, personas, access policies, and identity. |

## Why this directory exists

These are not services and not protocol contracts — they're the core nouns of Collective. Services *operate on* these. Protocol contracts describe how they move over the wire. This directory describes what they *are*.
