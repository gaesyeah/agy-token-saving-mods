---
name: effort-optimizer
description: Configure Effort Optimizer mode (auto, suggest, on, off, unfreeze, status).
argument-hint: "[auto|suggest|on|off|unfreeze|status]"
---

# Effort Optimizer

Manage `effort-optimizer` settings (`auto`, `suggest`, `on`, `off`, `unfreeze`, `status`).

When the user invokes `/effort-optimizer` (with optional arguments `$ARGUMENTS`):

1. Run:
   ```bash
   node "$PLUGIN_ROOT/cli.mjs" $ARGUMENTS
   ```
   *(If `PLUGIN_ROOT` is unset, run `node ~/.gemini/config/plugins/effort-optimizer/cli.mjs $ARGUMENTS`.)*
2. Show the command output concisely to the user.
