#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: $0 <version>" >&2
  exit 2
}

if [[ $# -ne 1 || -z "$1" ]]; then
  usage
fi

version="${1#v}"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readme="$root/README.md"
changelog="$root/CHANGELOG.md"

if ! grep -qF "v${version}" "$readme"; then
  echo "README.md does not announce v${version}" >&2
  exit 1
fi

heading="$(awk -v version="$version" '
  $0 == "## " version || index($0, "## " version " ") == 1 { print; exit }
' "$changelog")"

body="$(awk -v version="$version" '
  $0 == "## " version || index($0, "## " version " ") == 1 { in_section = 1; next }
  in_section && /^## / { exit }
  in_section { print }
' "$changelog")"

# Drop leading blank lines, then fail if the section body is missing or empty.
body="$(printf '%s\n' "$body" | awk 'NF { found = 1 } found')"
if [[ -z "${body//[[:space:]]/}" ]]; then
  echo "CHANGELOG.md has no notes for ${version}" >&2
  exit 1
fi

printf '%s\n\n%s\n' "$heading" "$body"
