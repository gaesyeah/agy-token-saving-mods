#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PLUGINS_DST="$HOME/.gemini/config/plugins"
MODS_DIR="$HOME/.gemini/mods"
BIN_DST="$HOME/.local/bin"

GO_BIN="$(command -v go || true)"
if [ -z "$GO_BIN" ] && [ -x "$HOME/.local/go/bin/go" ]; then
  GO_BIN="$HOME/.local/go/bin/go"
fi
if [ -z "$GO_BIN" ]; then
  echo "error: go toolchain not found in PATH or ~/.local/go/bin" >&2
  exit 1
fi

mkdir -p "$REPO_DIR/bin" "$PLUGINS_DST" "$MODS_DIR" "$BIN_DST"

echo "Building agy-mods Go core..."
(cd "$REPO_DIR" && "$GO_BIN" build -o "$REPO_DIR/bin/agy-mods" ./core/cmd/agy-mods)
chmod +x "$REPO_DIR/bin/agy-mods" "$REPO_DIR/plugins/effort-optimizer/cli.ts"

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

"$REPO_DIR/bin/agy-mods" config init

echo "Installed:"
echo "  - $REPO_DIR/bin/agy-mods (Go core binary)"
echo "  - $BIN_DST/agy-mods -> $REPO_DIR/bin/agy-mods"
echo "  - $PLUGINS_DST/mods-core -> $REPO_DIR/plugins/mods-core"
echo "  - $PLUGINS_DST/effort-optimizer -> $REPO_DIR/plugins/effort-optimizer"
echo "  - $MODS_DIR/registry.json"
echo "  - $MODS_DIR/config.json"
echo ""
echo "Run with: agy-mods"
echo "Optional shell alias: alias agy='agy-mods'"
