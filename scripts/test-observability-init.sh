#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
script="$root/scripts/observability-init.sh"
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

run_init() {
  local secrets_dir="$1"
  local input="$2"
  local out="$3"
  local err="$4"
  printf '%s\n' "$input" | OBS_SKIP_CHOWN=1 OBS_SECRETS_DIR="$secrets_dir" bash "$script" >"$out" 2>"$err"
}

secrets="$temporary/secrets"
run_init "$secrets" "test-smtp-password" "$temporary/out1" "$temporary/err1"
for name in metrics_token grafana_admin_password smtp_password; do
  [[ -f "$secrets/$name" ]] || fail "missing $name"
  [[ "$(stat -c '%a' "$secrets/$name")" == "400" ]] || fail "mode for $name is not 400"
  digest="$(sha256sum "$secrets/$name" | cut -d' ' -f1)"
  printf '%s  %s\n' "$digest" "$name" >>"$temporary/sums1"
done
[[ "$(stat -c '%a' "$secrets")" == "700" ]] || fail "secrets directory mode is not 700"

token_length="$(wc -c < "$secrets/metrics_token" | tr -d ' ')"
((token_length >= 32)) || fail "metrics_token is too short"
[[ ! -s "$secrets/smtp_password" ]] && fail "smtp_password is empty"

grep -qF "$(cat "$secrets/metrics_token")" "$temporary/out1" && fail "metrics token leaked to stdout"
grep -qF "$(cat "$secrets/metrics_token")" "$temporary/err1" && fail "metrics token leaked to stderr"
grep -qF "test-smtp-password" "$temporary/out1" && fail "SMTP password leaked to stdout"
grep -qF "test-smtp-password" "$temporary/err1" && fail "SMTP password leaked to stderr"

run_init "$secrets" "different-input" "$temporary/out2" "$temporary/err2"
for name in metrics_token grafana_admin_password smtp_password; do
  digest="$(sha256sum "$secrets/$name" | cut -d' ' -f1)"
  printf '%s  %s\n' "$digest" "$name" >>"$temporary/sums2"
done
cmp -s "$temporary/sums1" "$temporary/sums2" || fail "second run changed existing secrets"

empty_dir="$temporary/empty"
if run_init "$empty_dir" "" "$temporary/out3" "$temporary/err3"; then
  fail "empty SMTP password was accepted"
fi
[[ -f "$empty_dir/smtp_password" ]] && fail "empty SMTP password created a file"
grep -qi "must not be empty" "$temporary/err3" || fail "empty password error message missing"
grep -q "test-smtp-password" "$temporary/err3" && fail "SMTP password leaked to stderr on refusal"

OBS_SKIP_CHOWN=1 OBS_SECRETS_DIR="$secrets" bash "$script" --check >"$temporary/check_out" 2>&1 || fail "check mode failed: $(cat "$temporary/check_out")"
grep -q "^OK$" "$temporary/check_out" || fail "check mode did not print OK"

echo "observability-init tests passed"
