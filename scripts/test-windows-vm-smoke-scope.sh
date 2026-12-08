#!/usr/bin/env bash
set -euo pipefail

source_file="${1:-$(cd "$(dirname "$0")" && pwd)/windows-vm-smoke.sh}"
[[ -f "$source_file" ]] || { printf 'source not found: %s\n' "$source_file" >&2; exit 2; }

tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

extract_function() {
  local name="$1" line body="" found=0
  local header="^[[:space:]]*${name}[[:space:]]*\\(\\)[[:space:]]*(\\{|$)"
  while IFS= read -r line || [[ -n "$line" ]]; do
    if (( ! found )); then
      [[ "$line" =~ $header ]] || continue
      found=1
    fi
    body+="$line"$'\n'
    # A nested closing brace does not necessarily complete the definition.
    # Let Bash parse the candidate without executing it or the source file.
    if [[ "$line" == *'}'* ]] && bash -n <<<"$body" 2>/dev/null; then
      printf '%s' "$body"
      return 0
    fi
  done <"$source_file"
  return 1
}

for function_name in have kill_vm_processes; do
  if ! extract_function "$function_name" >>"$tmp_dir/functions.sh"; then
    printf 'FAIL: %s is missing from %s\n' "$function_name" "$source_file" >&2
    exit 1
  fi
done
source "$tmp_dir/functions.sh"

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

vm_dir="$tmp_dir/vm config with spaces"
config_name="custom windows.conf"
config_path="$vm_dir/$config_name"
mkdir -p "$tmp_dir/bin" "$tmp_dir/no-quickemu" "$vm_dir"
cat >"$tmp_dir/bin/quickemu" <<'EOF'
#!/usr/bin/env bash
printf 'cwd=%s\n' "$PWD" >>"$QUICKEMU_LOG"
printf 'arg=<%s>\n' "$@" >>"$QUICKEMU_LOG"
printf '%s\n' "${QUICKEMU_STATUS:-0}" >"$QUICKEMU_LOG.status"
exit "${QUICKEMU_STATUS:-0}"
EOF
cat >"$tmp_dir/bin/pkill" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$PKILL_LOG"
exit 0
EOF
chmod +x "$tmp_dir/bin/quickemu" "$tmp_dir/bin/pkill"

export QUICKEMU_LOG="$tmp_dir/quickemu.log"
export PKILL_LOG="$tmp_dir/pkill.log"
export PATH="$tmp_dir/bin:$PATH"
VM_CONF="$config_path"
: >"$VM_CONF"

kill_vm_processes "$vm_dir"
printf -v expected_call 'cwd=%s\narg=<--vm>\narg=<%s>\narg=<--kill>' "$vm_dir" "$config_name"
[[ "$(cat "$QUICKEMU_LOG")" == "$expected_call" ]] || fail 'quickemu was not called from the VM directory with the config basename'
[[ ! -s "$PKILL_LOG" ]] || fail 'broad pkill fallback was invoked'

: >"$QUICKEMU_LOG"
kill_vm_processes "" && fail 'a stop that was never tried was reported as stopped' || true
[[ ! -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'empty VM base triggered cleanup'

: >"$QUICKEMU_LOG"
VM_CONF="$vm_dir/missing windows.conf"
kill_vm_processes "$vm_dir" && fail 'a stop that was never tried was reported as stopped' || true
[[ ! -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'cleanup ran when the config was absent'

: >"$QUICKEMU_LOG"
VM_CONF="$config_path"
export QUICKEMU_STATUS=1
kill_vm_processes "$vm_dir" && fail 'a failed quickemu stop was reported as stopped' || true
[[ "$(cat "$QUICKEMU_LOG.status")" == 1 ]] || fail 'quickemu stub did not exit with the failure status'
[[ -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'quickemu failure triggered a fallback'
export QUICKEMU_STATUS=0

VM_CONF="$vm_dir/config-is-directory.conf"
mkdir "$VM_CONF"
: >"$QUICKEMU_LOG"
kill_vm_processes "$vm_dir" && fail 'a stop that was never tried was reported as stopped' || true
[[ ! -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'a non-file config triggered cleanup'

VM_CONF="$config_path"
: >"$QUICKEMU_LOG"
kill_vm_processes "$tmp_dir/missing vm directory" 2>"$tmp_dir/missing-vm-dir.stderr" && fail 'a stop that was never tried was reported as stopped' || true
[[ ! -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'a missing VM directory triggered cleanup'

: >"$QUICKEMU_LOG"
VM_CONF="$vm_dir"
kill_vm_processes "$vm_dir" && fail 'a stop that was never tried was reported as stopped' || true
[[ ! -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'cleanup ran with a directory instead of a config file'

VM_CONF="$config_path"
kill_vm_processes "$tmp_dir/nonexistent VM directory" 2>/dev/null && fail 'a stop that was never tried was reported as stopped' || true
[[ ! -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'cleanup ran when it could not enter the VM directory'

saved_path="$PATH"
PATH="$tmp_dir/no-quickemu"
kill_vm_processes "$vm_dir" && fail 'a stop that was never tried was reported as stopped' || true
PATH="$saved_path"
[[ ! -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'cleanup ran when quickemu was missing'

: >"$QUICKEMU_LOG"
kill_vm_processes "$tmp_dir/nonexistent-vm" 2>/dev/null && fail 'a stop that was never tried was reported as stopped' || true
[[ ! -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'cleanup ran when the VM directory could not be entered'

: >"$QUICKEMU_LOG"
VM_CONF="$vm_dir"
kill_vm_processes "$vm_dir" && fail 'a stop that was never tried was reported as stopped' || true
[[ ! -s "$QUICKEMU_LOG" && ! -s "$PKILL_LOG" ]] || fail 'cleanup ran when the config path was a directory'

printf 'PASS: scoped VM cleanup (%s)\n' "$source_file"
