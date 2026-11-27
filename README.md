# agy-token-saving-mods

Modular token-saving plugins for Google Antigravity CLI (`agy`), structured around a shared runtime engine (`mods-core`) and modular plugins (`effort-optimizer`, with room for future mods).

## Architecture

```text
agy-token-saving-mods/
├── bin/agy-mods                 # PTY Supervisor CLI (keeps 100% native agy TUI)
└── plugins/
    ├── mods-core/               # Core engine: hooks dispatcher, IPC, @xterm/headless screen parser,
    │                            # subscription helper runner (mods-helper), switches, spend, logs
    └── effort-optimizer/        # Module: Ben's 4-question framework + Orchestrator (Planner/Executor) + Cache Alarm
```

### Why `mods-core` + `agy-mods`?
- **`mods-core` (`hooks.json` + `src/dispatcher.mjs`)** intercepts `SessionStart`, `PreInvocation`, `PostInvocation`, and `Stop` once, loads enabled modules (`plugins/*/mod.mjs`), and provides a shared API (`ctx`).
- **`agy-mods`** wraps `agy` in a thin PTY bridge (`pty-bridge.py` + `@xterm/headless`) and exposes a per-process Unix socket (`AGY_MODS_SOCK`). When `effort-optimizer` detects a mismatch, it can switch `/effort` (standalone) or `/model` (Orchestrator `Planner` + `Executor` sliders) live while preserving the full interactive TUI.
- **No extra API keys or local models:** judge calls run on your Antigravity subscription (`gemini-3.8-flash-low` → fallback `gemini-4-hydrogen-low`) via the hidden minimal agent `mods-helper` (`excludeDefaultComponents: true`, ~390 input tokens) with `AGY_MODS_HELPER=1` recursion protection.

## Installation

```bash
npm install
./install.sh
```

Run `agy-mods` (or add `alias agy='agy-mods'` to your shell profile). If you run `agy` directly without `agy-mods`, `effort-optimizer` automatically falls back to advisory inline messages (`user_markdown`).

## Commands

- `/effort-optimizer [auto|suggest|on|off|unfreeze|status]`
  - `suggest` (default): shows a 1-key confirmation bar (`Enter` Switch · `a` Auto · `Esc` Keep) before spending tokens on the main model.
  - `auto`: adjusts effort automatically on every prompt (both standalone and Orchestrator Planner/Executor).
  - **Cache Alarm**: if changing effort causes ≥20,000 tokens to be rewritten (and `wrote > cache_read`), `effort-optimizer` freezes further level changes for that conversation and notifies you inline.
- `/mods [status|on <mod>|off <mod>|spend]`
  - Toggle modules globally in `~/.gemini/mods/switches.json` and view helper model spend.

## Adding a new module

Create `plugins/<my-mod>/plugin.json` and `plugins/<my-mod>/mod.mjs`:

```js
export async function register(api) {
  api.on('PreInvocation', async (ctx, event) => {
    // Use ctx.store, ctx.chatState, ctx.parseTranscript, ctx.modelComplete, ctx.pty, ctx.userMarkdown
    return {}
  })
}
```

Register the module path in `~/.gemini/mods/registry.json` (or re-run `./install.sh` after updating it).
