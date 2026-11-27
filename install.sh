#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PLUGINS_DST="$HOME/.gemini/config/plugins"
MODS_DIR="$HOME/.gemini/mods"
BIN_DST="$HOME/.local/bin"

mkdir -p "$PLUGINS_DST" "$MODS_DIR" "$BIN_DST"

chmod +x "$REPO_DIR/bin/agy-mods" \
  "$REPO_DIR/plugins/mods-core/src/pty-bridge.py" \
  "$REPO_DIR/plugins/mods-core/src/mods-cli.mjs" \
  "$REPO_DIR/plugins/effort-optimizer/cli.mjs"

ln -sfn "$REPO_DIR/plugins/mods-core" "$PLUGINS_DST/mods-core"
ln -sfn "$REPO_DIR/plugins/effort-optimizer" "$PLUGINS_DST/effort-optimizer"
ln -sfn "$REPO_DIR/bin/agy-mods" "$BIN_DST/agy-mods"

cat > "$MODS_DIR/registry.json" << EOF
{
  "repoRoot": "$REPO_DIR",
  "plugins": [
    "$REPO_DIR/plugins/effort-optimizer"
  ]
}
EOF

echo "Installed:"
echo "  - $PLUGINS_DST/mods-core -> $REPO_DIR/plugins/mods-core"
echo "  - $PLUGINS_DST/effort-optimizer -> $REPO_DIR/plugins/effort-optimizer"
echo "  - $BIN_DST/agy-mods -> $REPO_DIR/bin/agy-mods"
echo "  - $MODS_DIR/registry.json"
echo ""
echo "Run with: agy-mods"
echo "Optional shell alias: alias agy='agy-mods'"
