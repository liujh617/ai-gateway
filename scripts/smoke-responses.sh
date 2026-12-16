#!/usr/bin/env bash
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-common.sh"

root="$(smoke_root)"
addr="${GATEWAY_RESPONSES_SMOKE_ADDR:-127.0.0.1:18084}"
api_key="${GATEWAY_API_KEY:-test-gateway-key}"
log="${TMPDIR:-/tmp}/open-ai-gateway-responses-smoke.log"
tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/open-ai-gateway-responses-smoke.XXXXXX")"
run_dir="$tmpdir/cwd"
mkdir -p "$run_dir"

cleanup() {
  if [ -n "${pid:-}" ]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf "$tmpdir"
}
trap cleanup EXIT

bin="$(smoke_gateway_binary "$root" "$tmpdir/open-ai-gateway")"

smoke_start_gateway "$bin" "$run_dir" "$log" \
  -u GATEWAY_CONFIG \
  GATEWAY_ADDR="$addr" \
  GATEWAY_API_KEY="$api_key"
pid="$smoke_pid"

for _ in $(seq 1 30); do
  if curl -fsS "http://$addr/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

response="$(curl -fsS "http://$addr/v1/responses" \
  -H "Authorization: Bearer $api_key" \
  -H "Content-Type: application/json" \
  -d '{"model":"test-model","input":"hello"}')"
grep -q '"object":"response"' <<<"$response"
grep -q '"type":"output_text"' <<<"$response"
grep -q 'Hello from open-ai-gateway' <<<"$response"

stream="$(curl -fsS -N "http://$addr/v1/responses" \
  -H "Authorization: Bearer $api_key" \
  -H "Content-Type: application/json" \
  -d '{"model":"test-model","input":"hello","stream":true}')"
grep -q '^event: response.created$' <<<"$stream"
grep -q '^event: response.output_text.delta$' <<<"$stream"
grep -q '^event: response.completed$' <<<"$stream"
if grep -q '\[DONE\]' <<<"$stream"; then
  echo "Responses stream unexpectedly contained [DONE]" >&2
  exit 1
fi

echo "responses-smoke-ok"
