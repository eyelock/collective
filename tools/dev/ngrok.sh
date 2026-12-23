#!/usr/bin/env bash
# Dev-harness ngrok integration. The detected URL feeds GATEWAY_PUBLIC_URL on
# the WEB pane only (display: copy-ready webhook URLs + Slack manifest) — it
# must NEVER reach the gateway pane, where it becomes the JWT `iss` claim
# (ADR-0155) and breaks every member token.
#
# Usage:
#   ngrok.sh url    Echo the https public_url of the running tunnel targeting
#                   the gateway port; empty output (exit 0) when there is none.
#   ngrok.sh pane   Run as the mprocs `ngrok` pane: start a tunnel when
#                   COLLECTIVE_TUNNEL is set, otherwise explain and idle.
#
# COLLECTIVE_TUNNEL contract:
#   unset      no tunnel — `url` answers fast and empty, `pane` idles
#   1          ngrok http <port>            (random ephemeral URL)
#   <domain>   ngrok http --domain=<domain> (your reserved ngrok domain)
set -euo pipefail

# COLLECTIVE_TUNNEL_PORT overrides the tunnel target port (default: GATEWAY_PORT).
# Set to 7500 (web) when running `make dev-c1` to expose the web service for
# c1 hostname routing instead of the gateway for webhook testing.
GATEWAY_PORT="${GATEWAY_PORT:-7100}"
TUNNEL_PORT="${COLLECTIVE_TUNNEL_PORT:-$GATEWAY_PORT}"
NGROK_API="http://localhost:4040/api/tunnels"

# One fast hit on ngrok's local inspection API; echoes the https public_url of
# the tunnel whose config.addr targets the gateway port, or nothing. The 1s
# cap keeps web-pane boot instant when no ngrok is running.
probe() {
	local json
	json="$(curl -fsS --max-time 1 "$NGROK_API" 2>/dev/null)" || return 0
	if command -v jq >/dev/null 2>&1; then
		printf '%s' "$json" | jq -r --arg port "$TUNNEL_PORT" \
			'[.tunnels[] | select((.config.addr | endswith(":" + $port)) and (.public_url | startswith("https"))) | .public_url][0] // empty'
	else
		# No jq: take the first https public_url without checking the target
		# port — a dev machine runs one ngrok session, so this is safe enough.
		printf '%s' "$json" | grep -o '"public_url":"https:[^"]*"' | head -1 | cut -d'"' -f4
	fi
}

cmd_url() {
	local url
	url="$(probe)" || true
	# The ngrok pane may still be booting in parallel — but only wait for it
	# when a tunnel was actually requested.
	if [ -z "$url" ] && [ -n "${COLLECTIVE_TUNNEL:-}" ]; then
		for _ in $(seq 1 15); do
			sleep 1
			url="$(probe)" || true
			[ -n "$url" ] && break
		done
	fi
	printf '%s\n' "$url"
}

# Keep the pane alive without a crash-loop; mprocs restarts exited procs.
idle() {
	while true; do sleep 3600; done
}

cmd_pane() {
	local existing
	if [ -z "${COLLECTIVE_TUNNEL:-}" ]; then
		echo "tunnel not started — run 'make dev-tunnel' (or COLLECTIVE_TUNNEL=1 make dev) to expose the gateway for inbound-webhook testing"
		idle
	fi
	if ! command -v ngrok >/dev/null 2>&1; then
		echo "COLLECTIVE_TUNNEL is set but ngrok is not installed."
		echo "Install: brew install ngrok, then 'ngrok config add-authtoken <token>' (free account: https://ngrok.com)"
		idle
	fi
	existing="$(probe)" || true
	if [ -n "$existing" ]; then
		echo "reusing already-running tunnel: $existing (the free tier allows one ngrok session — not starting a second)"
		idle
	fi
	# Headless on purpose: ngrok's TUI emits escape sequences mprocs's vt100
	# emulator can't render, spamming ./mprocs.log with warnings. Piping
	# through cat makes stdout a non-TTY, so ngrok logs lines instead — the
	# public URL appears as a "started tunnel" log line.
	if [ "$COLLECTIVE_TUNNEL" = "1" ]; then
		ngrok http "$TUNNEL_PORT" --log stdout --log-format term | cat
	else
		ngrok http --domain="$COLLECTIVE_TUNNEL" "$TUNNEL_PORT" --log stdout --log-format term | cat
	fi
}

case "${1:-}" in
url) cmd_url ;;
pane) cmd_pane ;;
*)
	echo "usage: $0 {url|pane}" >&2
	exit 2
	;;
esac
