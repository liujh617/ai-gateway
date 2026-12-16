#!/usr/bin/env bash
# One-click installer for the Docker Compose deployment bundle.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
bundle_dir="$(cd "$script_dir/.." && pwd)"
install_dir="${INSTALL_DIR:-$bundle_dir/deploy}"
bind_addr="${GATEWAY_BIND_ADDR:-127.0.0.1}"
port="${GATEWAY_PORT:-8080}"
image="${GATEWAY_IMAGE:-ghcr.io/liujh617/open-ai-gateway:latest}"
tmp_env=""

usage() {
  cat <<'EOF'
Usage: scripts/install.sh [options]

Options:
  --dir DIR       Installation directory (default: ./deploy)
  --port PORT     Host port published on the bind address (default: 8080)
  --bind ADDR     Host bind address (default: 127.0.0.1; use 0.0.0.0 behind a reverse proxy)
  --image IMAGE   Container image reference (default: ghcr.io/liujh617/open-ai-gateway:latest)
  -h, --help      Show this help

Environment:
  GATEWAY_API_KEY        Gateway client key. Generated when unset on first install.
  DEEPSEEK_API_KEY       Required upstream key (prompted interactively when omitted).
  GATEWAY_REASONING_KEY  Reasoning envelope key. Generated when unset on first install.
EOF
}

fail() {
  echo "install failed: $*" >&2
  exit 1
}

cleanup() {
  if [ -n "$tmp_env" ] && [ -f "$tmp_env" ]; then
    rm -f "$tmp_env"
  fi
}
trap cleanup EXIT

while [ "$#" -gt 0 ]; do
  case "$1" in
    --dir)
      [ "$#" -ge 2 ] || fail "--dir requires a value"
      install_dir="$2"
      shift 2
      ;;
    --port)
      [ "$#" -ge 2 ] || fail "--port requires a value"
      port="$2"
      shift 2
      ;;
    --bind)
      [ "$#" -ge 2 ] || fail "--bind requires a value"
      bind_addr="$2"
      shift 2
      ;;
    --image)
      [ "$#" -ge 2 ] || fail "--image requires a value"
      image="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      fail "unknown option: $1"
      ;;
  esac
done

case "$port" in
  ''|*[!0-9]*) fail "port must be a number" ;;
esac
if [ "$port" -lt 1 ] || [ "$port" -gt 65535 ]; then
  fail "port must be between 1 and 65535"
fi
case "$bind_addr" in
  ''|*[!A-Za-z0-9.:\[\]-]*) fail "bind address contains unsupported characters" ;;
esac
case "$image" in
  ''|*[!A-Za-z0-9._/:@-]*) fail "image reference contains unsupported characters" ;;
esac

command -v docker >/dev/null 2>&1 || fail "docker is required"
if docker compose version >/dev/null 2>&1; then
  compose=(docker compose)
elif command -v docker-compose >/dev/null 2>&1; then
  compose=(docker-compose)
else
  fail "Docker Compose (docker compose or docker-compose) is required"
fi

[ -f "$bundle_dir/docker-compose.yml" ] || fail "missing $bundle_dir/docker-compose.yml"
[ -f "$bundle_dir/config.production.example.json" ] || fail "missing $bundle_dir/config.production.example.json"

mkdir -p "$install_dir/config"
chmod 700 "$install_dir"
cp "$bundle_dir/docker-compose.yml" "$install_dir/docker-compose.yml"

config_file="$install_dir/config/config.json"
if [ ! -f "$config_file" ]; then
  cp "$bundle_dir/config.production.example.json" "$config_file"
  chmod 0644 "$config_file"
fi

random_hex() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 32
  else
    head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n'
  fi
}

random_base64url() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n'
  else
    head -c 32 /dev/urandom | base64 | tr '+/' '-_' | tr -d '=\n'
  fi
}

validate_env_value() {
  local name="$1" value="$2"
  case "$value" in
    *[!A-Za-z0-9._~+/=-]*)
      fail "$name contains unsupported characters for an unquoted .env value"
      ;;
  esac
}

env_file="$install_dir/.env"
if [ -f "$env_file" ]; then
  while IFS='=' read -r env_key env_value || [ -n "$env_key" ]; do
    case "$env_key" in
      GATEWAY_BIND_ADDR) bind_addr="$env_value" ;;
      GATEWAY_PORT) port="$env_value" ;;
      GATEWAY_IMAGE) image="$env_value" ;;
    esac
  done <"$env_file"
  echo "using existing $env_file"
else
  if [ -z "${DEEPSEEK_API_KEY:-}" ]; then
    if [ -t 0 ]; then
      read -r -s -p "DEEPSEEK_API_KEY: " DEEPSEEK_API_KEY
      echo
    else
      fail "DEEPSEEK_API_KEY is required (export it or run interactively)"
    fi
  fi
  [ -n "${DEEPSEEK_API_KEY:-}" ] || fail "DEEPSEEK_API_KEY must not be empty"
  validate_env_value "DEEPSEEK_API_KEY" "$DEEPSEEK_API_KEY"

  if [ -z "${GATEWAY_API_KEY:-}" ]; then
    GATEWAY_API_KEY="$(random_hex)"
    echo "generated GATEWAY_API_KEY in $env_file"
  fi
  validate_env_value "GATEWAY_API_KEY" "$GATEWAY_API_KEY"
  case "${GATEWAY_API_KEY,,}" in
    test-gateway-key|local-dev-gateway-key|trae-local-gateway-key|changeme)
      fail "GATEWAY_API_KEY must not be a documented placeholder value"
      ;;
  esac

  if [ -z "${GATEWAY_REASONING_KEY:-}" ]; then
    GATEWAY_REASONING_KEY="$(random_base64url)"
    echo "generated GATEWAY_REASONING_KEY in $env_file"
  fi
  validate_env_value "GATEWAY_REASONING_KEY" "$GATEWAY_REASONING_KEY"

  tmp_env="$(mktemp "$install_dir/.env.XXXXXX")"
  chmod 600 "$tmp_env"
  {
    echo "# Generated by scripts/install.sh. Keep this file secret."
    echo "GATEWAY_API_KEY=$GATEWAY_API_KEY"
    echo "DEEPSEEK_API_KEY=$DEEPSEEK_API_KEY"
    echo "GATEWAY_REASONING_KEY=$GATEWAY_REASONING_KEY"
    echo "GATEWAY_IMAGE=$image"
    echo "GATEWAY_BIND_ADDR=$bind_addr"
    echo "GATEWAY_PORT=$port"
  } >"$tmp_env"
  mv "$tmp_env" "$env_file"
  tmp_env=""
fi

cd "$install_dir"
"${compose[@]}" up -d

status="starting"
deadline=$((SECONDS + 90))
while [ "$SECONDS" -lt "$deadline" ]; do
  container_id="$("${compose[@]}" ps -q gateway 2>/dev/null || true)"
  if [ -n "$container_id" ]; then
    status="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$container_id" 2>/dev/null || echo unknown)"
  fi
  case "$status" in
    healthy)
      break
      ;;
    unhealthy|exited|dead)
      echo "gateway container is $status" >&2
      "${compose[@]}" logs --tail=100 gateway >&2 || true
      exit 1
      ;;
  esac
  sleep 2
done

if [ "$status" != "healthy" ]; then
  echo "timed out waiting for gateway container health (last status: $status)" >&2
  "${compose[@]}" logs --tail=100 gateway >&2 || true
  exit 1
fi

probe_host="$bind_addr"
case "$probe_host" in
  ''|0.0.0.0|::) probe_host="127.0.0.1" ;;
esac
case "$probe_host" in
  *:*) probe_host="[$probe_host]" ;;
esac
health_url="http://${probe_host}:${port}/healthz"
if command -v curl >/dev/null 2>&1; then
  curl --noproxy '*' -fsS "$health_url" >/dev/null || fail "health probe failed: $health_url"
elif command -v wget >/dev/null 2>&1; then
  wget -q -O /dev/null "$health_url" || fail "health probe failed: $health_url"
fi

echo "open-ai-gateway is healthy at http://${probe_host}:${port}"
echo "install dir: $install_dir"
echo "secrets: $install_dir/.env (mode 600; read it to get GATEWAY_API_KEY)"
echo "config: $config_file"
echo "logs: (cd $install_dir && ${compose[*]} logs -f gateway)"
