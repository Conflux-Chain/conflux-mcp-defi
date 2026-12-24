#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
mkdir -p .run
CGO_ENABLED=0 go build -o .run/defi-mcp ./cmd/defi-mcp

# Only this process can report a successful bind in its own log. A health
# check alone could reach an older process on the same port.
log=$(mktemp "$PWD/.run/defi-mcp.XXXXXXXX.log")
nohup ./.run/defi-mcp </dev/null >"$log" 2>&1 &
pid=$!

for ((i = 0; i < 100; i++)); do
    if ! kill -0 "$pid" 2>/dev/null; then
        printf 'Startup failed. See %s\n' "$log" >&2
        exit 1
    fi
    while read -r _ _ message; do
        if [[ $message == 'listening on '* ]]; then
            printf 'Listening on %s (PID %s)\n' "${message#listening on }" "$pid"
            printf 'Log: %s\nStop: kill %s\n' "$log" "$pid"
            exit 0
        fi
    done <"$log"
    sleep 0.1
done

kill "$pid" 2>/dev/null || true
printf 'Startup timed out. See %s\n' "$log" >&2
exit 1
