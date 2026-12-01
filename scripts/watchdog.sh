#!/bin/bash
# Watchdog for agent work: every 30 s, kill what looks stuck.
#   - agent shell commands (Claude tool shells) older than MAX_SHELL_MIN
#   - wait loops (until/while ... sleep) older than MAX_LOOP_MIN
#   - test binaries (sw-e2e, sw-eval, go test *.test) older than MAX_TEST_MIN
# It never touches the installed app (/Applications/Sourdine.app) or the
# Core Audio driver. If the app was stopped for a test and nothing restarts
# it, it reopens it after APP_DOWN_MIN minutes.
# Log: $LOG (one line per action).
set -u
MAX_SHELL_MIN=${MAX_SHELL_MIN:-20}
MAX_LOOP_MIN=${MAX_LOOP_MIN:-5}
MAX_TEST_MIN=${MAX_TEST_MIN:-10}
APP_DOWN_MIN=${APP_DOWN_MIN:-5}
LOG=${LOG:-${KIROCREW_SCRATCH:-/tmp}/watchdog.log}
STATE=$(mktemp -d)
log() { echo "$(date +%H:%M:%S) $*" >>"$LOG"; }

age_min() { # minutes since we first saw pid $1
	local f="$STATE/$1"
	[[ -f $f ]] || date +%s >"$f"
	echo $(( ($(date +%s) - $(cat "$f")) / 60 ))
}

app_down_since=""
log "watchdog started (shell ${MAX_SHELL_MIN}m, loop ${MAX_LOOP_MIN}m, test ${MAX_TEST_MIN}m)"
while true; do
	# Agent tool shells.
	for pid in $(pgrep -f "shell-snapshots/snapshot-zsh" 2>/dev/null); do
		[[ $pid == $$ ]] && continue
		cmd=$(pgrep -lf "" 2>/dev/null | awk -v p="$pid" '$1==p{ $1=""; print }')
		[[ $cmd == *watchdog.sh* ]] && continue
		a=$(age_min "$pid")
		limit=$MAX_SHELL_MIN
		[[ $cmd == *"until "* || $cmd == *"while "* ]] && limit=$MAX_LOOP_MIN
		if (( a >= limit )); then
			snippet=$(echo "$cmd" | grep -oE "eval '.{0,160}" | head -1)
			pkill -TERM -P "$pid" 2>/dev/null
			kill "$pid" 2>/dev/null && log "killed shell $pid after ${a}m: ${snippet:-?}"
		fi
	done
	# Test binaries.
	for pid in $(pgrep -f "sw-e2e|sw-eval|sw-transcribe|\.test( |$)" 2>/dev/null); do
		cmd=$(pgrep -lf "" 2>/dev/null | awk -v p="$pid" '$1==p{ $1=""; print }')
		[[ $cmd == *watchdog.sh* || $cmd == *shell-snapshots* ]] && continue
		a=$(age_min "$pid")
		if (( a >= MAX_TEST_MIN )); then
			kill "$pid" 2>/dev/null && log "killed test $pid after ${a}m: $cmd"
		fi
	done
	# Keep the owner's app running.
	if [[ -d /Applications/Sourdine.app ]] && ! pgrep -x Sourdine >/dev/null; then
		[[ -z $app_down_since ]] && app_down_since=$(date +%s)
		if (( ($(date +%s) - app_down_since) / 60 >= APP_DOWN_MIN )); then
			open /Applications/Sourdine.app && log "Sourdine was down ${APP_DOWN_MIN}m: reopened"
			app_down_since=""
		fi
	else
		app_down_since=""
	fi
	# Forget pids that are gone.
	for f in "$STATE"/*; do
		[[ -e $f ]] || continue
		kill -0 "$(basename "$f")" 2>/dev/null || rm -f "$f"
	done
	sleep 30
done
