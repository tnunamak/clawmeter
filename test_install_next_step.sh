#!/bin/sh
# Test only the installer’s display branches, not the installation or PATH setup.
set -eu
cd "$(dirname "$0")"

ending=$(sed -n '/^setup_hint=""$/,/^trap .* TERM$/p' install.sh)
hint=$(sed -n '/^# --- Setup next step ---$/,/^add_to_path$/p' install.sh | sed '$d')
closing=$(sed -n '/^# --- Closing guidance ---$/,$p' install.sh)
tray=$(sed -n '/^TRAY_PACKAGE_MISSING=""$/,/^# --- Enable launch-at-login/p' install.sh)
then=$closing
failed=0
ran=0
check() {
  expected=$1
  shift
  ran=$((ran + 1))
  actual=$(
    /bin/sh -eu -c '
      say() { printf "%s\n" "$*"; }
      PATH=$1
      INSTALL_DIR=/invented/bin
      NO_MODIFY_PATH=$2
      DO_START=$3
      DO_AUTOSTART=$4
      BINARY=clawmeter
      TMPDIR=/invented/no-such-folder
      eval "$5"
      eval "$6"
      eval "$7"
    ' sh "$@" "$ending" "$hint" "$then"
  ) || :
  last=$(printf '%s\n' "$actual" | tail -n 1)
  if [ "$last" = "$expected" ]; then
    printf 'ok %s\n' "$ran"
  else
    printf 'not ok %s: expected %s, got %s\n' "$ran" "$expected" "$last"
    failed=$((failed + 1))
  fi
}
check 'Next, run: clawmeter setup --all' /invented/bin:/bin '' 0 0
check 'Open a new terminal, then run: clawmeter setup --all' /bin '' 0 0
check 'Open a new terminal, then run: clawmeter setup --all' /bin '' 1 0
check 'Next, run: clawmeter setup --all' /invented/bin:/bin '' 1 1
check 'Add /invented/bin to PATH, then run: clawmeter setup --all' /bin 1 0 1
# A step that fails after Clawmeter is installed must not swallow the next step.
then='false'
check 'Next, run: clawmeter setup --all' /invented/bin:/bin '' 0 0
then='kill -TERM $$; sleep 1'
check 'Next, run: clawmeter setup --all' /invented/bin:/bin '' 0 0
# What to install for the tray icon, for each kind of system: manager found, sudo without password.
tray_check() {
  ran=$((ran + 1))
  if actual=$(HAVE=$2 SUDO=$3 USER_ID=${5:-1000} /bin/sh -eu -c '
      say() { printf "%s\n" "$*"; }
      warn() { say "$@"; }
      ldconfig() { :; }
      id() { echo "$USER_ID"; }
      apk() { say "ran without sudo: apk $*"; }
      command() { [ "$2" = "$HAVE" ]; }
      sudo() { [ "$SUDO" = yes ] && { [ "$1" = -n ] || say "ran: $*"; }; }
      OS=linux DO_START=1 DO_AUTOSTART=0
      eval "$1"
      say "missing=$TRAY_PACKAGE_MISSING"
    ' sh "$tray") && printf '%s\n' "$actual" | grep -qF "$1" && printf '%s\n' "$actual" | grep -qx "missing=$4"; then
    printf 'ok %s\n' "$ran"
  else
    printf 'not ok %s: expected %s, got %s\n' "$ran" "$1" "$actual"
    failed=$((failed + 1))
  fi
}
tray_check 'ran: dnf install -y -q libayatana-appindicator3-gtk3-devel' dnf yes ''
tray_check 'Install it with: sudo dnf install -y -q libayatana-appindicator3-gtk3-devel' dnf no 1
tray_check 'ran without sudo: apk add libayatana-appindicator-dev' apk no '' 0
tray_check 'Install it with the package manager of your system.' none yes 1
printf '%s/%s passed\n' "$((ran - failed))" "$ran"
[ "$failed" = 0 ]
