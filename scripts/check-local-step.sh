#!/usr/bin/env bash
# One check-local step: `check-local-step.sh LOGNAME TARGET [VAR=value]` runs
# `make TARGET` with its output in .scratch/check-local/LOGNAME.log and prints PASS or FAIL.
set -uo pipefail
name=$1
shift
log=".scratch/check-local/$name.log"
if make --no-print-directory "$@" >"$log" 2>&1; then
	echo "PASS $*"
else
	echo "FAIL $* (log: $log)"
	grep -E -e '--- FAIL' -e '^FAIL' -e 'panic' "$log" || true
	exit 1
fi
