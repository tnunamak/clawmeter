#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/windows-vm-smoke.sh [options]

Build and smoke-test Clawmeter's Windows binary from Linux.

Default:
  - builds release-like Windows artifact
  - checks PE subsystem with objdump
  - runs a weak Wine stdout smoke test when wine is installed
  - does NOT boot the VM unless --vm is passed

Options:
  --vm                         Boot/probe the Quickemu Windows VM
  --try-sudo-msrs              Try to set kvm.ignore_msrs=1 before booting
  --tcg-fallback               If KVM boot is blocked, try slow QEMU TCG fallback
  --vm-conf PATH               Quickemu config (default: ~/quickemu-vms/windows-11.conf)
  --vm-ram SIZE                RAM for temporary smoke-test VM config (default: 8G)
  --vm-cpu-cores N             CPU cores for temporary smoke-test VM config (default: 4)
  --min-available-gib N        Required headroom beyond VM RAM before boot (default: 24)
  --unsafe-vm-memory           Skip the memory preflight gate
  --ssh-user USER              SSH username to try (default: tnunamak)
  --ssh-port PORT              Host SSH forward port (default: 22220)
  --boot-wait SECONDS          Total VM probe time (default: 360)
  --probe-interval SECONDS     Probe interval (default: 15)
  --out-dir PATH               Output parent; a unique run subdirectory is created
  --skip-wine                  Skip Wine smoke
  --skip-quota                 Skip clawmeter status --agent preflight
  --help                       Show this help

Notes:
  The VM path on Tim's machine is usually ~/quickemu-vms/windows-11.conf.
  Quickemu exposes the host share as \\10.0.2.4\qemu inside Windows.
EOF
}

log() {
  printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*"
}

warn() {
  printf '[%s] WARN: %s\n' "$(date +%H:%M:%S)" "$*" >&2
}

die() {
  printf '[%s] ERROR: %s\n' "$(date +%H:%M:%S)" "$*" >&2
  exit 1
}

have() {
  command -v "$1" >/dev/null 2>&1
}

repo_root() {
  git rev-parse --show-toplevel 2>/dev/null || pwd
}

RUN_VM=0
TRY_SUDO_MSRS=0
TCG_FALLBACK=0
SKIP_WINE=0
SKIP_QUOTA=0
VM_CONF="${HOME}/quickemu-vms/windows-11.conf"
SAFE_VM_CONF=""
VM_RAM="8G"
VM_CPU_CORES=4
MIN_AVAILABLE_GIB=24
UNSAFE_VM_MEMORY=0
SSH_USER="${USER:-tnunamak}"
SSH_PORT=22220
BOOT_WAIT=360
PROBE_INTERVAL=15
OUT_DIR="${HOME}/.tmp/clawmeter-windows-smoke"
VM_OWNED=0
TCG_PID=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --vm) RUN_VM=1; shift ;;
    --try-sudo-msrs) TRY_SUDO_MSRS=1; shift ;;
    --tcg-fallback) TCG_FALLBACK=1; shift ;;
    --vm-conf) VM_CONF="${2:?--vm-conf requires a path}"; shift 2 ;;
    --vm-ram) VM_RAM="${2:?--vm-ram requires a size like 8G}"; shift 2 ;;
    --vm-cpu-cores) VM_CPU_CORES="${2:?--vm-cpu-cores requires a number}"; shift 2 ;;
    --min-available-gib) MIN_AVAILABLE_GIB="${2:?--min-available-gib requires a number}"; shift 2 ;;
    --unsafe-vm-memory) UNSAFE_VM_MEMORY=1; shift ;;
    --ssh-user) SSH_USER="${2:?--ssh-user requires a value}"; shift 2 ;;
    --ssh-port) SSH_PORT="${2:?--ssh-port requires a value}"; shift 2 ;;
    --boot-wait) BOOT_WAIT="${2:?--boot-wait requires seconds}"; shift 2 ;;
    --probe-interval) PROBE_INTERVAL="${2:?--probe-interval requires seconds}"; shift 2 ;;
    --out-dir) OUT_DIR="${2:?--out-dir requires a path}"; shift 2 ;;
    --skip-wine) SKIP_WINE=1; shift ;;
    --skip-quota) SKIP_QUOTA=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

[[ "$BOOT_WAIT" =~ ^[1-9][0-9]{0,8}$ ]] || die "boot-wait must be a positive integer"
[[ "$PROBE_INTERVAL" =~ ^[1-9][0-9]{0,8}$ ]] || die "probe-interval must be a positive integer"

REPO="$(repo_root)"
cd "$REPO"

mkdir -p "$OUT_DIR"
OUT_DIR="$(mktemp -d "${OUT_DIR%/}/run.XXXXXXXX")"
REPORT="${OUT_DIR}/report.txt"
: >"$REPORT"

record() {
  printf '%s\n' "$*" >>"$REPORT"
}

cleanup_vm_runtime_files() {
  local vm_dir="$1" name
  # Quickemu names its runtime files after the VM directory. The smoke run uses
  # a copied config, so the name is not always windows-11.
  name="$(basename "$vm_dir")"
  rm -f \
    "${vm_dir}/.lock" \
    "${vm_dir}/${name}.pid" \
    "${vm_dir}/${name}.ports" \
    "${vm_dir}/${name}.spice" \
    "${vm_dir}/${name}-monitor.socket" \
    "${vm_dir}/${name}.sock" \
    "${vm_dir}/${name}-agent.sock" \
    "${vm_dir}/${name}.swtpm-sock"
}

# Only called for a run that started the guest. Success means quickemu stopped it: a stop that cannot be tried (no quickemu, no config)
# is a failure, because nothing then shows the guest has stopped.
kill_vm_processes() {
  local vm_base="$1"
  [[ -n "$vm_base" ]] && have quickemu && [[ -f "$VM_CONF" ]] || return 1
  (cd "$vm_base" && quickemu --vm "$(basename "$VM_CONF")" --kill >/dev/null 2>&1)
}

pe_subsystem() {
  objdump -x "$1" | sed -n 's/.*(\(Windows [^)]*\)).*/\1/p' | head -1
}

run_quota_preflight() {
  [[ "$SKIP_QUOTA" -eq 1 ]] && return
  if have clawmeter; then
    log "Quota preflight: clawmeter status --agent"
    clawmeter status --agent | tee -a "$REPORT" || warn "quota preflight failed"
  else
    log "Quota preflight: go run ./cmd/clawmeter status --agent"
    go run ./cmd/clawmeter status --agent | tee -a "$REPORT" || warn "quota preflight failed"
  fi
}

build_artifacts() {
  have go || die "go is required"
  log "Building Windows artifacts into ${OUT_DIR}"
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags tray \
    -o "${OUT_DIR}/clawmeter-console.exe" ./cmd/clawmeter
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags tray -ldflags="-H windowsgui" \
    -o "${OUT_DIR}/clawmeter-gui-old-shape.exe" ./cmd/clawmeter
  cp install.ps1 "${OUT_DIR}/install.ps1"
  ls -lh "${OUT_DIR}/clawmeter-console.exe" "${OUT_DIR}/clawmeter-gui-old-shape.exe" | tee -a "$REPORT"
}

check_pe_subsystem() {
  have objdump || die "objdump is required for PE subsystem check"
  local console_subsystem gui_subsystem
  console_subsystem="$(pe_subsystem "${OUT_DIR}/clawmeter-console.exe")"
  gui_subsystem="$(pe_subsystem "${OUT_DIR}/clawmeter-gui-old-shape.exe")"
  log "PE subsystem: console=${console_subsystem}, old_gui=${gui_subsystem}"
  record "PE subsystem: console=${console_subsystem}, old_gui=${gui_subsystem}"
  [[ "$console_subsystem" == "Windows CUI" ]] || die "release-like binary is not Windows CUI"
  [[ "$gui_subsystem" == "Windows GUI" ]] || warn "old-shape GUI comparison binary was not Windows GUI"
}

run_wine_smoke() {
  [[ "$SKIP_WINE" -eq 1 ]] && return
  if ! have wine; then
    warn "wine not installed; skipping Wine stdout smoke"
    return
  fi
  log "Running Wine stdout smoke"
  export WINEPREFIX="${OUT_DIR}/wineprefix"
  mkdir -p "$WINEPREFIX"
  local wine_status=0
  timeout 90 wine "${OUT_DIR}/clawmeter-console.exe" --all --plain \
    >"${OUT_DIR}/wine-console.out" 2>"${OUT_DIR}/wine-console.err" || wine_status=$?
  local bytes
  bytes="$(wc -c <"${OUT_DIR}/wine-console.out")"
  log "Wine console stdout bytes=${bytes}"
  record "Wine console stdout bytes=${bytes}"
  sed -n '1,20p' "${OUT_DIR}/wine-console.out" | tee -a "$REPORT"
  [[ "$wine_status" -eq 0 ]] || die "Wine smoke failed (status ${wine_status})"
  [[ "$bytes" -gt 0 ]] || die "Wine smoke produced no stdout"
}

size_to_mib() {
  local value="$1" mib
  [[ "$value" =~ ^([0-9]{1,9})([GgMm])$ ]] ||
    die "unsupported size ${value}; use values like 8G or 8192M"
  mib=$((10#${BASH_REMATCH[1]}))
  (( mib > 0 )) || die "VM size must be positive"
  case "${BASH_REMATCH[2]}" in
    [Gg]) echo $((mib * 1024)) ;;
    [Mm]) echo "$mib" ;;
  esac
}

mem_available_mib() {
  awk '/MemAvailable:/ {print int($2 / 1024)}' /proc/meminfo
}

swap_used_mib() {
  awk '
    /SwapTotal:/ {total=$2}
    /SwapFree:/ {free=$2}
    END {print int((total - free) / 1024)}
  ' /proc/meminfo
}

vm_memory_preflight() {
  local ram_mib available_mib required_mib swap_mib
  ram_mib="$(size_to_mib "$VM_RAM")" || return 1
  available_mib="$(mem_available_mib)"
  required_mib=$((ram_mib + MIN_AVAILABLE_GIB * 1024))
  swap_mib="$(swap_used_mib)"

  log "Memory preflight: vm_ram=${VM_RAM}, available=${available_mib}MiB, required=${required_mib}MiB, swap_used=${swap_mib}MiB"
  record "Memory preflight: vm_ram=${VM_RAM}, available=${available_mib}MiB, required=${required_mib}MiB, swap_used=${swap_mib}MiB"

  if [[ "$UNSAFE_VM_MEMORY" -eq 1 ]]; then
    warn "skipping memory gate because --unsafe-vm-memory was passed"
    return
  fi
  if [[ "$available_mib" -lt "$required_mib" ]]; then
    warn "refusing to boot VM: MemAvailable ${available_mib}MiB < ${required_mib}MiB required (${VM_RAM} VM + ${MIN_AVAILABLE_GIB}GiB headroom)"
    return 1
  fi
  if [[ "$swap_mib" -gt 2048 ]]; then
    warn "swap already has ${swap_mib}MiB in use; treating this as informational because MemAvailable is the VM safety gate"
  fi
}

vm_paths() {
  VM_BASE="$(cd "$(dirname "$VM_CONF")" && pwd)"
  VM_NAME="$(basename "$VM_CONF" .conf)"
  VM_DIR="${VM_BASE}/${VM_NAME}"
}

# This is cooperative admission, not a VM sandbox. Use disposable workers.
admit_vm() {
  have flock || die "flock is required for VM admission"
  [[ "$VM_CPU_CORES" =~ ^[1-4]$ ]] || die "VM CPU budget is 1..4 cores"
  [[ "$VM_RAM" =~ ^[1-9][0-9]{0,3}[GgMm]$ ]] || die "invalid VM RAM"
  local ram_mib
  ram_mib="$(size_to_mib "$VM_RAM")"
  (( ram_mib <= 8192 )) || die "VM RAM budget is at most 8192 MiB"
  vm_paths
  # Lock the canonical directory inode, not an unlinkable lock-file pathname.
  exec {VM_LOCK_FD}<"$VM_BASE"
  flock -n "$VM_LOCK_FD" || die "another smoke run owns this VM directory"
  local old_config="${VM_BASE}/${VM_NAME}-clawmeter-smoke.conf"
  if [[ -e "$old_config" ]]; then
    record "VM admission blocked by $old_config; confirm the earlier guest has stopped before removing the config."
    die "old smoke config exists: $old_config; confirm the earlier guest has stopped before removing it"
  fi
  if nc -z 127.0.0.1 "$SSH_PORT"; then
    die "SSH port $SSH_PORT is already occupied"
  fi
}

# Stop the launcher this run started. A TERM during startup can arrive before
# Quickemu writes its runtime PID file, so --kill alone would miss it.
stop_launcher() {
  local pid="${QUICKEMU_PID:-}" tries
  [[ -n "$pid" ]] || return 0
  kill -TERM "$pid" 2>/dev/null || return 0
  for tries in 1 2 3 4 5 6 7 8 9 10; do
    kill -0 "$pid" 2>/dev/null || break
    sleep 0.5
  done
  kill -KILL "$pid" 2>/dev/null
  wait "$pid" 2>/dev/null
}

# A TERM or INT that lands between starting a child and recording its PID would
# run cleanup before the child is owned, leaving it free to start QEMU later.
# Hold such signals while launching, then act on one that arrived.
SIGNAL_PENDING=0
defer_signals() {
  SIGNAL_PENDING=0
  trap 'SIGNAL_PENDING=130' INT
  trap 'SIGNAL_PENDING=143' TERM
}

release_signals() {
  trap 'exit 130' INT
  trap 'exit 143' TERM
  (( SIGNAL_PENDING == 0 )) || exit "$SIGNAL_PENDING"
}

# Stop a process this run started with setsid (the TCG fallback), and its group.
# Signal the PID as well as the group: before setsid runs there is no group yet,
# and the owned PID could still go on to launch QEMU after cleanup.
stop_group() {
  local pid="${1:-}" tries
  [[ -n "$pid" ]] || return 0
  kill -TERM -- "-$pid" 2>/dev/null
  kill -TERM "$pid" 2>/dev/null
  for tries in 1 2 3 4 5 6 7 8 9 10; do
    kill -0 "$pid" 2>/dev/null || kill -0 -- "-$pid" 2>/dev/null || break
    sleep 0.5
  done
  kill -KILL -- "-$pid" 2>/dev/null
  kill -KILL "$pid" 2>/dev/null
  wait "$pid" 2>/dev/null
}

cleanup_run() {
  local status=$?
  trap - EXIT INT TERM
  set +e
  if [[ "$VM_OWNED" -eq 1 ]]; then
    stop_group "${TCG_PID:-}"
    stop_launcher
    if kill_vm_processes "$VM_BASE"; then
      cleanup_vm_runtime_files "$VM_DIR"
      cleanup_safe_vm_conf
    else
      # The guest may still be running: keep its config and runtime files so the next admission refuses until it is confirmed stopped.
      record "Cleanup could not stop the guest; kept ${SAFE_VM_CONF:-the VM config} and the runtime files. Confirm the guest has stopped before retrying."
      echo "cleanup could not stop the VM; kept ${SAFE_VM_CONF:-the VM config}" >&2
    fi
  else
    cleanup_safe_vm_conf
  fi
  # Keep report/logs on both success and failure.
  exit "$status"
}

require_no_vm_runtime_marker() {
  local marker
  for marker in "${VM_DIR}/.lock" "${VM_DIR}/${VM_NAME}.pid"; do
    if [[ -e "$marker" || -L "$marker" ]]; then
      die "VM runtime state already exists: $marker; inspect the disposable worker"
    fi
  done
}

prepare_safe_vm_conf() {
  vm_paths
  # Check the original VM identity before creating the temporary config.
  require_no_vm_runtime_marker
  local source_conf="$VM_CONF"
  local safe_conf="${VM_BASE}/${VM_NAME}-clawmeter-smoke.conf"

  awk -v ram="$VM_RAM" -v cpu="$VM_CPU_CORES" '
    BEGIN { saw_ram=0; saw_cpu=0 }
    /^ram=/ { print "ram=\"" ram "\""; saw_ram=1; next }
    /^cpu_cores=/ { print "cpu_cores=\"" cpu "\""; saw_cpu=1; next }
    { print }
    END {
      if (!saw_ram) print "ram=\"" ram "\""
      if (!saw_cpu) print "cpu_cores=\"" cpu "\""
    }
  ' "$source_conf" >"$safe_conf"

  SAFE_VM_CONF="$safe_conf"
  VM_CONF="$safe_conf"
  vm_paths
  log "Using temporary VM config ${VM_CONF} with ram=${VM_RAM}, cpu_cores=${VM_CPU_CORES}"
  record "Temporary VM config: ${VM_CONF}"
}

cleanup_safe_vm_conf() {
  if [[ -n "$SAFE_VM_CONF" ]]; then
    rm -f "$SAFE_VM_CONF"
  fi
}

copy_artifacts_to_vm_share() {
  vm_paths
  SHARE_DIR="${VM_BASE}/clawmeter-test"
  mkdir -p "$SHARE_DIR" || return 1
  # Remove any earlier copy first, so a failed copy cannot leave a stale
  # executable that the guest would test in place of this build.
  rm -f "${SHARE_DIR}/clawmeter.exe" "${SHARE_DIR}/install.ps1" || return 1
  cp "${OUT_DIR}/clawmeter-console.exe" "${SHARE_DIR}/clawmeter.exe" || return 1
  cp "${OUT_DIR}/install.ps1" "${SHARE_DIR}/install.ps1" || return 1
  log "Copied artifacts to ${SHARE_DIR}"
  record "Windows share path inside guest: \\\\10.0.2.4\\qemu\\clawmeter-test"
}

maybe_set_ignore_msrs() {
  if [[ ! -r /sys/module/kvm/parameters/ignore_msrs ]]; then
    warn "cannot read kvm.ignore_msrs; continuing"
    return
  fi
  local state
  state="$(cat /sys/module/kvm/parameters/ignore_msrs)"
  log "kvm.ignore_msrs=${state}"
  record "kvm.ignore_msrs=${state}"
  if [[ "$state" == "Y" || "$state" == "1" ]]; then
    return
  fi
  if [[ "$TRY_SUDO_MSRS" -eq 1 ]]; then
    log "Trying sudo tee /sys/module/kvm/parameters/ignore_msrs"
    if echo 1 | sudo tee /sys/module/kvm/parameters/ignore_msrs >/dev/null; then
      log "Set kvm.ignore_msrs=1"
      return
    fi
    warn "failed to set kvm.ignore_msrs with sudo"
  fi
  warn "Windows KVM boot may fail until you run: echo 1 | sudo tee /sys/module/kvm/parameters/ignore_msrs"
}

capture_screen() {
  local suffix="$1"
  vm_paths
  local ppm="${OUT_DIR}/screen-${suffix}.ppm"
  local png="${OUT_DIR}/screen-${suffix}.png"
  if [[ -S "${VM_DIR}/${VM_NAME}-monitor.socket" ]]; then
    if ! { printf 'screendump %s\n' "$ppm" | timeout 10 socat - "UNIX-CONNECT:${VM_DIR}/${VM_NAME}-monitor.socket"; } >/dev/null 2>&1; then
      warn "Screenshot monitor failed or timed out (${suffix})"
      return 0
    fi
    if [[ -s "$ppm" ]] && have convert; then
      if ! timeout -k 2 5 convert "$ppm" "$png" >/dev/null 2>&1; then
        rm -f -- "$png" || true
      fi
    fi
    if [[ -s "$png" ]]; then
      log "Captured screen: ${png}"
    elif [[ -s "$ppm" ]]; then
      log "Captured screen: ${ppm}"
    fi
  fi
  return 0
}

run_ssh_command() {
  timeout 20 ssh \
    -o BatchMode=yes \
    -o StrictHostKeyChecking=no \
    -o UserKnownHostsFile=/dev/null \
    -o ConnectTimeout=5 \
    -p "$SSH_PORT" \
    "${SSH_USER}@127.0.0.1" \
    "$@"
}

probe_ssh_ready() {
  local limit="${1:-10}"
  local out_file="${OUT_DIR}/ssh-probe.out"
  rm -f "$out_file"
  if timeout "$limit" ssh \
    -o BatchMode=yes \
    -o StrictHostKeyChecking=no \
    -o UserKnownHostsFile=/dev/null \
    -o ConnectTimeout=5 \
    -p "$SSH_PORT" \
    "${SSH_USER}@127.0.0.1" \
    'echo clawmeter-ssh-ready' >"$out_file" 2>&1; then
    grep -q 'clawmeter-ssh-ready' "$out_file"
    return
  fi
  if grep -Eiq 'permission denied|publickey|password|keyboard-interactive' "$out_file" 2>/dev/null; then
    return 2
  fi
  return 1
}

# PowerShell body for the guest smoke. It must fail when the share or the
# executable is missing: if PowerShell cannot start the program, $LASTEXITCODE
# stays unset and "exit $nativeExit" would exit 0 and report a false pass.
guest_smoke_body() {
  local exe="$1"
  printf '%s' "\$ErrorActionPreference = 'Stop'; \$exe = '${exe}'; if (-not (Test-Path -LiteralPath \$exe)) { exit 44 }; \$global:LASTEXITCODE = \$null; Set-Content -LiteralPath \$env:TEMP\\clawmeter-smoke.txt -Value ''; & \$exe --all --plain | Tee-Object -FilePath \$env:TEMP\\clawmeter-smoke.txt; \$nativeExit = \$LASTEXITCODE; if (\$null -eq \$nativeExit) { exit 45 }; if (\$nativeExit -ne 0) { exit \$nativeExit }; if ((Get-Content -Raw \$env:TEMP\\clawmeter-smoke.txt).Trim().Length -eq 0) { exit 42 }"
}

run_guest_cli_smoke() {
  local remote
  remote="powershell -NoProfile -ExecutionPolicy Bypass -Command \"$(guest_smoke_body '\\10.0.2.4\qemu\clawmeter-test\clawmeter.exe')\""
  log "Running guest CLI smoke over SSH"
  run_ssh_command "$remote" | tee -a "$REPORT"
}

start_quickemu_vm() {
  [[ -f "$VM_CONF" ]] || die "VM config not found: $VM_CONF"
  have quickemu || die "quickemu is required for --vm"
  have socat || die "socat is required for QEMU monitor screenshots"
  have nc || die "nc is required for SSH port probes"

  admit_vm
  vm_memory_preflight || return 1
  prepare_safe_vm_conf || return 1
  # Recheck under the temporary name before replacing shared artifacts.
  require_no_vm_runtime_marker
  copy_artifacts_to_vm_share || { warn "could not copy artifacts to the VM share"; return 1; }
  maybe_set_ignore_msrs

  local log_file="${OUT_DIR}/quickemu.log"
  log "Starting Quickemu VM: ${VM_CONF}"
  defer_signals
  (
    cd "$VM_BASE"
    exec quickemu --vm "$(basename "$VM_CONF")" \
      --display none \
      --viewer none \
      --public-dir "$VM_BASE" \
      --ssh-port "$SSH_PORT"
  ) >"$log_file" 2>&1 &
  QUICKEMU_PID=$!
  VM_OWNED=1
  release_signals
  record "quickemu_pid=${QUICKEMU_PID}"
  log "Quickemu launcher pid=${QUICKEMU_PID}; log=${log_file}"

  local started=$SECONDS deadline waited remaining delay
  deadline=$((started + BOOT_WAIT))
  local screenshot_count=0 next_screenshot=60
  local vm_name_re
  vm_name_re="$(printf '%s\n' "$VM_NAME" | sed 's/[][\\.^$*+?(){}|]/\\&/g')"
  local vm_process_re="qemu-system-x86_64.*[[:space:]/=,]${vm_name_re}([[:space:]/,]|$)"
  while (( SECONDS < deadline )); do
    remaining=$((deadline - SECONDS))
    delay="$PROBE_INTERVAL"
    (( delay <= remaining )) || delay="$remaining"
    sleep "$delay"
    remaining=$((deadline - SECONDS))
    (( remaining > 0 )) || break
    waited=$((SECONDS - started))
    if ! pgrep -f "$vm_process_re" >/dev/null; then
      warn "QEMU is not running after ${waited}s"
      sed -n '1,160p' "$log_file" | tee -a "$REPORT"
      return 2
    fi
    if (( waited >= next_screenshot )); then
      screenshot_count=$((screenshot_count + 1))
      next_screenshot=$(( (waited / 60 + 1) * 60 ))
      capture_screen "${screenshot_count}"
    fi
    remaining=$((deadline - SECONDS))
    (( remaining > 0 )) || break
    (( remaining <= 10 )) || remaining=10
    if probe_ssh_ready "$remaining"; then
      log "SSH is ready on port ${SSH_PORT} after ${waited}s"
      if run_guest_cli_smoke; then
        log "Guest CLI smoke passed"
        return 0
      fi
      warn "SSH port is open, but command auth/execution failed"
      return 3
    else
      ssh_status=$?
      if [[ "$ssh_status" -eq 2 ]]; then
        warn "SSH answered, but ${SSH_USER} auth failed"
        sed -n '1,40p' "${OUT_DIR}/ssh-probe.out" | tee -a "$REPORT"
        return 3
      fi
    fi
    log "Waiting for guest SSH (${waited}/${BOOT_WAIT}s)"
  done
  warn "VM did not become SSH-reachable within ${BOOT_WAIT}s"
  capture_screen "final"
  return 4
}

should_try_tcg() {
  [[ "$TCG_FALLBACK" -eq 1 && ( "$1" -eq 2 || "$1" -eq 4 ) ]]
}

start_tcg_fallback() {
  [[ "$TCG_FALLBACK" -eq 1 ]] || return 0
  vm_paths
  local generated="${VM_DIR}/${VM_NAME}.sh"
  [[ -f "$generated" ]] || {
    warn "Quickemu did not generate ${generated}; cannot run TCG fallback"
    return 1
  }
  log "Trying slow TCG fallback for ${BOOT_WAIT}s"
  # The first (KVM) attempt must be fully stopped before its runtime state is
  # removed, or a late KVM guest could answer the probes below.
  stop_launcher
  QUICKEMU_PID=""
  # This function runs as an if-condition, where set -e does not apply: test the stop by hand.
  if ! kill_vm_processes "$VM_BASE"; then
    warn "could not stop the first guest; keeping its runtime files and not starting TCG"
    return 1
  fi
  cleanup_vm_runtime_files "$VM_DIR"
  local tcg_script="${OUT_DIR}/tcg-launch.sh"
  # Only the generated, comma-delimited -machine accel=kvm form is supported.
  # Refuse other KVM syntax rather than accidentally launching it unchanged.
  local kvm_clause='(^|,)accel=kvm([,[:space:]]|$)'
  local tcg_clause='(^|,)accel=tcg([,[:space:]]|$)'
  local kvm_token="(^|[=,[:space:]\"'])(kvm|-enable-kvm)([,[:space:]\"']|$)"
  if [[ "$(grep -oE "$kvm_clause" "$generated" | wc -l)" -ne 1 ||
        "$(grep -oE "$kvm_token" "$generated" | wc -l)" -ne 1 ]]; then
    warn "unsupported launch script"
    return 1
  fi
  perl -0pe \
    's/(^|,)accel=kvm(?=[,\s]|$)/${1}accel=tcg/gm; s/-cpu host,[^\n]+\\\\\n/    -cpu max \\\n/s; s/-m 32G/-m 8G/g; s/-display egl-headless,[^\n]+\\\\\n/    -display none \\\n/s; s/ 2>\/dev\/null\s*$/ 2>windows-11\/tcg.err/s' \
    "$generated" >"$tcg_script" || { warn "could not write ${tcg_script}"; return 1; }
  if [[ "$(grep -oE "$tcg_clause" "$tcg_script" | wc -l)" -ne 1 ]] ||
      grep -Eq "$kvm_token" "$tcg_script"; then
    rm -f -- "$tcg_script"
    warn "unsupported launch script"
    return 1
  fi
  # Own session: cleanup_run can then stop timeout, bash and QEMU as one group.
  defer_signals
  (cd "$VM_BASE" && exec setsid timeout "$BOOT_WAIT" bash "$tcg_script") &
  TCG_PID=$!
  release_signals
  local tcg_launcher="$TCG_PID"
  record "tcg_launcher_pid=${tcg_launcher}"
  local deadline=$((SECONDS + BOOT_WAIT))
  local remaining delay ssh_status
  while (( SECONDS < deadline )); do
    remaining=$((deadline - SECONDS))
    delay="$PROBE_INTERVAL"
    (( delay <= remaining )) || delay="$remaining"
    sleep "$delay"
    remaining=$((deadline - SECONDS))
    (( remaining > 0 )) || break
    (( remaining <= 10 )) || remaining=10
    if probe_ssh_ready "$remaining"; then
      log "TCG SSH is ready"
      if run_guest_cli_smoke; then
        log "TCG guest CLI smoke passed"
        return 0
      fi
      warn "TCG guest CLI smoke failed"
      return 3
    else
      ssh_status=$?
      if [[ "$ssh_status" -eq 2 ]]; then
        warn "TCG SSH answered, but ${SSH_USER} auth failed"
        return 3
      fi
    fi
  done
  capture_screen "tcg"
  warn "TCG SSH port did not become usable within ${BOOT_WAIT}s"
  return 4
}

main() {
  log "Writing report to ${REPORT}"
  run_quota_preflight
  build_artifacts
  check_pe_subsystem
  run_wine_smoke

  local exit_status=0
  if [[ "$RUN_VM" -eq 1 ]]; then
    trap cleanup_run EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    set +e
    start_quickemu_vm
    vm_status=$?
    set -e
    if [[ "$vm_status" -ne 0 ]]; then
      warn "Quickemu VM smoke did not complete successfully (status ${vm_status})"
      exit_status="$vm_status"
      # Fall back only when the KVM guest never answered (QEMU gone or no SSH);
      # an answering guest with failed auth or commands is a real failure.
      if should_try_tcg "$vm_status" && start_tcg_fallback; then
        exit_status=0
      fi
    fi
    # EXIT trap owns cleanup, including failed or interrupted probes.
  fi

  log "Done. Report: ${REPORT}"
  return "$exit_status"
}

main "$@"
