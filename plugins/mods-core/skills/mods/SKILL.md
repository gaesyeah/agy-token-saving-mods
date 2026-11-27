---
name: mods
description: Inspect and toggle Antigravity token-saving mods in ~/.gemini/mods/switches.json and view helper model spend.
argument-hint: "[status|on <mod>|off <mod>|spend]"
---

# Mods Switchboard

Manage modules powered by `mods-core` (`~/.gemini/mods/switches.json`).

When the user invokes `/mods` (with optional arguments `$ARGUMENTS`):

1. Run:
   ```bash
   node "$PLUGIN_ROOT/src/mods-cli.mjs" $ARGUMENTS
   ```
   *(If `PLUGIN_ROOT` is unset, run `node ~/.gemini/config/plugins/mods-core/src/mods-cli.mjs $ARGUMENTS`.)*
2. Show the command output concisely to the user. Do not modify other files unless the user explicitly asks.
