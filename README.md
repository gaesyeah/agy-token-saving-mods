# agy-token-saving-mods

Modular token-saving framework for Google Antigravity CLI (`agy`): **Go Core** (`bin/agy-mods`) + **Persistent TypeScript Worker Host** (Node 24 native `.ts`) communicating over **JSON-RPC 2.0 (stdio)**.

## Structure

```text
agy-token-saving-mods/
├── core/
│   ├── cmd/agy-mods/           # Go CLI: PTY daemon, `hook` client, `mods`, `config`, `state`, `models`
│   └── pkg/                    # Shared core packages (config, effort, catalog, helper, screen, supervisor, worker, cachealarm, ...)
├── plugins/                    # Pure production plugins (no test files inside)
│   ├── mods-core/
│   └── effort-optimizer/
└── tests/                      # Dedicated test suite
    ├── fixtures/               # Real agy PTY / models fixtures
    ├── go/                     # Go unit & integration tests
    └── ts/                     # TypeScript regression tests
```

## Configuration (`~/.gemini/mods/config.json`)

`./install.sh` generates `~/.gemini/mods/config.json` pre-populated with working defaults (`roles.judge.preferPatterns`, `fallback`, `orchestrator.executorHints`, `cacheAlarm.bustTokens`, `prices`, etc.). You can customize any field without modifying source code, or inspect with:

```bash
agy-mods config show
```

## Installation & Tests

```bash
./install.sh
go test -count=1 -v -race ./...
npm test
```
