#!/usr/bin/env bash
# Build the FreePI plugin and install it into the local CLIProxyAPI host.
# Override with CLIPROXY_PLUGIN_DIR, CLIPROXY_CONF, or PLUGIN_ARCH.
set -euo pipefail

PLUGIN_SRC="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_DIR="${CLIPROXY_PLUGIN_DIR:-$HOME/.cli-proxy-api/plugins}"
CONF="${CLIPROXY_CONF:-/opt/homebrew/etc/cliproxyapi.conf}"
PLUGIN_ID="freepi"

case "$(uname -s)" in
  Darwin) EXT=dylib ;;
  Linux) EXT=so ;;
  *) echo "Unsupported operating system: $(uname -s)" >&2; exit 1 ;;
esac

ARCH="${PLUGIN_ARCH:-$(uname -m)}"
case "$ARCH" in
  arm64|aarch64) ARCH=arm64 ;;
  amd64|x86_64) ARCH=amd64 ;;
  *) echo "Unsupported GOARCH: $ARCH (use arm64 or amd64)" >&2; exit 1 ;;
esac

if [[ ! -f "$CONF" ]]; then
  echo "CPA config not found: $CONF" >&2
  echo "Set CLIPROXY_CONF to the active cliproxyapi.conf path." >&2
  exit 1
fi

if ! command -v go >/dev/null 2>&1; then
  echo "Go is required to build the plugin." >&2
  exit 1
fi

mkdir -p "$PLUGIN_DIR"
echo "==> Build $PLUGIN_ID (GOOS=$( [[ "$EXT" == dylib ]] && echo darwin || echo linux ), GOARCH=$ARCH)"
(
  cd "$PLUGIN_SRC"
  if [[ "$EXT" == dylib ]]; then
    CGO_ENABLED=1 GOOS=darwin GOARCH="$ARCH" go build -buildmode=c-shared -o "$PLUGIN_DIR/${PLUGIN_ID}.${EXT}" .
  else
    CGO_ENABLED=1 GOOS=linux GOARCH="$ARCH" go build -buildmode=c-shared -o "$PLUGIN_DIR/${PLUGIN_ID}.${EXT}" .
  fi
  rm -f "$PLUGIN_DIR/${PLUGIN_ID}.h"
)
ls -lh "$PLUGIN_DIR/${PLUGIN_ID}.${EXT}"

echo "==> Enable plugin in $CONF"
python3 - "$CONF" "$PLUGIN_ID" <<'PY'
from pathlib import Path
import re
import sys

path = Path(sys.argv[1])
plugin_id = sys.argv[2]
text = path.read_text()
block = f"  configs:\n    {plugin_id}:\n      enabled: true\n      priority: 100\n"
if re.search(rf"(?m)^\s*{re.escape(plugin_id)}:\s*$", text):
    print(f"config already contains {plugin_id}; leave as-is")
elif re.search(r"(?m)^  configs:\s*\{\}\s*$", text):
    text, n = re.subn(r"(?m)^  configs:\s*\{\}\s*$", block.rstrip("\n"), text, count=1)
    if n != 1:
        raise SystemExit("failed to update empty plugins.configs")
    path.write_text(text)
    print(f"added {plugin_id} under plugins.configs")
elif re.search(r"(?m)^  configs:\s*$", text):
    text2 = re.sub(r"(?m)^(  configs:\s*\n)", rf"\1    {plugin_id}:\n      enabled: true\n      priority: 100\n", text, count=1)
    if text2 == text:
        raise SystemExit("failed to insert plugin config")
    path.write_text(text2)
    print(f"added {plugin_id} under plugins.configs")
else:
    raise SystemExit("could not find plugins.configs in CPA config; edit manually")
PY

if [[ "$(uname -s)" == Darwin ]] && command -v brew >/dev/null 2>&1; then
  echo "==> Restart CLIProxyAPI"
  brew services restart cliproxyapi
else
  echo "Restart CLIProxyAPI manually to load the plugin."
fi

echo "==> Installed $PLUGIN_DIR/${PLUGIN_ID}.${EXT}"
