# agy-token-saving-mods

Modular token-saving framework for Google Antigravity CLI (`agy`): **Go Core** (`bin/agy-mods`) + **Persistent TypeScript Worker Host** (Node 24 native `.ts`) communicating over **JSON-RPC 2.0 (stdio)**.

## Architecture

```text
agy-token-saving-mods/
├── core/
│   ├── cmd/agy-mods/main.go        # Single Go binary: daemon/PTY supervisor, `hook` client, `mods`, `models`
│   └── internal/                   # creack/pty, charmbracelet/x/vt, JSON-RPC worker manager, IPC, state, spend, catalog
└── plugins/
    ├── mods-core/
    │   ├── hooks.json              # Calls `agy-mods hook`
    │   └── host/worker-host.ts     # Single persistent Node 24 TS worker hosting all plugins/*.ts
    └── effort-optimizer/           # TypeScript module: Ben's 4-question framework + Orchestrator + Cache Alarm
```

### How it works
- **`agy-mods` (Go daemon + PTY supervisor):** wraps `agy` in a native Go PTY (`creack/pty` + `charmbracelet/x/vt`), hosts a single warm `worker-host.ts` process via JSON-RPC 2.0, and switches `/effort` (standalone) or `/model` (Orchestrator `Planner` + `Executor`) live without leaving the native TUI.
- **`agy-mods hook` (thin Go CLI):** spawned by `agy` hooks in milliseconds, forwards events over `$AGY_MODS_SOCK` to the warm worker (or runs one-shot if `agy` is started directly without `agy-mods`).
- **Dynamic effort catalog:** `agy models` is cached for 12h (no hardcoded model limits) and `/model` navigation detects real slider bounds (`lockedFields`).
- **Clean resume after `terminate`:** sends `Continue.` on re-entry so the already-saved `USER_INPUT` is never duplicated.

## Installation & Tests

```bash
chmod +x install.sh
./install.sh
```

Run tests:

```bash
go test -v -race ./...
npm test
```

## Adding a new TypeScript module

Create `plugins/<my-mod>/plugin.json` and `plugins/<my-mod>/mod.ts`:

```ts
import type { ModRegistrar } from '../mods-core/host/types.ts'

export async function register(api: ModRegistrar) {
  api.on('PreInvocation', async (ctx, event) => {
    return {}
  })
}
```

Register its path in `~/.gemini/mods/registry.json` (or re-run `./install.sh`).
