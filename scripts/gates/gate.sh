#!/usr/bin/env bash
# 质量门禁调度器。
# 用法: gate.sh <G1|G2|G3|G4> <task-id> [version]
# 输出: 统一字段行 + 写入 tasks/_state/<task>-<gate>.md
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT" || exit 2

STATE_DIR="tasks/_state"
GATE="${1:-}"
TASK="${2:-}"
VERSION_ARG="${3:-dev}"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
FAILED=0
REPORT=""

usage() {
  echo "usage: gate.sh <G1|G2|G3|G4> <task-id> [version]" >&2
  exit 2
}

if [ -z "$GATE" ] || [ -z "$TASK" ]; then
  usage
fi

case "$GATE" in
  G1|G2|G3|G4) ;;
  *) usage ;;
esac

if ! printf '%s' "$TASK" | grep -qE '^[A-Za-z0-9_-]+$'; then
  echo "invalid task id: $TASK" >&2
  exit 2
fi

mkdir -p "$STATE_DIR"
REPORT="$STATE_DIR/${TASK}-${GATE}.md"
if [ ! -f "$REPORT" ]; then
  {
    echo "# ${GATE} 门禁记录 - 任务 ${TASK}"
    echo
    echo "由 scripts/gates/gate.sh 生成，勿手工编辑。"
    echo
    echo '```text'
  } >"$REPORT"
fi

TASK_DOC="$(ls tasks/"${TASK}"-*.md tasks/"${TASK}".md 2>/dev/null | head -n 1)"

record() {
  local item="$1" status="$2" detail="${3:-}" code="${4:-0}"
  detail="${detail//$'\n'/ | }"
  detail="${detail//\"/\'}"
  printf 'task=%s gate=%s item=%s status=%s detail="%s" exit=%s time=%s commit=%s\n' \
    "$TASK" "$GATE" "$item" "$status" "$detail" "$code" "$NOW" "$COMMIT" | tee -a "$REPORT"
  case "$status" in
    FAIL|NOT_RUN) FAILED=1 ;;
  esac
}

# 运行单条命令并记录结果。
run_item() {
  local item="$1"
  shift
  local out code
  out="$("$@" 2>&1)"
  code=$?
  if [ "$code" -eq 0 ]; then
    record "$item" PASS "$*" 0
  else
    record "$item" FAIL "$* -> $(printf '%s' "$out" | tail -n 8)" "$code"
  fi
}

# 运行检查脚本，脚本按 "ID<TAB>STATUS<TAB>DETAIL" 输出逐项结果。
run_checks() {
  local script="$1"
  shift
  local out code id status detail parsed=0
  if [ ! -f "$script" ]; then
    record "CHECKS" FAIL "missing $script" 2
    return
  fi
  out="$(bash "$script" "$TASK" 2>&1)"
  code=$?
  while IFS=$'\t' read -r id status detail; do
    [ -z "${id:-}" ] && continue
    case "${status:-}" in
      PASS|FAIL|NOT_RUN|NOT_APPLICABLE) ;;
      *) continue ;;
    esac
    parsed=1
    record "$id" "$status" "${detail:-}" "$code"
  done < <(printf '%s\n' "$out")
  if [ "$parsed" -eq 0 ]; then
    record "CHECKS" FAIL "$script produced no result: $(printf '%s' "$out" | tail -n 5)" "$code"
  fi
}

all_changed_paths() {
  {
    git -c core.quotepath=false diff --name-only HEAD 2>/dev/null
    git -c core.quotepath=false ls-files --others --exclude-standard
  } | sed '/^$/d' | sort -u
}

run_g1() {
  run_checks scripts/gates/check-task-docs.sh
  local baseline="$STATE_DIR/${TASK}-baseline.txt"
  if [ -f "$baseline" ]; then
    record G1-BASELINE PASS "baseline exists ($(wc -l <"$baseline" | tr -d ' ') files)" 0
  else
    # 必须与 check-scope.sh 的比对口径一致：逐文件，不能用 git status 折叠目录
    all_changed_paths >"$baseline"
    record G1-BASELINE PASS "baseline captured ($(wc -l <"$baseline" | tr -d ' ') files)" 0
  fi
  if [ -z "$TASK_DOC" ]; then
    record G1-HUMAN FAIL "task doc not found for ${TASK}" 2
  else
    local human
    human="$(grep -E '^人工确认：' "$TASK_DOC" | head -n 1 | sed 's/^人工确认：//' | tr -d '[:space:]')"
    if [ -n "$human" ]; then
      record G1-HUMAN PASS "人工确认=${human}" 0
    else
      record G1-HUMAN FAIL "人工确认 字段为空，需真实用户填写" 0
    fi
  fi
}

run_g2() {
  run_checks scripts/gates/check-fmt.sh
  run_item G2-VET go vet ./...
  run_checks scripts/gates/check-secret.sh
  run_checks scripts/gates/check-scope.sh
  run_checks scripts/gates/check-caps.sh
  run_item G2-BUILD go build ./...

  if git diff --quiet HEAD -- go.mod go.sum 2>/dev/null; then
    record G2-DEPS NOT_APPLICABLE "go.mod/go.sum unchanged" 0
  else
    record G2-DEPS FAIL "go.mod/go.sum changed: 需要设计说明与人工确认" 0
  fi

  local biz tests
  biz="$(all_changed_paths | grep -E '\.go$' | grep -v '_test\.go$' || true)"
  tests="$(all_changed_paths | grep -E '_test\.go$' || true)"
  if [ -z "$biz" ]; then
    record G2-TESTS NOT_APPLICABLE "no non-test .go changes" 0
  elif [ -n "$tests" ]; then
    record G2-TESTS PASS "business and test files changed" 0
  else
    record G2-TESTS FAIL "business .go changed without test changes" 0
  fi
}

run_g3() {
  run_item G3-UNIT go test ./...
  run_item G3-RACE go test -race -count=1 ./...
  run_item G3-SMOKE make smoke

  local doc_text=""
  if [ -n "$TASK_DOC" ]; then
    doc_text="$(cat "$TASK_DOC")"
  fi

  if printf '%s' "$doc_text" | grep -qiE 'responses|/v1/responses'; then
    run_item G3-RESPONSES make smoke-responses
  else
    record G3-RESPONSES NOT_APPLICABLE "task does not touch /v1/responses" 0
  fi

  if printf '%s' "$doc_text" | grep -qiE 'sse|流式|streaming|"stream"[[:space:]]*:[[:space:]]*true'; then
    run_item G3-STREAM make smoke-responses-tools
  else
    record G3-STREAM NOT_APPLICABLE "task does not touch streaming" 0
  fi

  if command -v govulncheck >/dev/null 2>&1; then
    run_item G3-VULN govulncheck ./...
  else
    record G3-VULN NOT_RUN "govulncheck 未安装: go install golang.org/x/vuln/cmd/govulncheck@latest" 127
  fi

  if [ -n "$TASK_DOC" ]; then
    local verify
    verify="$(awk '/^## 验证记录/{flag=1;next}/^## /{flag=0}flag' "$TASK_DOC" | sed '/^[[:space:]]*$/d')"
    if [ -n "$verify" ]; then
      record G3-EVIDENCE PASS "验证记录 contains $(printf '%s\n' "$verify" | wc -l | tr -d ' ') lines" 0
    else
      record G3-EVIDENCE FAIL "验证记录 为空" 0
    fi
  else
    record G3-EVIDENCE FAIL "task doc not found" 2
  fi
}

prior_gate_ok() {
  local gate="$1" file="$STATE_DIR/${TASK}-${1}.md"
  if [ ! -f "$file" ]; then
    record "G4-PRIOR-${gate}" FAIL "missing ${gate} evidence" 2
    return
  fi
  local bad
  bad="$(grep -E 'status=(FAIL|NOT_RUN)' "$file" || true)"
  if [ -n "$bad" ]; then
    record "G4-PRIOR-${gate}" FAIL "${gate} has FAIL/NOT_RUN entries" 1
    return
  fi
  local stale
  stale="$(grep -E "commit=${COMMIT}\b" "$file" >/dev/null 2>&1 || echo stale)"
  if [ -n "$stale" ]; then
    record "G4-PRIOR-${gate}" FAIL "${gate} evidence commit != HEAD(${COMMIT})" 1
    return
  fi
  record "G4-PRIOR-${gate}" PASS "${gate} evidence fresh" 0
}

run_g4() {
  prior_gate_ok G1
  prior_gate_ok G2
  prior_gate_ok G3

  run_item G4-VERIFY make verify
  run_item G4-RELEASE-CHECK make release-check VERSION="$VERSION_ARG"
  run_item G4-BUILD make build VERSION="$VERSION_ARG"

  if command -v docker >/dev/null 2>&1; then
    run_item G4-IMAGE make docker-build VERSION="$VERSION_ARG" IMAGE="open-ai-gateway:${VERSION_ARG}"
  else
    record G4-IMAGE NOT_RUN "docker 不可用" 127
  fi

  local bin="bin/open-ai-gateway"
  if [ ! -x "$bin" ]; then
    record G4-BOOT FAIL "binary not found: $bin" 2
    record G4-VERSION FAIL "binary not found" 2
  else
    local addr="127.0.0.1:18999"
    GATEWAY_ADDR="$addr" GATEWAY_API_KEY="test-gateway-key" "$bin" >/tmp/gate-boot.log 2>&1 &
    local pid=$!
    local ok=1
    for _ in $(seq 1 40); do
      if curl -sf "http://${addr}/healthz" >/dev/null 2>&1 && curl -sf "http://${addr}/readyz" >/dev/null 2>&1; then
        ok=0
        break
      fi
      sleep 0.25
    done
    if [ "$ok" -eq 0 ]; then
      record G4-BOOT PASS "/healthz,/readyz=200" 0
      local ver
      ver="$(curl -sf "http://${addr}/version" 2>/dev/null || true)"
      if printf '%s' "$ver" | grep -q "\"version\":\"${VERSION_ARG}\""; then
        record G4-VERSION PASS "$ver" 0
      else
        record G4-VERSION FAIL "unexpected /version: $ver" 0
      fi
    else
      record G4-BOOT FAIL "service did not become healthy: $(tail -n 5 /tmp/gate-boot.log 2>/dev/null)" 1
      record G4-VERSION FAIL "service not running" 1
    fi
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi

  if [ -z "$TASK_DOC" ]; then
    record G4-ROLLBACK FAIL "task doc not found" 2
    record G4-HUMAN FAIL "task doc not found" 2
    return
  fi

  local rollback human
  rollback="$(awk '/^## 回滚方案/{flag=1;next}/^## /{flag=0}flag' "$TASK_DOC" | sed '/^[[:space:]]*$/d' | sed '/^<!--/d' | sed '/^-->/d')"
  if [ -n "$rollback" ]; then
    record G4-ROLLBACK PASS "回滚方案 present" 0
  else
    record G4-ROLLBACK FAIL "回滚方案 为空" 0
  fi

  human="$(grep -E '^发布授权：' "$TASK_DOC" | head -n 1 | sed 's/^发布授权：//' | tr -d '[:space:]')"
  if [ -n "$human" ]; then
    record G4-HUMAN PASS "发布授权=${human}" 0
  else
    record G4-HUMAN FAIL "发布授权 字段为空，需真实用户授权" 0
  fi
}

case "$GATE" in
  G1) run_g1 ;;
  G2) run_g2 ;;
  G3) run_g3 ;;
  G4) run_g4 ;;
esac

{
  echo '```'
  echo
  if [ "$FAILED" -eq 0 ]; then
    echo "结论：**PASS**"
  else
    echo "结论：**FAIL**"
  fi
} >>"$REPORT"

echo
if [ "$FAILED" -eq 0 ]; then
  echo "GATE ${GATE} PASS (task=${TASK} commit=${COMMIT})"
else
  echo "GATE ${GATE} FAIL (task=${TASK} commit=${COMMIT})"
fi
echo "report: ${REPORT}"

exit "$FAILED"
