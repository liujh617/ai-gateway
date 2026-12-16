#!/usr/bin/env bash
# G2-SCOPE：修改范围检查。
# 授权清单来自任务文档「## 计划修改文件」；基线来自 tasks/_state/<task>-baseline.txt。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT" || exit 2

TASK="${1:-}"
if [ -z "$TASK" ]; then
  printf 'G2-SCOPE\tFAIL\tmissing task id\n'
  exit 2
fi

STATE_DIR="tasks/_state"
BASELINE="$STATE_DIR/${TASK}-baseline.txt"
TASK_DOC="$(ls tasks/"${TASK}"-*.md tasks/"${TASK}".md 2>/dev/null | head -n 1)"

if [ -z "$TASK_DOC" ]; then
  printf 'G2-SCOPE\tFAIL\ttask doc not found for %s\n' "$TASK"
  exit 2
fi

if [ ! -f "$BASELINE" ]; then
  printf 'G2-SCOPE\tNOT_RUN\tbaseline missing, run G1 first\n'
  exit 3
fi

# 提取授权清单：取「计划修改文件」小节，去掉注释、空行与列表符号。
allowed="$(
  awk '/^## 计划修改文件/{flag=1;next}/^## /{flag=0}flag' "$TASK_DOC" |
    sed 's/<!--.*//' |
    sed 's/-->.*//' |
    sed 's/^[[:space:]]*-[[:space:]]*//' |
    sed 's/`//g' |
    sed 's/[[:space:]]*$//' |
    sed '/^$/d' |
    grep -vE '^<' || true
)"

all_changed() {
  {
    git -c core.quotepath=false diff --name-only HEAD 2>/dev/null
    git -c core.quotepath=false ls-files --others --exclude-standard
  } | sed '/^$/d' | sort -u
}

new_changes() {
  all_changed | while IFS= read -r f; do
    if ! grep -Fxq "$f" "$BASELINE"; then
      printf '%s\n' "$f"
    fi
  done
}

matches_allowed() {
  local f="$1" a
  while IFS= read -r a; do
    [ -z "$a" ] && continue
    # shellcheck disable=SC2254
    case "$f" in
      $a|$a/*) return 0 ;;
    esac
    if [ "$f" = "$a" ]; then
      return 0
    fi
  done <<<"$allowed"
  return 1
}

if [ -z "$(printf '%s' "$allowed" | sed '/^$/d')" ]; then
  printf 'G2-SCOPE\tFAIL\t计划修改文件 小节为空，无法界定范围\n'
  exit 1
fi

violations=""
vcount=0
while IFS= read -r f; do
  [ -z "$f" ] && continue
  case "$f" in
    ${STATE_DIR}/*|tasks/${TASK}-*.md|tasks/${TASK}.md) continue ;;
  esac
  if ! matches_allowed "$f"; then
    vcount=$((vcount + 1))
    if [ "$vcount" -le 15 ]; then
      violations="${violations}${f} "
    fi
  fi
done < <(new_changes)

if [ -n "$violations" ]; then
  if [ "$vcount" -gt 15 ]; then
    violations="${violations}... (+$((vcount - 15)) more)"
  fi
  printf 'G2-SCOPE\tFAIL\t%d out of scope: %s\n' "$vcount" "$violations"
  exit 1
fi

printf 'G2-SCOPE\tPASS\tall changes within authorized scope\n'
exit 0
