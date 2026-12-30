#!/bin/bash
# Run from the repository root with Go, Node, GNU tar and xz.
set -euo pipefail
archiver=tar
if command -v gtar >/dev/null; then archiver=gtar; fi
version=${1:-$(node -p "require('./packaging/artifacts.lock.json').artifacts['admin-dist'].version")}
# Preserve a builder's explicit override, including an empty list for offline builds.
directory_keys=${MERQA_DIRECTORY_KEYS-$(cat packaging/native/directory-keys.pub)}
[[ $version =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ && $directory_keys != *[[:space:]]* ]]
out=${2:-dist}
mkdir -p "$out"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cp -R sample-store "$stage/"
go run -trimpath packaging/native/sample.go "$stage/sample-store"
install -m755 packaging/native/merqa "$stage/merqa"
cp packaging/native/{install.sh,setup_wizard.py,setup.html} "$stage/"
cp packaging/compose/updates.py "$stage/"
trust=
if [[ -n ${MERQA_UPDATE_PUBLIC_KEY:-} ]]; then
  openssl pkey -pubin -in "$MERQA_UPDATE_PUBLIC_KEY" -pubout -out "$stage/update-public.pem"
  trust=update-public.pem
fi
mkdir "$stage/db"
cp -R db/migrations db/roles packaging/compose/roles.sql "$stage/db/"
printf '%s\n' "$version" >"$stage/VERSION"
stamp=$(find packages/go services -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1)
for target in linux-amd64 linux-arm64 darwin-arm64; do
  components="$stage/components-$target"
  node packaging/stage-components.mjs "$target" "$components"
  GOOS=${target%-*} GOARCH=${target#*-} CGO_ENABLED=0 go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X tabcommerce.io/platform/renderworker.build=$stamp -X tabcommerce.io/platform/renderworker.release=$version -X tabcommerce.io/api/internal/modules/externalapps.directoryKeyList=$directory_keys" \
    -o "$components/merqa-server" ./services/server/cmd/merqa-server
  (cd "$components"; sha256sum merqa-server >merqa-server.sha256)
  # Formats this release can export, verify and restore at its own schema.
  printf '%s\n' '[2,3]' >"$components/archive-formats.json"
  file=merqa-$version-$target.tar.xz
  "$archiver" --owner=0 --group=0 --numeric-owner --mtime=@0 --sort=name -cf - -C "$stage" sample-store merqa install.sh setup_wizard.py setup.html updates.py ${trust:+"$trust"} db VERSION -C "$components" . | xz -T4 >"$out/$file"
  rm -rf "$components"
  (cd "$out"; sha256sum "$file" >"$file.sha256")
done
printf "%s\\n" "$version" >"$out/latest"
cp packaging/native/install.sh "$out/"
