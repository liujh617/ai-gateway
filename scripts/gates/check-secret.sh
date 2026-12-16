#!/usr/bin/env bash
# G2-SECRET：密钥特征与敏感文件跟踪检查。只读，不修改任何文件。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT" || exit 2

allow='test-gateway-key|<your-key>|your-key|YOUR_KEY|YOUR_|changeme|CHANGEME|placeholder|PLACEHOLDER|example|EXAMPLE|dummy|DUMMY|REDACTED|redacted|xxx|XXX|\*\*\*|\.\.\.'

patterns=(
  'sk-[A-Za-z0-9]{20,}'
  'AKIA[0-9A-Z]{16}'
  'ghp_[A-Za-z0-9]{30,}'
  'xox[baprs]-[A-Za-z0-9-]{10,}'
  '-----BEGIN [A-Z ]*PRIVATE KEY-----'
  'Bearer [A-Za-z0-9._-]{30,}'
)

findings=""
count=0

for p in "${patterns[@]}"; do
  hits="$(git grep -nI -E "$p" -- . 2>/dev/null | grep -vE "$allow" || true)"
  if [ -n "$hits" ]; then
    findings="${findings}${hits}"$'\n'
    count=$((count + $(printf '%s\n' "$hits" | wc -l | tr -d ' ')))
  fi
done

tracked_config="$(git ls-files -- 'config.json' 2>/dev/null || true)"
if [ -n "$tracked_config" ]; then
  findings="${findings}TRACKED: config.json (真实本地配置不得入库)"$'\n'
  count=$((count + 1))
fi

tracked_audit="$(git ls-files -- 'audit/*' '*.jsonl' 2>/dev/null || true)"
if [ -n "$tracked_audit" ]; then
  findings="${findings}TRACKED audit artifacts: $(printf '%s' "$tracked_audit" | tr '\n' ' ')"$'\n'
  count=$((count + 1))
fi

if [ "$count" -eq 0 ]; then
  printf 'G2-SECRET\tPASS\tno secret-like or sensitive tracked files\n'
  exit 0
fi

summary="$(printf '%s' "$findings" | sed '/^$/d' | head -n 12 | tr '\n' ';')"
printf 'G2-SECRET\tFAIL\t%s\n' "$summary"
exit 1
