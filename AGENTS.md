# PROJECT KNOWLEDGE BASE (`agy-token-saving-mods`)

Architecture and coding guide for migrating token-saving mods from `token-saving-mods` (Claude Code) to Google Antigravity CLI (`agy`). Every contributor and AI agent working in this repository **must** follow these conventions.

---

## 1. Architecture Overview

**Go Core (`bin/agy-mods`) + Persistent TypeScript Plugin Host (`sdk/ts/host.ts`) over bidirectional JSON-RPC 2.0 (stdio).**

```text
Antigravity CLI (`agy` inside `agy-mods` PTY)
  ├── Hook event (stdin) ─▶ `agy-mods hook` (thin Go IPC client over `$AGY_MODS_SOCK`)
  │                            │
  │                            ▼
  │                    Go Core (`PTYSupervisor` + `CoreApp` + `worker.Manager`)
  │                       ├─ Built-in local `/mods` & plugin slash commands (0 LLM tokens)
  │                       ├─ Generic reverse-RPC services (`core.*` & `core.pty.*` lease)
  │                       └─ JSON-RPC 2.0 (stdio) ◀───────────────────────────▶ Node 24 (`sdk/ts/host.ts`)
  │                                                                                   ├─ `effort-optimizer` (`BaseMod`)
  │                                                                                   └─ future mods (`plugins/*/mod.ts`)
  └── Live TUI stdin/stdout ─▶ `PTYSupervisor` + `VirtualTerminal` + `FooterBanner`
```

### Repository Structure
```text
agy-token-saving-mods/
├── core/
│   ├── cmd/agy-mods/main.go        # Binary entry point & subcommands (`hook`, `mods`, `config`, `state`, `logs`, `cmd`, PTY run)
│   └── pkg/                        # 100% generic OO Go Core packages (zero mod-specific logic!)
│       ├── catalog/                # Dynamic `agy models` discovery & variant clamping
│       ├── commands/               # Local slash-command parser & `/mods` router
│       ├── config/                 # `~/.gemini/mods/config.json` service + defaults
│       ├── engine/                 # `CoreApp` DI composition root
│       ├── helper/                 # `agy --agent mods-helper --model ... -p` runner + ConversationService cleanup
│       ├── ipc/                    # Unix Domain Socket RPC server/client
│       ├── logx/                   # `StructuredLogger` (levels, 2MB->1MB rotation, ledger, tail)
│       ├── paths/                  # Resolved `~/.gemini/mods*` and repo paths
│       ├── screen/                 # `VirtualTerminal` (`vt.SafeEmulator` + 16-line status bar + cached valid status)
│       ├── spend/                  # Helper-model token/USD accounting
│       ├── state/                  # Per-mod, per-chat, and bypass atomic JSON repositories
│       ├── supervisor/             # `PTYSupervisor` (lease-based control) + `FooterBanner`
│       ├── switches/               # `~/.gemini/mods/switches.json` store
│       ├── sysutil/                # `xdg-open`/`gio open` and `wl-copy`/`xclip`/`xsel`
│       ├── transcript/             # Generic JSONL transcript reader & summarizer
│       └── worker/                 # Persistent Node 24 `PluginHost` process manager & JSON-RPC 2.0 router
├── sdk/ts/                         # TypeScript SDK runtime adapter (loaded by Node 24)
│   ├── base-mod.ts                 # `abstract class BaseMod`
│   ├── context.ts                  # `ModContext` + `PTYLease`
│   ├── host.ts                     # `PluginHost` + `mergeHookResults`
│   ├── transport.ts                # `JsonRpcTransport` (NDJSON stdio)
│   ├── types.ts                    # Shared contracts (`HookEvent`, `ModContextAPI`, `PTYLeaseAPI`, etc.)
│   └── index.ts
├── plugins/                        # Production Antigravity plugins ONLY (no test files inside!)
│   ├── mods-core/                  # `plugin.json`, `hooks.json` (all 6 events), `agents/mods-helper.md`, `skills/mods/`
│   └── effort-optimizer/           # OO implementation of Ben's Effort Optimizer + Cache Alarm
└── tests/                          # Dedicated test suites (zero tests inside `plugins/` or `core/`)
    ├── fixtures/                   # Captured `agy` outputs (`agy models`, `/model` Orchestrator)
    ├── go/                         # Go unit + integration + PTY + JSON-RPC tests
    └── ts/                         # Node 24 TypeScript tests (`node --test`)
```

---

## 2. Strict Boundary: Go Core vs TypeScript Plugins

| Belongs in **Go Core** (`core/pkg/*`) | Belongs in **TypeScript Plugins** (`plugins/<mod>/*`) |
| --- | --- |
| Generic lifecycle plumbing (`hook` IPC, `PluginHost` supervision, `CommandRouter`) | Mod business rules, prompts, heuristics, classifiers |
| Generic `PTYSupervisor` primitives (`tryAcquire`, `readScreen`, `sendKeys`, `promptBar`, `waitReady`, `waitForScreen`, `setInputBuffering`) | Mod-specific TUI automation (e.g., `/model` Orchestrator parser, `/effort` switcher, Cache Alarm threshold checks) |
| Generic config/catalog/transcript/spend/state/log/sysutil services | Mod-specific config interpretation (`EffortScale`, `EffortStateResolver`) |
| No mod names hardcoded anywhere in `core/pkg/*` (except built-in `/mods` switchboard) | Slash command handlers registered via `this.onCommand(...)` |

**Never add effort-specific, routing-specific, vault-specific, or mod-specific structs/parsers into Go Core.** If a future mod needs PTY interaction, terminal overlay, clipboard, URL opening, helper LLM calls, or transcript metrics, add or reuse **generic primitives** on `CoreApp` / `ModContext`.

---

## 3. Generic Core & TypeScript SDK API

### A. Hook Events (`plugins/mods-core/hooks.json` -> `BaseMod.onHook`)
- `mods-core` wires session and turn lifecycle events (`SessionStart`, `PreInvocation`, `PostInvocation`, `Stop`) as flat arrays.
- Tool-level hooks (`PreToolUse`, `PostToolUse`) must be declared in the specific plugin's `hooks.json` using a **targeted `matcher`** (e.g., `"matcher": "browser_.*"`) instead of a blanket `"*"` in `mods-core`. `PreToolUse` handlers (and `SafeHookResult` fallback in Go Core) must return an explicit `decision` (`"allow"`, `"deny"`, `"ask"`, or `"force_ask"`), because Antigravity rejects an empty `PreToolUse` response.

### B. `BaseMod` (`sdk/ts/base-mod.ts`)
Every TypeScript mod must export `default new MyMod()` extending `BaseMod`:

```ts
import { BaseMod } from '../../sdk/ts/base-mod.ts'
import type { HookEvent, HookResult, ModContextAPI } from '../../sdk/ts/types.ts'

export class MyMod extends BaseMod {
  public readonly name = 'my-mod'

  async register(): Promise<void> {
    this.onCommand('my-mod', (ctx, input) => ({
      handled: true,
      title: '⚡ /my-mod',
      markdown: `Args: ${input.rawArgs || '(none)'}`,
    }))
    this.onHook('PreInvocation', (ctx, event) => this.onPreInvocation(ctx, event))
  }

  private async onPreInvocation(ctx: ModContextAPI, event: HookEvent): Promise<HookResult> {
    return {}
  }
}

export default new MyMod()
```

### C. `ModContextAPI` (`sdk/ts/context.ts`)
A fresh `ModContext` instance is created per dispatch (carrying request-scoped `DispatchMeta`):
- `ctx.config()` / `ctx.modelsCatalog({ refresh?, backgroundRefresh? })` / `ctx.clampEffort(level, modelId?)`
- `ctx.switches()` / `ctx.readSwitches()` / `ctx.writeSwitches(patch)`
- `ctx.store(modName)` & `ctx.chatState(modName, conversationId)` (`get`, `set`, `all`, `patch`)
- `ctx.modLogger(modName)` (`debug`, `info`, `warn`, `error`, `log`) & `ctx.ledger(row)`
- `ctx.parseTranscript(transcriptPath)` -> generic `TranscriptSummary` (`userInputs`, `modelSteps`, `lastUser`, `lastAssistant`, `lastModel`, `previousModel`, `distinctModels`)
- `ctx.modelComplete({ mod, role?, fallback?, candidates?, prompt, timeoutMs? })` (uses user's subscription via `agy -p`, automatically tracks spend & cleans temp conversations)
- `ctx.spend()` / `ctx.spent(...)`
- `ctx.sys.openUrl(target)` / `ctx.sys.copyClipboard(text)`
- `ctx.pty`:
  - `isAvailable()`
  - `readScreen()` -> `{ lines, cols, rows, status: { modelLabel, isOrchestrator, plannerLabel, variantBadge, stale } }`
  - `notify({ tone, text, durationMs? })` -> renders non-blocking Core-themed footer toast (`'info' | 'freeze' | 'warn' | 'success' | 'error'`)
  - `tryAcquire(owner)` -> returns `PTYLease` (`readScreen`, `setInputBuffering`, `promptBar`, `sendKeys`, `waitReady`, `waitForScreen`, `release`)
  - `setBypass(...)` / `consumeBypass(...)`
- `ctx.userMarkdown(markdown, systemText?)`

### D. Local Slash Commands (`onCommand`)
Register any `/cmd` via `this.onCommand('cmd', handler)` AND provide a thin `skills/<cmd>/SKILL.md` in the plugin for `agy` autocomplete. When invoked under `agy-mods`, `commands.Router` intercepts `/cmd ...` and `/plugin:cmd ...` in `PreInvocation`, runs `handler` locally with **0 LLM tokens and 0 sandbox prompts**, renders `markdown` via `user_markdown`, and terminates the turn cleanly.

---

## 4. Object-Oriented & Language Conventions

### Go Core (`core/pkg/*`)
- **Idiomatic OO via small interfaces + encapsulated service structs + constructor DI (`New...()`)**.
- **Zero mutable package-level globals** (mutexes, caches, registries belong on struct instances).
- Atomic JSON writes via temp file + `os.Rename`.
- `go-runewidth` display-width truncation + `\x1b[?7l`..`\x1b[?7h` for terminal overlays.

### TypeScript SDK & Plugins (`sdk/ts/*`, `plugins/*`)
- **Node 24 native strip-only TypeScript** (`.ts` files imported directly with zero build step and zero `node_modules`).
- **Node 24 compatibility rule (CRITICAL)**:
  - **NEVER** use TypeScript parameter properties (`constructor(private readonly x: X)` throws `ERR_UNSUPPORTED_TYPESCRIPT_SYNTAX` in strip-only mode!). Always declare fields explicitly and assign inside `constructor`.
  - **NEVER** use `enum` or `namespace`.
  - **ALWAYS** use `import type` for type-only imports.
- Organize plugin logic into small single-purpose classes (e.g., Strategy pattern for switchers/routers, Parser classes, Guard classes, Command handlers) wired inside `BaseMod` subclass.
- Never hardcode effort lists or model names (`EffortScale` reads `config.effortOrder` + `catalog.discoveredLevels`).
- Follow **Ponytail** discipline: smallest clean change that solves the full problem, zero speculative abstractions or bloat.

---

## 5. Testing Conventions (Zero Flakiness)

- All tests live in `/home/gaes/Documents/personal/agy-token-saving-mods/tests/{go,ts,fixtures}/`. Never put tests inside `plugins/` or `core/`.
- **Zero flaky timing tests**: test timers/debounce synchronously (`OnResize(0)`), mock external binaries (`AGY_BIN`) and HTTP servers (`httptest`), pass explicit fake `ModContextAPI` / `PTYLeaseAPI` in TS tests without real `sleep` races, and validate Go concurrency with `go test -count=3 -race ./...`.
- Run verification before finishing any change:
  - `go test -count=3 -race ./tests/go/... ./core/...`
  - `npm test`
  - `agy plugin validate plugins/<plugin-name>`

---

## 6. Checklist for Porting a New Mod from `token-saving-mods`

1. Read the original mod in `/home/gaes/Documents/personal/token-saving-mods/plugins/<mod>/` (read-only!) and check which hooks, state keys, helper roles, ledger entries, and slash commands it uses.
2. Create `plugins/<mod>/plugin.json`, `plugins/<mod>/mod.ts` (`export default new <Mod>()` extending `BaseMod`), focused domain classes, and `plugins/<mod>/skills/<cmd>/SKILL.md` (+ thin `cli.ts` delegating to `agy-mods cmd <cmd>`).
3. If a **new generic Core capability** is genuinely missing (e.g., image dimension/resize helper or scheduled timer hook), design a domain-neutral service/interface in `core/pkg/` and expose it cleanly via `sdk/ts/context.ts` — never leak mod specifics into Core.
4. Register any interactive `/cmd` via `this.onCommand(...)` so it runs locally with 0 LLM tokens.
5. Add unit/integration tests in `tests/ts/<mod>.test.ts` (and `tests/go/` if Core changed), update `install.sh` + `README.md`, and run `go test -count=3 -race`, `npm test`, `./install.sh`, and `agy plugin validate`.

---

## 7. Anti-Patterns (Never Do These)

- **Never drop PTY stdout frames** (`ptmx.Read` bytes must always pass to both `VirtualTerminal` and `os.Stdout`, or `agy`'s inline TUI cursor desynchronizes and corrupts/duplicates lines).
- **Never block inside `PreInvocation`** waiting for interactive footer input or `/model` keys (acquire a `PTYLease`, spawn async flow, return `{ terminationBehavior: 'terminate', injectSteps: [{ errorMessage: ... }] }` immediately).
- **Never emit bare `"Continue."`** when resuming after `terminate` (anchor the resume message to the terminated prompt so a previously `Esc`-canceled turn cannot hijack execution).
- **Never invoke an LLM for mod slash commands** (register them via `onCommand`).
- **Never hardcode effort names or model IDs** in Core or plugins.
- **Never write test files inside `plugins/` or `core/`** or use TypeScript parameter properties.
