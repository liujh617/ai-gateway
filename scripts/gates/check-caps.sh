#!/usr/bin/env bash
# G2-CAPS：容量上限回归检查。
# 对已知“有界”组件做存在性断言，防止后续改动静默移除上限。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT" || exit 2

# 组件|文件|关键符号|说明
checks=(
  "responsestore_total|internal/responsestore/store.go|MaxTotalBytes|Responses store 总字节上限"
  "responsestore_entries|internal/responsestore/store.go|MaxEntries|Responses store 条目上限"
  "responsestore_ttl|internal/responsestore/store.go|TTL|Responses store TTL"
  "reasoning_envelope|internal/reasoningenvelope/envelope.go|maxEnvelopeBytes|reasoning envelope 字节上限"
  "alert_queue|internal/alert/manager.go|make(chan|告警队列容量"
  "rate_limit_prune|internal/middleware/rate_limit.go|pruneExpiredBuckets|限流桶清理"
  "request_body|internal/config/config.go|MaxRequestBodyBytes|请求体上限"
  "upstream_response|internal/provider/httpx/httpx.go|MaxResponseBodyBytes|上游响应/SSE 上限"
  "audit_rotation|internal/audit/audit.go|rotateIfNeededLocked|审计文件轮转"
)

missing=""
for entry in "${checks[@]}"; do
  IFS='|' read -r name file symbol desc <<<"$entry"
  if [ ! -f "$file" ]; then
    missing="${missing}${name}(missing file) "
    continue
  fi
  if ! grep -qF "$symbol" "$file"; then
    missing="${missing}${name}(${symbol}) "
  fi
done

if [ -n "$missing" ]; then
  printf 'G2-CAPS\tFAIL\tbounded component regressed: %s\n' "$missing"
  exit 1
fi

printf 'G2-CAPS\tPASS\t%s bounded components intact\n' "${#checks[@]}"
exit 0
