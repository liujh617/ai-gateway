#!/usr/bin/env bash
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-common.sh"

root="$(smoke_root)"

# Always run the deterministic Codex Responses reasoning/tool loop. This covers
# encrypted reasoning replay without requiring network access or real secrets.
(cd "$root" && go test ./internal/api -run 'TestResponses(DeepSeekStatelessReasoningToolRoundTrip|DeepSeekStreamSealsReasoningBeforeFunctionCall)' -count=1)
echo "smoke-deepseek-deterministic-ok"

if [ -z "${DEEPSEEK_API_KEY:-}" ]; then
	echo "smoke-deepseek-live-skip: DEEPSEEK_API_KEY is not set"
  exit 0
fi

addr="${GATEWAY_ADDR:-127.0.0.1:18081}"
api_key="${GATEWAY_API_KEY:-trae-local-gateway-key}"
model="${DEEPSEEK_SMOKE_MODEL:-deepseek-v4-flash}"
log="${TMPDIR:-/tmp}/open-ai-gateway-deepseek-smoke.log"
reasoning_key="${GATEWAY_REASONING_KEY:-BQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQU}"
tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/open-ai-gateway-deepseek-smoke.XXXXXX")"
run_dir="$tmpdir/cwd"
mkdir -p "$run_dir"
config="$root/config.deepseek.example.json"

bin="$(smoke_gateway_binary "$root" "$tmpdir/open-ai-gateway")"

cleanup() {
  if [ -n "${pid:-}" ]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf "$tmpdir"
}
trap cleanup EXIT

smoke_start_gateway "$bin" "$run_dir" "$log" \
  -u GATEWAY_CONFIG \
  GATEWAY_CONFIG="$config" \
  GATEWAY_ADDR="$addr" \
  GATEWAY_API_KEY="$api_key" \
  GATEWAY_REASONING_KEY="$reasoning_key" \
  DEEPSEEK_API_KEY="$DEEPSEEK_API_KEY"
pid="$smoke_pid"

for _ in $(seq 1 30); do
  if curl -fsS "http://$addr/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

curl -fsS "http://$addr/healthz" | grep -q '"status":"ok"'

curl -fsS "http://$addr/readyz" | grep -q '"status":"ready"'

curl -fsS "http://$addr/v1/models" \
  -H "Authorization: Bearer $api_key" \
  | grep -q "\"id\":\"$model\""

curl -fsS "http://$addr/v1/chat/completions" \
  -H "Authorization: Bearer $api_key" \
  -H "Content-Type: application/json" \
  -d "{\"model\":\"$model\",\"messages\":[{\"role\":\"user\",\"content\":\"Reply with ok.\"}]}" \
  | grep -q '"object":"chat.completion"'

if [ "${DEEPSEEK_SMOKE_STREAM:-0}" = "1" ]; then
  curl -fsS -N "http://$addr/v1/chat/completions" \
    -H "Authorization: Bearer $api_key" \
    -H "Content-Type: application/json" \
    -d "{\"model\":\"$model\",\"stream\":true,\"messages\":[{\"role\":\"user\",\"content\":\"Reply with ok.\"}]}" \
    | grep -q 'data: \[DONE\]'
fi

echo "smoke-deepseek-ok"
