#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

render() {
  local envfile="$1" output="$2"
  env -u OPENWARD_METRICS_TARGET RENDER_PROMETHEUS_ENV="$envfile" RENDER_PROMETHEUS_OUTPUT="$output" \
    "$root/scripts/render-prometheus.sh" >/dev/null
}

# Default target when the variable is absent, even without an env file.
default_out="$temporary/default.yml"
render "$temporary/missing.env" "$default_out" || fail "default render failed"
[[ -f "$default_out" ]] || fail "default rendered file missing"
[[ "$(stat -c '%a' "$default_out")" == "644" ]] || fail "rendered file mode is not 644"
grep -qF '          - 127.0.0.1:4444' "$default_out" || fail "default target missing"
if grep -qF '${' "$default_out"; then
  fail "unsubstituted placeholder left in the default rendered file"
fi

# Custom target from the env file.
custom_env="$temporary/observability.env"
cat >"$custom_env" <<'EOF'
SMTP_HOST_PORT=smtp.example.invalid:587
OPENWARD_METRICS_TARGET=10.200.200.1:4444
EOF
custom_out="$temporary/custom.yml"
render "$custom_env" "$custom_out" || fail "custom render failed"
grep -qF '          - 10.200.200.1:4444' "$custom_out" || fail "custom target missing"
if grep -qF '127.0.0.1:4444' "$custom_out"; then
  fail "default target leaked into the custom rendered file"
fi
if grep -qF '${' "$custom_out"; then
  fail "unsubstituted placeholder left in the custom rendered file"
fi

# A shell target is used when the env file does not set one.
shell_out="$temporary/shell.yml"
env RENDER_PROMETHEUS_ENV="$temporary/missing.env" RENDER_PROMETHEUS_OUTPUT="$shell_out" \
  OPENWARD_METRICS_TARGET=10.200.200.20:4444 "$root/scripts/render-prometheus.sh" >/dev/null \
  || fail "shell target render failed"
grep -qF '          - 10.200.200.20:4444' "$shell_out" || fail "shell target missing"

# Invalid targets are rejected and no output file is written.
for target in '10.200.200.1' 'http://10.200.200.1:4444' '10.200.200.1:70000' '10.200.200.1:notaport' 'bad target:4444' ':4444' 'example.com'; do
  invalid_out="$temporary/invalid.yml"
  rm -f "$invalid_out"
  if env -u OPENWARD_METRICS_TARGET RENDER_PROMETHEUS_ENV="$temporary/missing.env" RENDER_PROMETHEUS_OUTPUT="$invalid_out" \
    OPENWARD_METRICS_TARGET="$target" "$root/scripts/render-prometheus.sh" >"$temporary/invalid.out" 2>"$temporary/invalid.err"; then
    fail "invalid target '$target' was accepted"
  fi
  grep -q "OPENWARD_METRICS_TARGET" "$temporary/invalid.err" || fail "missing target error message for '$target'"
  [[ ! -e "$invalid_out" ]] || fail "invalid target '$target' wrote an output file"
done

echo "render-prometheus tests passed"
