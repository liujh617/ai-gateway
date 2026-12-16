#!/usr/bin/env bash
set -euo pipefail

GATEWAY_REASONING_KEY=BQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQU \
  go test ./internal/config -run 'TestExampleConfigsLoad|TestLoadConfig'

GATEWAY_CONFIG=config.local.example.json GATEWAY_CHECK_CONFIG=1 go run ./cmd/gateway >/dev/null
GATEWAY_REASONING_KEY=BQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQU \
  GATEWAY_CONFIG=config.deepseek.example.json GATEWAY_CHECK_CONFIG=1 go run ./cmd/gateway >/dev/null
GATEWAY_API_KEY=config-example-gateway-key-0123456789 \
  DEEPSEEK_API_KEY=config-example-upstream-key \
  GATEWAY_REASONING_KEY=BQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQU \
  GATEWAY_CONFIG=config.production.example.json GATEWAY_CHECK_CONFIG=1 go run ./cmd/gateway >/dev/null

echo "config-examples-ok"
