#!/usr/bin/env bash
# G2-FMT：只检查不修改。输出 ID<TAB>STATUS<TAB>DETAIL。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT" || exit 2

out="$(gofmt -l cmd internal 2>&1)"
code=$?

if [ "$code" -ne 0 ]; then
  printf 'G2-FMT\tFAIL\tgofmt error: %s\n' "$(printf '%s' "$out" | tail -n 3)"
  exit 1
fi

if [ -z "$out" ]; then
  printf 'G2-FMT\tPASS\tgofmt reports no unformatted files\n'
  exit 0
fi

printf 'G2-FMT\tFAIL\tunformatted: %s\n' "$(printf '%s' "$out" | tr '\n' ' ')"
exit 1
