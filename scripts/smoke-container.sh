#!/usr/bin/env bash
# Runtime smoke test for a built gateway container image.
set -euo pipefail

IMAGE="${IMAGE:-open-ai-gateway:local}"
API_KEY="${GATEWAY_SMOKE_API_KEY:-smoke-container-key-0123456789}"
container=""

cleanup() {
  if [ -n "$container" ]; then
    docker rm -f "$container" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

curl() {
  command curl --noproxy '*' "$@"
}

fail() {
  echo "smoke-container failed: $*" >&2
  exit 1
}

command -v docker >/dev/null 2>&1 || fail "docker is required"
command -v curl >/dev/null 2>&1 || fail "curl is required"
docker image inspect "$IMAGE" >/dev/null 2>&1 || fail "image not found: $IMAGE"

container="$(docker run -d \
  --name "open-ai-gateway-smoke-$$" \
  -p 127.0.0.1::8080 \
  -e GATEWAY_ADDR=0.0.0.0:8080 \
  -e GATEWAY_API_KEY="$API_KEY" \
  "$IMAGE")"

port="$(docker port "$container" 8080/tcp | head -n 1 | awk -F: '{print $NF}')"
[ -n "$port" ] || fail "unable to determine published port"
addr="127.0.0.1:$port"

ready=""
for _ in $(seq 1 45); do
  if curl -fsS "http://$addr/healthz" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
if [ -z "$ready" ]; then
  docker logs "$container" >&2 || true
  fail "gateway did not become ready"
fi

curl -fsS "http://$addr/healthz" | grep -q '"status":"ok"'
curl -fsS "http://$addr/readyz" | grep -q '"status":"ready"'
curl -fsS "http://$addr/version" | grep -q '"version"'

status=""
for _ in $(seq 1 30); do
  status="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$container")"
  [ "$status" = "healthy" ] && break
  [ "$status" = "unhealthy" ] && break
  sleep 1
done
if [ "$status" != "healthy" ]; then
  docker logs "$container" >&2 || true
  fail "container healthcheck status is $status"
fi

docker exec "$container" /app/open-ai-gateway healthcheck >/dev/null

user="$(docker inspect --format '{{.Config.User}}' "$container")"
case "$user" in
  nonroot*) ;;
  *) fail "container runs as unexpected user: $user" ;;
esac

unauthorized_status="$(curl -sS -o /dev/null -w '%{http_code}' "http://$addr/v1/models")"
[ "$unauthorized_status" = "401" ] || fail "unauthenticated /v1/models returned $unauthorized_status"

curl -fsS "http://$addr/v1/models" \
  -H "Authorization: Bearer $API_KEY" \
  | grep -q '"id":"test-model"'

curl -fsS "http://$addr/v1/chat/completions" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"test-model","messages":[{"role":"user","content":"hello"}]}' \
  | grep -q '"object":"chat.completion"'

curl -fsS -N "http://$addr/v1/chat/completions" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}' \
  | grep -q 'data: \[DONE\]'

echo "smoke-container-ok"
