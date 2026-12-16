#!/usr/bin/env bash
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-common.sh"

root="$(smoke_root)"
addr="${GATEWAY_RESPONSES_TOOLS_SMOKE_ADDR:-127.0.0.1:18085}"
api_key="${GATEWAY_API_KEY:-test-gateway-key}"
log="${TMPDIR:-/tmp}/open-ai-gateway-responses-tools-smoke.log"
tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/open-ai-gateway-responses-tools-smoke.XXXXXX")"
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
  curl -fsS "http://$addr/healthz" >/dev/null 2>&1 && break
  sleep 1
done

tools='[{"type":"function","name":"get_weather","parameters":{"type":"object","properties":{"location":{"type":"string"}},"required":["location"],"additionalProperties":false}}]'
first="$(curl -fsS "http://$addr/v1/responses" -H "Authorization: Bearer $api_key" -H 'Content-Type: application/json' -d "{\"model\":\"test-model\",\"input\":\"weather\",\"tools\":$tools}")"
grep -q '"type":"function_call"' <<<"$first"
grep -q '"call_id":"call_fake_weather"' <<<"$first"

second='{"model":"test-model","input":[{"type":"function_call","id":"fc_client","call_id":"call_fake_weather","name":"get_weather","arguments":"{\"location\":\"Paris\"}","status":"completed"},{"type":"function_call_output","call_id":"call_fake_weather","output":"25C"}],"tools":'
final="$(curl -fsS "http://$addr/v1/responses" -H "Authorization: Bearer $api_key" -H 'Content-Type: application/json' -d "$second$tools}")"
grep -q 'Tool result received: 25C' <<<"$final"

stream="$(curl -fsS -N "http://$addr/v1/responses" -H "Authorization: Bearer $api_key" -H 'Content-Type: application/json' -d "{\"model\":\"test-model\",\"input\":\"weather\",\"stream\":true,\"tools\":$tools}")"
grep -q '^event: response.function_call_arguments.delta$' <<<"$stream"
grep -q '^event: response.function_call_arguments.done$' <<<"$stream"
grep -q '^event: response.completed$' <<<"$stream"

echo "responses-tools-smoke-ok"
