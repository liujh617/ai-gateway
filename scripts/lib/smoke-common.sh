#!/usr/bin/env bash
# Shared helpers for scripts/smoke-*.sh.
#
# Goals:
# - local curl probes never go through an ambient http_proxy
# - gateway processes run from an empty temporary directory so a local
#   config.json in the repository root is not auto-discovered
# - the gateway binary is built once (Makefile passes GATEWAY_BIN; direct
#   script runs build once into their temporary directory)

# Local curl wrapper: always bypass proxies for loopback probes.
curl() {
  command curl --noproxy '*' "$@"
}

# Resolve relative GATEWAY_BIN before any caller changes directory.
if [ -n "${GATEWAY_BIN:-}" ]; then
  case "$GATEWAY_BIN" in
    /*) ;;
    *) GATEWAY_BIN="$(cd "$(dirname "$GATEWAY_BIN")" && pwd)/$(basename "$GATEWAY_BIN")" ;;
  esac
  export GATEWAY_BIN
fi

# Keep relative GATEWAY_AUDIT_PATH pointing at the caller's working directory
# even though the gateway itself runs from the temporary directory.
if [ -n "${GATEWAY_AUDIT_PATH:-}" ]; then
  case "$GATEWAY_AUDIT_PATH" in
    /*) ;;
    *) GATEWAY_AUDIT_PATH="$(pwd)/$GATEWAY_AUDIT_PATH"; export GATEWAY_AUDIT_PATH ;;
  esac
fi

smoke_root() {
  (cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
}

# Prints the gateway binary to use, building it once into <out> when
# GATEWAY_BIN was not provided by the caller.
smoke_gateway_binary() {
  local root="$1" out="$2"
  if [ -n "${GATEWAY_BIN:-}" ]; then
    if [ ! -x "$GATEWAY_BIN" ]; then
      echo "GATEWAY_BIN is not executable: $GATEWAY_BIN" >&2
      return 1
    fi
    printf '%s\n' "$GATEWAY_BIN"
    return 0
  fi
  (cd "$root" && CGO_ENABLED=0 go build -o "$out" ./cmd/gateway) || return 1
  printf '%s\n' "$out"
}

# Starts the gateway from a clean working directory.
# Sets the global `smoke_pid` for the caller's cleanup trap.
smoke_start_gateway() {
  local bin="$1" run_dir="$2" log="$3"
  shift 3
  (
    cd "$run_dir" || exit 1
    exec env "$@" "$bin"
  ) >"$log" 2>&1 &
  smoke_pid=$!
}
