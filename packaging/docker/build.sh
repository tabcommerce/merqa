#!/bin/sh
set -eu
if [ "$#" -gt 2 ]; then
  echo "usage: $0 [image-tag [id=base64-public-key,...]]" >&2
  exit 2
fi
cd "$(dirname "$0")/../.."
context=$(mktemp -d)
trap 'rm -rf "$context"' EXIT
# Build from the index. Stage only the verified assets for the image platform.
git checkout-index -a --prefix="$context/"
platform=${DOCKER_DEFAULT_PLATFORM:-$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}')}
case "$platform" in linux/amd64|linux/arm64) ;; *) echo "Unsupported platform $platform" >&2; exit 2;; esac
node "$context/packaging/stage-components.mjs" "linux-${platform#linux/}" "$context/components"
if [ -n "${MERQA_UPDATE_PUBLIC_KEY:-}" ]; then
  version=${MERQA_VERSION:?Set the installed release version}
  case "$version" in *[!0-9a-zA-Z.-]*) exit 2 ;; esac
  openssl pkey -pubin -in "$MERQA_UPDATE_PUBLIC_KEY" -pubout -out "$context/packaging/compose/update-public.pub"
  printf '%s\n' "$version" > "$context/packaging/compose/update-version"
fi
directory_keys=${2-${MERQA_DIRECTORY_KEYS-$(cat "$context/packaging/native/directory-keys.pub")}}
docker build --platform "$platform" -f "$context/packaging/docker/Dockerfile" -t "${1:-merqa:local}" \
  --build-arg "MERQA_DIRECTORY_KEYS=$directory_keys" "$context"
