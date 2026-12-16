#!/usr/bin/env bash
# G1 文档检查：任务文档结构、分级、验收、范围、安全隐私、测试方案、人工确认前置项。
# 输出 ID<TAB>STATUS<TAB>DETAIL。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT" || exit 2

TASK="${1:-}"
if [ -z "$TASK" ]; then
  printf 'G1-TASK-DOC\tFAIL\tmissing task id\n'
  exit 2
fi

matches=(tasks/"${TASK}"-*.md tasks/"${TASK}".md)
DOC=""
found=0
for m in "${matches[@]}"; do
  if [ -f "$m" ]; then
    DOC="$m"
    found=$((found + 1))
  fi
done

if [ "$found" -eq 0 ]; then
  printf 'G1-TASK-DOC\tFAIL\ttasks/%s-*.md not found\n' "$TASK"
  exit 1
fi

printf 'G1-TASK-DOC\tPASS\t%s\n' "$DOC"

if [ "$found" -gt 1 ]; then
  printf 'G1-TASK-ID\tFAIL\t%d task docs share id %s\n' "$found" "$TASK"
else
  printf 'G1-TASK-ID\tPASS\tunique task id %s\n' "$TASK"
fi

required_sections=(
  "背景"
  "目标"
  "范围"
  "非目标"
  "计划修改文件"
  "安全与隐私影响"
  "测试方案"
  "验收"
  "回滚方案"
  "状态"
  "验证记录"
)
missing=""
for s in "${required_sections[@]}"; do
  if ! grep -qE "^#{2,3}[[:space:]]+${s}" "$DOC"; then
    case "$s" in
      验收)
        if ! grep -qE "^#{2,3}[[:space:]]+验收标准" "$DOC"; then
          missing="${missing}${s} "
        fi
        ;;
      *)
        missing="${missing}${s} "
        ;;
    esac
  fi
done

if [ -n "$missing" ]; then
  printf 'G1-TASK-FRONT\tFAIL\tmissing sections: %s\n' "$missing"
else
  printf 'G1-TASK-FRONT\tPASS\tall required sections present\n'
fi

LEVEL="$(grep -oE '级别：L[123]' "$DOC" | head -n 1 | grep -oE 'L[123]' || true)"
if [ -n "$LEVEL" ]; then
  printf 'G1-LEVEL\tPASS\t%s\n' "$LEVEL"
else
  printf 'G1-LEVEL\tFAIL\t缺少 级别：L1|L2|L3\n'
fi

section_body() {
  awk -v name="$1" '
    $0 ~ "^#{2,3}[[:space:]]+"name"([[:space:]]|$)" {flag=1; next}
    flag && /^#{2,3}[[:space:]]/ {flag=0}
    flag {print}
  ' "$DOC"
}

nonempty() {
  section_body "$1" | sed 's/<!--.*//' | sed '/^[[:space:]]*$/d' | head -n 1
}

acceptance="$(section_body "验收" | sed '/^[[:space:]]*$/d' | head -n 1)"
if [ -z "$acceptance" ]; then
  acceptance="$(section_body "验收标准" | sed '/^[[:space:]]*$/d' | head -n 1)"
fi
if [ -n "$acceptance" ]; then
  printf 'G1-ACCEPTANCE\tPASS\t验收 has entries\n'
else
  printf 'G1-ACCEPTANCE\tFAIL\t验收 小节为空\n'
fi

scope="$(nonempty "计划修改文件")"
if [ -n "$scope" ]; then
  printf 'G1-SCOPE\tPASS\t计划修改文件 has entries\n'
else
  printf 'G1-SCOPE\tFAIL\t计划修改文件 为空，G2 无法判定范围\n'
fi

secpriv="$(nonempty "安全与隐私影响")"
if [ -n "$secpriv" ]; then
  printf 'G1-SEC-PRIV\tPASS\t安全与隐私影响 已填写\n'
else
  printf 'G1-SEC-PRIV\tFAIL\t安全与隐私影响 为空\n'
fi

testplan="$(nonempty "测试方案")"
if [ -n "$testplan" ]; then
  printf 'G1-TEST-PLAN\tPASS\t测试方案 已填写\n'
else
  printf 'G1-TEST-PLAN\tFAIL\t测试方案 为空\n'
fi

if [ "$LEVEL" = "L1" ]; then
  printf 'G1-DESIGN\tNOT_APPLICABLE\tL1 不要求独立设计文档\n'
else
  design_line="$(grep -E '关联需求/设计' "$DOC" | head -n 1 || true)"
  if [ -n "$design_line" ] && ! printf '%s' "$design_line" | grep -qE '<[^>]*>'; then
    printf 'G1-DESIGN\tPASS\t设计引用已填写\n'
  elif grep -qE '^#{2,3}[[:space:]]+技术设计' "$DOC"; then
    printf 'G1-DESIGN\tPASS\t内嵌技术设计小节\n'
  else
    printf 'G1-DESIGN\tFAIL\t缺少设计文档引用或内嵌技术设计\n'
  fi
fi
