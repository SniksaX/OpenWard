#!/usr/bin/env bash
# Thin wrapper for the read-only collect_only subcommand in common.sh.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=common.sh
source "$SCRIPT_DIR/common.sh"
collect_only "$@"
