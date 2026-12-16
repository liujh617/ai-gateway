# syntax=docker/dockerfile:1

FROM golang:1.26-bookworm AS build

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN mkdir -p /out/app/audit /out/data && \
  CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
  -ldflags="-s -w -X open-ai-gateway/internal/version.Version=${VERSION} -X open-ai-gateway/internal/version.Commit=${COMMIT} -X open-ai-gateway/internal/version.BuildTime=${BUILD_TIME}" \
  -o /out/app/open-ai-gateway ./cmd/gateway

FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app
COPY --from=build --chown=nonroot:nonroot /out/app /app
COPY --from=build --chown=nonroot:nonroot /out/data /data

EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 CMD ["/app/open-ai-gateway", "healthcheck"]

ENTRYPOINT ["/app/open-ai-gateway"]
