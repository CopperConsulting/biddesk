#!/bin/sh
# biddesk — start the Go API server (serves the built Vue frontend too).
# Run from the biddesk directory. Defaults: port 8080, 6h background
# LaPAC sync, rules-only AI (local model opt-in, no Ollama by default).
#   ./scripts/run.sh
#   BIDDESK_PORT=8081 BIDDESK_SYNC_INTERVAL=off ./scripts/run.sh
set -e
cd "$(dirname "$0")/.."
export GOPATH="${GOPATH:-$HOME/.gopath}"
if [ ! -x ./biddesk ]; then
  "$HOME/go/bin/go" build -o biddesk .
fi
exec ./biddesk
