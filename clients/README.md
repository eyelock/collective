# Clients

Partner-facing client applications.

| Client | Platform | Language | Phase |
|---|---|---|---|
| `cli/` | Terminal | Go | 1 |
| `web/` | Browser | TypeScript (React/Next.js or Svelte) | 2 |
| `macos/` | Native macOS | SwiftUI | 2 |
| `ios/` | Native iOS | SwiftUI (shared with macOS where possible) | 2/3 |
| `android/` | Native Android | Kotlin / Compose | 3 |

Native-first with web parity — native for deep OS hooks (notifications, Keychain, biometrics, Share sheets, Siri/Shortcuts), web for "anywhere with a browser."

For Phase 1 the tech team uses `clients/cli/` directly; MCP-based tooling connects through the `collective-mcp` adapter.
