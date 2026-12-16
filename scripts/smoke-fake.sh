#!/usr/bin/env bash
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-common.sh"

root="$(smoke_root)"
addr="${GATEWAY_ADDR:-127.0.0.1:18080}"
api_key="${GATEWAY_API_KEY:-test-gateway-key}"
log="${TMPDIR:-/tmp}/open-ai-gateway-smoke.log"
tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/open-ai-gateway-smoke.XXXXXX")"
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

curl -fsS "http://$addr/healthz" | grep -q '"status":"ok"'

curl -fsS "http://$addr/readyz" | grep -q '"status":"ready"'

curl -fsS "http://$addr/version" | grep -q '"version"'

curl -fsSI "http://$addr/healthz" \
  | tr -d '\r' \
  | grep -qi '^X-Content-Type-Options: nosniff$'

curl -fsSI "http://$addr/healthz" \
  -H "X-Request-Id: smoke-request-1" \
  | tr -d '\r' \
  | grep -qi '^X-Request-Id: smoke-request-1$'

curl -fsSI "http://$addr/metrics" \
  | tr -d '\r' \
  | grep -qi '^X-Content-Type-Options: nosniff$'

curl -sS -D - -o /dev/null "http://$addr/v1/models" \
  | tr -d '\r' \
  | grep -qi '^X-Content-Type-Options: nosniff$'

curl -fsS "http://$addr/metrics" \
  | grep -q 'open_ai_gateway_http_requests_total'

curl -fsS "http://$addr/v1/models" \
  -H "Authorization: Bearer $api_key" \
  | grep -q '"id":"test-model"'

curl -fsS "http://$addr/v1/chat/completions" \
  -H "Authorization: Bearer $api_key" \
  -H "Content-Type: application/json" \
  -d '{"model":"test-model","messages":[{"role":"user","content":"hello"}]}' \
  | grep -q '"object":"chat.completion"'

curl -fsS -N "http://$addr/v1/chat/completions" \
  -H "Authorization: Bearer $api_key" \
  -H "Content-Type: application/json" \
  -d '{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}' \
  | grep -q 'data: \[DONE\]'

curl -fsS "http://$addr/v1/embeddings" \
  -H "Authorization: Bearer $api_key" \
  -H "Content-Type: application/json" \
  -d '{"model":"test-model","input":"hello"}' \
  | grep -q '"object":"list"'

metrics="$(curl -fsS "http://$addr/metrics")"
grep -q 'open_ai_gateway_tokens_total' <<<"$metrics"
grep -q 'open_ai_gateway_provider_health_status' <<<"$metrics"
grep -q 'client="default"' <<<"$metrics"

echo "smoke-ok"
