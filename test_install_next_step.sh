#!/bin/sh
# Test only the installer’s display branches, not the installation or PATH setup.
set -eu
cd "$(dirname "$0")"

hint=$(sed -n '/^# --- Setup next step ---$/,/^add_to_path$/p' install.sh | sed '$d')
closing=$(sed -n '/^# --- Closing guidance ---$/,$p' install.sh)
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
      eval "$5"
      eval "$6"
    ' sh "$@" "$hint" "$closing"
  )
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
printf '%s/%s passed\n' "$((ran - failed))" "$ran"
[ "$failed" = 0 ]
