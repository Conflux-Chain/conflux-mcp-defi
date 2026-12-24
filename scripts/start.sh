#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
umask 077
mkdir -p .run
CGO_ENABLED=0 go build -o .run/defi-mcp ./cmd/defi-mcp

log="$PWD/.run/defi-mcp.log"
# Read the new server's startup line directly. exec keeps $! as its PID.
if ! read -r -t 10 status < <(exec nohup ./.run/defi-mcp 2>>"$log") ||
    [[ $status != "Listening on "* ]]; then
    kill "$!" 2>/dev/null || true
    printf 'Startup failed. See %s\n' "$log" >&2
    exit 1
fi

pid=$!
message="$status (PID $pid)"
printf '%s\nLog: %s\nStop: kill %s\n' "$message" "$log" "$pid"
printf '%s\n' "$message" >>"$log" || printf 'Cannot update %s\n' "$log" >&2
