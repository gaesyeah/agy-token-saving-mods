# agy-token-saving-mods

Token-saving mods for **Google Antigravity CLI (`agy`)** on **Linux**, ported and redesigned from [claude-token-saving-mods](https://github.com/gaesyeah/claude-token-saving-mods): a native **Go Core** (`agy-mods` binary + PTY supervisor + dynamic model catalog) paired with persistent **TypeScript plugins** (Node 24 native `.ts`, zero `node_modules`) over bidirectional **JSON-RPC 2.0 (stdio)**.

Tested on Pop!_OS 24.04 with `agy` CLI and Orchestrator / Standalone models.

## The mods

| Mod | What it does | Command |
| --- | --- | --- |
| **mods-core** | Shared Go + TypeScript runtime installed first: manages session/turn hooks (`SessionStart`, `PreInvocation`, `PostInvocation`, `Stop`) and supports targeted `PreToolUse`/`PostToolUse` hooks for tool-filtering mods, local zero-token slash command routing, PTY lease supervision, dynamic `agy models` catalog resolution, helper-model spend accounting, per-chat state, and structured logs. Every other mod depends on it. | `/mods` |
| **effort-optimizer** | Judges each prompt with a cheap Flash/Hydrogen helper using Ben's four-question framework and adjusts reasoning effort dynamically — `low` for simple turns, `medium` for everyday tasks/bug inspection, `high` for architecture, security, migrations, or rigorous analysis, and `xhigh`/`max` for critical handed-off jobs. In **Orchestrator** mode, tunes **Planner** and **Executor** levels independently via `/model` (for example keeping Executor `low`/`medium` on plan-only prompts). Includes **Cache Alarm**: if switching effort ever forces a large prompt-cache rewrite, it freezes changes for the rest of that chat. | `/effort-optimizer` |

> More mods from `token-saving-mods` (`input-router`, `model-router`, `cache-clock`, `handoff`, `research-router`, `efficient-browser-use`, `savings-proof`, `coding-kit`, `quota-meter`, `tool-diet`, `vault`) are planned next on top of this same generic Core API — see [AGENTS.md](AGENTS.md).

## Install

Requirements:
- Google Antigravity CLI (`agy`) logged into your subscription
- **Node.js >= 24** (runs `.ts` plugins natively without build steps or `node_modules`)
- **Go >= 1.24** (or installed in `~/.local/go/bin/go`)

```bash
git clone https://github.com/gaesyeah/agy-token-saving-mods.git
cd agy-token-saving-mods
./install.sh
```

`./install.sh` compiles `bin/agy-mods`, symlinks `~/.local/bin/agy-mods` and `~/.gemini/config/plugins/{mods-core,effort-optimizer}`, writes `~/.gemini/mods/registry.json`, and initializes `~/.gemini/mods/config.json` with working defaults.

Optional shell alias if you always want live PTY features when typing `agy`:

```bash
alias agy='agy-mods'
```

## How to open and use

Open a terminal in any project directory and start Antigravity through **`agy-mods`** (it forwards all standard `agy` flags like `--continue`, `--model`, `-r`, etc.):

```bash
agy-mods
# or pass flags straight through to agy:
agy-mods --continue
```

- **Opening with `agy-mods` (recommended)**: wraps `agy` in the Go PTY supervisor. You get live effort switching (`/effort` and Orchestrator `/model`), the single-line bottom confirmation bar in `suggest` mode (`[Enter] Switch · [a] Auto · [Esc] Keep`), non-blocking Core-themed footer toasts (such as the blue `🧊 ❄` Cache Alarm freeze notice), keyboard buffering during automated switches, and instant local slash commands (`0` LLM tokens, `0` sandbox prompts).
- **Opening plain `agy`**: hooks still run in **advisory mode** and print the recommended level as markdown so you can adjust `/effort` or `/model` yourself.

### Slash commands (inside chat)

When launched via `agy-mods`, these execute **locally in milliseconds** without calling a model or triggering sandbox prompts:

| Command | Action |
| --- | --- |
| `/effort-optimizer status` | Show current mode, enabled state, Cache Alarm status, and today's judge spend |
| `/effort-optimizer suggest` | Default mode: show bottom confirmation bar before switching |
| `/effort-optimizer auto` | Switch reasoning effort automatically on every turn |
| `/effort-optimizer on` / `off` | Pause or resume Effort Optimizer |
| `/effort-optimizer unfreeze` | Clear Cache Alarm freeze for the active conversation |
| `/mods status` | List installed mods and on/off state |
| `/mods on <mod>` / `off <mod>` | Toggle any mod globally in `~/.gemini/mods/switches.json` |
| `/mods spend` | Show today's and 7-day helper-model calls and list-price equivalent |
| `/mods logs [mod]` | Tail recent log lines (`effort-optimizer` by default) |

### Terminal CLI commands

Run directly from your shell at any time:

```bash
agy-mods --version
agy-mods config path             # ~/.gemini/mods/config.json
agy-mods config show             # Effective merged config
agy-mods models                  # Refresh and inspect live agy models + discovered effort levels
agy-mods mods status             # Enabled/disabled mods
agy-mods mods spend              # Helper spend summary
agy-mods logs effort-optimizer --tail 50
agy-mods cmd effort-optimizer suggest
```

## Configuration (`~/.gemini/mods/config.json`)

Everything works out of the box using your live `agy models` catalog (no API keys required, and retired helper models fail over automatically). If you want to customize anything without editing source code, edit `~/.gemini/mods/config.json`:

- `effortOrder`: ordered list of base effort variants (`["low", "medium", "high", "xhigh", "max"]`). Any new level returned by `agy models` is also discovered dynamically at runtime.
- `roles.judge` / `roles.standard`: `preferPatterns`, `preferEffort`, `models` (explicit override), and `fallback` helper models.
- `orchestrator.executorHints`: family substrings used to distinguish Executor from Planner models (`["hydrogen", "flash", "haiku", "mini", "sonnet"]`).
- `cacheAlarm.bustTokens`: cache-rewrite token threshold before freezing a chat (`20000`).
- `cacheAlarm.hotWindowSec`: hot cache window in seconds (`90`) — skips false positives after idle gaps or CLI restarts.
- `logging.level`: `"debug"`, `"info"` (default), `"warn"`, or `"error"`.
- `prices`: list-price table used by `spend` reporting.

## Optional tools (Linux)

Mods work without these; only desktop integration helpers use them if installed:

```bash
# Debian / Ubuntu / Pop!_OS
sudo apt install wl-clipboard xclip xdg-utils
# Fedora
sudo dnf install wl-clipboard xclip xdg-utils
# Arch
sudo pacman -S wl-clipboard xclip xdg-utils
```

- **wl-clipboard / xclip**: clipboard copy helper (`ctx.sys.copyClipboard`).
- **xdg-utils**: desktop file/URL opener (`ctx.sys.openUrl`).

## Architecture & Tests

```text
agy-token-saving-mods/
├── core/        # Generic OO Go Core (PTY supervisor, catalog, helper runner, logger, stores, IPC)
├── sdk/ts/      # Node 24 TypeScript SDK (BaseMod, ModContext, PTYLease, PluginHost, JsonRpcTransport)
├── plugins/     # Antigravity plugins (`mods-core`, `effort-optimizer`)
└── tests/       # Dedicated deterministic Go & TS test suites + fixtures
```

For full architectural rules and step-by-step instructions for porting future mods, see [AGENTS.md](AGENTS.md).

Run tests:

```bash
go test -count=3 -race ./tests/go/... ./core/...
npm test
agy plugin validate plugins/mods-core
agy plugin validate plugins/effort-optimizer
```

## Logs

All logs and savings entries go to `~/.gemini/mods-logs/` (`effort-optimizer.log`, `mods-core.log`, `savings.jsonl`). Set `"logging": { "level": "debug" }` in `~/.gemini/mods/config.json` and run `agy-mods logs` to trace classifications, screen snapshots, judge latency, and PTY switches. If a mod misbehaves, turn it off with `/mods off <mod>`; the rest keep running.

## Credits

- Original effort framework & `token-saving-mods` pack by **Ben AI** ([benai.co](https://www.benai.co)).
- Linux & Antigravity CLI port + OO Go/TypeScript architecture by [gaesyeah](https://github.com/gaesyeah).
