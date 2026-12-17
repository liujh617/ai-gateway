# Changelog

All notable changes to this project are documented here.

## Unreleased

## 0.4.1 - 2026-12-17

### Fixed

- Dashboard API requests now carry the gateway API key as a Bearer token after an in-page login check, with logout and expired-token handling.
- Saving a Provider from the Dashboard now persists `default_model` and model-list entries into the gateway model mapping instead of leaving the provider without models.

## 0.4.0 - 2026-12-16

### Added

- Added a Codex Responses-to-DeepSeek reasoning bridge with stateless encrypted reasoning items, streaming tool loops, route pinning, and cross-instance replay.
- Added normalized conversation IR and extensible provider dialect registry; DeepSeek is the first verified reasoning dialect.
- Added configurable AES-256-GCM reasoning envelope keys with active/previous-key rotation and startup capability preflight.
- Added one-click release automation: pushing a `v*` tag runs verification, container smoke, builds linux/amd64 and linux/arm64 binaries plus a Docker Compose deployment bundle with SHA256SUMS, publishes a GitHub Release, and pushes multi-arch images to GHCR.
- Added one-click Docker Compose installation via `scripts/install.sh`, `docker-compose.yml`, `.env.example`, and `config.production.example.json`; gateway/reasoning keys are generated when omitted and written to a mode-600 `.env`.
- Added container `HEALTHCHECK` backed by the new `open-ai-gateway healthcheck` subcommand.

### Changed

- Responses streaming now completes with `data: [DONE]` and never exposes raw DeepSeek reasoning as visible text or audit event bodies.
- DeepSeek smoke always runs deterministic offline reasoning/tool-loop coverage; live upstream coverage remains optional when `DEEPSEEK_API_KEY` is set.
- Non-loopback listens now reject documented placeholder gateway keys (`test-gateway-key`, `local-dev-gateway-key`, etc.), preventing example configurations from exposing known credentials.
- Docker image builds now support `TARGETOS`/`TARGETARCH` for multi-arch builds and create writable `/app/audit` and `/data` directories owned by the non-root user.

## 0.3.0 - 2026-07-26

### Added

- **Realtime API v0.2.x**: WebSocket-based real-time communication with full-duplex relay, browser token auth (`POST /v1/realtime/tokens`), connection quotas, and Protocol Observer for session-level audit and metrics.
- **Anthropic Provider**: Native `anthropic` provider type with OpenAI Chat Completions ↔ Anthropic Messages API format conversion layer, including request/response/streaming/tool-use conversion. Supports `x-api-key` auth and `anthropic-version` headers.
- **WebSocket proxy package** (`internal/wsproxy`): Generic WebSocket relay with message size limits, max duration, connection limiter, and per-client quota tracking.

### Changed

- Added `realtime` capability to model config and routing.
- Added `anthropic` to provider type enum in config schema.
- Exported `middleware.ExtractClientFromHeader` for manual auth in non-standard handlers.

## 0.1.9 - 2026-07-25

### Added

- Added `POST /v1/fine_tuning/jobs` and 5 related endpoints for create, list, retrieve, events, cancel, and checkpoints.
- Added Responses API `conversation` field support with automatic dialog history building and conversation tracking in response store.

## 0.1.8 - 2026-07-25

### Added

- Added `POST /v1/audio/transcriptions`, `POST /v1/audio/translations`, and `POST /v1/audio/speech` endpoints with multipart form-data support for transcriptions/translations and JSON request for speech.
- Added `POST /v1/batches`, `GET /v1/batches`, `GET /v1/batches/{id}`, and `POST /v1/batches/{id}/cancel` endpoints.
- Added `POST /v1/files` (multipart upload), `GET /v1/files` (list), `GET /v1/files/{id}` (retrieve), `DELETE /v1/files/{id}`, and `GET /v1/files/{id}/content` (download) endpoints.
- Added `audit-inspect` subcommand for reading JSONL audit files.
- Added audit JSONL file rotation support via `MaxFileBytes` config.

### Changed

- Extracted `doJSONRequest` helper to eliminate 172 lines of duplicate provider method code.
- Extracted generic `executeWithFallback` and `executeStreamingFallback` helpers to eliminate 324 lines of duplicate fallback loop code across 6 handler files.
- Unified unknown field handling across all request types (all now silently pass through via Extra).
- Unified early error auditing in images.go, moderations.go, and audio.go to use `writeAuditedError` consistently.
- Deduplicated `validJSONValue`/`validJSONString` across packages.
- Wrapped UnmarshalJSON errors with type context for better debuggability.
- Fixed streaming response store failure to record audit error events instead of silently losing data.
- Fixed missing `PreviousResponseID` in streaming path audit events.

### Fixed

- Fixed inconsistent indentation of store error audit events in streamResponse.

## 0.1.7 - 2026-07-23

### Added

- Added `POST /v1/images/generations` endpoint with JSON request/response, reusing existing model router, provider fallback, circuit breaker, and metrics infrastructure.
- Added `POST /v1/moderations` endpoint with JSON request/response.

## 0.1.6 - 2026-07-21

### Added

- Populated `duration_ms` in audit events (response, stream_done, error) by capturing request start time in the RequestID middleware and computing elapsed milliseconds in `auditBaseEvent`.

### Fixed

- Fixed completions streaming `[DONE]` sentinel being JSON-encoded with quotes (`data: "[DONE]"`) instead of the OpenAI-compatible plain form (`data: [DONE]`).
- Fixed `countingCompletionProvider` test helper field/method name conflict (`calls` field vs `calls()` method) that prevented compilation.
- Fixed completions 503 tests that incorrectly expected 200 from always-failing providers before the circuit breaker opened.
- Added missing `CreateCompletion`/`StreamCompletion` stubs to `responseFunctionStateProvider` and `functionStreamProvider` test mocks.

## 0.1.5 - 2026-07-20

### Added

- Added `POST /v1/completions` endpoint with JSON and SSE streaming support, using existing model router, provider fallback, circuit breaker, and metrics infrastructure.

## 0.1.4 - 2026-07-16

### Added

- Added authenticated retrieval of completed, locally stored Responses through `GET` and `HEAD /v1/responses/{response_id}` with client isolation and normalized observability paths.
- Added authenticated single-model metadata retrieval through `GET` and `HEAD /v1/models/{model}`, including client allowlist enforcement and normalized observability paths.
- Added authenticated deletion of locally stored Responses through `DELETE /v1/responses/{response_id}`, with client isolation, non-cascading semantics, and correct store accounting.

### Changed

- Reduced `/v1/responses` in-memory state store lock hold time by cloning stored transcripts after releasing the store mutex.
- Reduced provider-health hot-path lock contention by using a read lock for non-mutating health checks.

## 0.1.3 - 2026-07-13

### Added

- Stateless text-only `/v1/responses` compatibility with string/message inputs, `instructions`, non-streaming output Items, and typed SSE text streaming.
- Credential-free Responses API smoke coverage included in release checks.
- Responses function tools with strict schemas, common tool choices, parallel calls, stateless function outputs, and typed arguments streaming.
- In-memory Responses `previous_response_id` continuation with bounded TTL/LRU storage, client/model isolation, completed-stream persistence, safe metrics, and offline smoke coverage.

## 0.1.2 - 2026-07-12

### Added

- Credential-free local Azure OpenAI smoke coverage for chat completions, streaming chat completions, and embeddings, included in release checks.
- Repository-enforced LF line endings and automated LF/CRLF checks for shell scripts.

### Fixed

- Stabilized stream read timeout race coverage by replacing timing-dependent duplicate tests with deterministic shared HTTP stream tests.

## 0.1.1 - 2026-07-11

### Added

- Azure OpenAI provider with deployment endpoints for chat completions, streaming chat completions, and embeddings.
- Azure OpenAI example configuration and JSON Schema support.

### Changed

- Extracted shared provider HTTP response, error, timeout, and SSE parsing helpers.

## 0.1.0 - 2026-07-11

### Added

- OpenAI-compatible `/v1/chat/completions` with streaming support.
- OpenAI-compatible `/v1/embeddings`.
- Static model routing with model capability constraints.
- OpenAI-compatible upstream provider.
- Fake provider for local development and tests.
- Bearer token authentication.
- Request timeouts, stream timeouts, rate limiting, structured logs, metrics, readiness, health, and version endpoints.
- JSON configuration, configuration self-check, JSON Schema, local verification scripts, CI workflows, Dockerfile, and deployment docs.
