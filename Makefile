GO ?= go
GATEWAY_ADDR ?= 127.0.0.1:8080
GATEWAY_API_KEY ?= test-gateway-key
IMAGE ?= open-ai-gateway:local
DIST ?= dist
VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -X open-ai-gateway/internal/version.Version=$(VERSION) -X open-ai-gateway/internal/version.Commit=$(COMMIT) -X open-ai-gateway/internal/version.BuildTime=$(BUILD_TIME)

.PHONY: fmt fmt-check gate gates check-line-endings test-line-endings test race vet verify build run check-config check-config-examples smoke smoke-responses smoke-responses-tools smoke-responses-state smoke-rate-limit smoke-azure smoke-deepseek smoke-deepseek-skip release-check release-artifacts docker-build docker-smoke docker-run

check-line-endings:
	bash scripts/check-line-endings.sh

test-line-endings:
	bash scripts/check-line-endings-test.sh

fmt:
	$(GO)fmt -w cmd internal

fmt-check:
	@out="$$(gofmt -l cmd internal)"; if [ -n "$$out" ]; then echo "unformatted files:"; echo "$$out"; exit 1; fi
	@echo "gofmt: ok"

# 质量门禁：make gate GATE=G1|G2|G3|G4 TASK=<id> [VERSION=<v>]
gate:
	@if [ -z "$(GATE)" ] || [ -z "$(TASK)" ]; then echo "usage: make gate GATE=G1|G2|G3|G4 TASK=<id> [VERSION=<v>]"; exit 2; fi
	@bash scripts/gates/gate.sh $(GATE) $(TASK) $(VERSION)

# 轻量门禁检查（不跑测试）
gates:
	@bash scripts/gates/check-fmt.sh
	@bash scripts/gates/check-secret.sh
	@bash scripts/gates/check-caps.sh

test:
	$(GO) test ./...

race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

verify: check-line-endings test-line-endings fmt test race vet

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/open-ai-gateway ./cmd/gateway

run:
	GATEWAY_ADDR=$(GATEWAY_ADDR) GATEWAY_API_KEY=$(GATEWAY_API_KEY) $(GO) run ./cmd/gateway

check-config:
	GATEWAY_CHECK_CONFIG=1 $(GO) run ./cmd/gateway

check-config-examples:
	bash scripts/check-config-examples.sh

SMOKE_BIN ?= $(CURDIR)/bin/open-ai-gateway

smoke: build
	GATEWAY_BIN="$(SMOKE_BIN)" bash scripts/smoke-fake.sh

smoke-responses: build
	GATEWAY_BIN="$(SMOKE_BIN)" bash scripts/smoke-responses.sh

smoke-responses-tools: build
	GATEWAY_BIN="$(SMOKE_BIN)" bash scripts/smoke-responses-tools.sh

smoke-responses-state: build
	GATEWAY_BIN="$(SMOKE_BIN)" bash scripts/smoke-responses-state.sh

smoke-rate-limit: build
	GATEWAY_BIN="$(SMOKE_BIN)" bash scripts/smoke-rate-limit.sh

smoke-azure: build
	GATEWAY_BIN="$(SMOKE_BIN)" bash scripts/smoke-azure.sh

smoke-deepseek: build
	GATEWAY_BIN="$(SMOKE_BIN)" bash scripts/smoke-deepseek.sh

smoke-deepseek-skip:
	DEEPSEEK_API_KEY= bash scripts/smoke-deepseek.sh

release-check: verify check-config check-config-examples build smoke smoke-responses smoke-responses-tools smoke-responses-state smoke-rate-limit smoke-azure smoke-deepseek

release-artifacts:
	VERSION="$(VERSION)" COMMIT="$(COMMIT)" BUILD_TIME="$(BUILD_TIME)" DIST="$(DIST)" bash scripts/package-release.sh

docker-build:
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_TIME=$(BUILD_TIME) -t $(IMAGE) .

docker-smoke: docker-build
	IMAGE="$(IMAGE)" bash scripts/smoke-container.sh

docker-run:
	docker run --rm -p 8080:8080 -e GATEWAY_ADDR=0.0.0.0:8080 $(IMAGE)
