---
name: effort-optimizer
description: Configure Effort Optimizer mode (auto, suggest, on, off, unfreeze, status).
argument-hint: "[auto|suggest|on|off|unfreeze|status]"
---

# Effort Optimizer

Manage `effort-optimizer` settings (`auto`, `suggest`, `on`, `off`, `unfreeze`, `status`).

When invoked via `agy-mods`, `/effort-optimizer` runs locally inside `agy-mods` without calling the model or sandbox.

If expanded without the supervisor, run `agy-mods cmd effort-optimizer $ARGUMENTS` (or `node "$PLUGIN_ROOT/cli.ts" $ARGUMENTS`) and display the output concisely.
