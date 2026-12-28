#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
source "$HOME/.cargo/env" 2>/dev/null || true
suite="${1:-full}"
case "$suite" in
    full|recruit|planning|notifications|background|copilot|daily) ;;
    *) echo "Usage: $0 [recruit|planning|notifications|background|copilot|daily|full]" >&2; exit 2 ;;
esac
cargo build --locked --features ui-smoke
exec python3 -B scripts/test-ui.py "$suite"
