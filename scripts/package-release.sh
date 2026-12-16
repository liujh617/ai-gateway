#!/usr/bin/env bash
# Build Linux release archives and the Docker Compose deployment bundle.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

version="${VERSION:-}"
version="${version#v}"
if [ -z "$version" ]; then
  echo "VERSION is required" >&2
  exit 1
fi
case "$version" in
  *[!A-Za-z0-9._-]*) echo "VERSION contains unsupported characters" >&2; exit 1 ;;
esac

commit="${COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo unknown)}"
build_time="${BUILD_TIME:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
dist="${DIST:-$root/dist}"
case "$dist" in
  /*) ;;
  *) dist="$root/$dist" ;;
esac

mkdir -p "$dist"
rm -f "$dist"/open-ai-gateway_*.tar.gz "$dist"/open-ai-gateway-deploy_*.tar.gz "$dist/SHA256SUMS"
stage="$(mktemp -d "${TMPDIR:-/tmp}/open-ai-gateway-release.XXXXXX")"
cleanup() {
  rm -rf "$stage"
}
trap cleanup EXIT

ldflags="-s -w -X open-ai-gateway/internal/version.Version=${version} -X open-ai-gateway/internal/version.Commit=${commit} -X open-ai-gateway/internal/version.BuildTime=${build_time}"

for arch in amd64 arm64; do
  bin_stage="$stage/binary-${arch}"
  mkdir -p "$bin_stage/docs"
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "$ldflags" -o "$bin_stage/open-ai-gateway" ./cmd/gateway
  cp config.production.example.json README.md CHANGELOG.md LICENSE "$bin_stage/"
  cp docs/deployment.md docs/release.md "$bin_stage/docs/"
  tar -czf "$dist/open-ai-gateway_${version}_linux_${arch}.tar.gz" -C "$bin_stage" .
done

deploy_stage="$stage/deploy"
mkdir -p "$deploy_stage/scripts" "$deploy_stage/docs"
cp docker-compose.yml config.production.example.json .env.example README.md LICENSE "$deploy_stage/"
cp scripts/install.sh "$deploy_stage/scripts/install.sh"
chmod 0755 "$deploy_stage/scripts/install.sh"
cp docs/deployment.md docs/release.md "$deploy_stage/docs/"
tar -czf "$dist/open-ai-gateway-deploy_${version}.tar.gz" -C "$deploy_stage" .

for archive in "$dist"/*.tar.gz; do
  if tar -tzf "$archive" | grep -Eq '(^|/)\.env$|(^|/)config\.json$'; then
    echo "refusing to publish archive containing local secrets/config: $archive" >&2
    exit 1
  fi
done

(
  cd "$dist"
  sha256sum ./*.tar.gz > SHA256SUMS
)

ls -1 "$dist"
