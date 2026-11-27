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
   agy-mods mods $ARGUMENTS
   ```
   *(If `agy-mods` is not in `PATH`, run `~/.local/bin/agy-mods mods $ARGUMENTS`.)*
2. Show the command output concisely to the user. Do not modify other files unless the user explicitly asks.
