#!/bin/sh
set -eu
umask 077

fail() { echo "$*" >&2; exit 1; }
setting() { sed -n "s/^$1=//p" .env | tail -1; }
host() {
  case "$1" in ''|*[!a-z0-9.-]*|.*|*.|*..*|-*|*-) fail "Expected a DNS name, got $1";; esac
  case "$1" in *.*) ;; *) fail "Use a fully qualified domain";; esac
}
install_merqa() {
  domain= admin= proxy=no seed=--sample
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --help)
        echo "Usage: install.sh [domain] [--admin admin.domain] [--proxy] [--empty]"
        echo "Installer source: ${MERQA_DOWNLOAD_BASE:-https://downloads.merqa.app/compose}/install.sh"
        return ;;
      --empty) seed=--base ;;
      --proxy) proxy=yes ;;
      --admin) shift; admin=${1:?missing Admin domain}; host "$admin" ;;
      *) [ -z "$domain" ] || fail "Usage: install.sh [domain] [--admin admin.domain] [--proxy] [--empty]"
         domain=$1; host "$domain" ;;
    esac
    shift
  done
  if [ -z "$domain" ] && { [ -n "$admin" ] || [ "$proxy" = yes ]; }; then fail "Specify the shop domain"; fi
  if [ ! -e .env ] && [ -f compose.yaml ]; then
    fail "Existing Compose directory without .env. Restore its keys first or use a clean directory."
  fi
  if [ -e .env ]; then
    [ -n "$(setting MERQA_STORE_ID)" ] || fail "Use an empty directory or an existing Merqa installation"
  fi
  image=${MERQA_IMAGE:-}
  if [ -z "$image" ] && [ -f .env ]; then image=$(setting MERQA_IMAGE); fi
  image=${image:-ghcr.io/tabcommerce/merqa-app:latest}
  case "$image" in *[!A-Za-z0-9./_:@-]*|-*) fail "Invalid image";; esac
  docker compose version >/dev/null
  tmp=$(mktemp -d .merqa.XXXXXXXX)
  container=
  trap 'if [ -n "$container" ]; then docker rm -v "$container" >/dev/null; fi; rm -rf "$tmp"' EXIT
  container=$(docker create "$image")
  docker cp "$container:/opt/merqa/compose/." "$tmp/"
  for file in LICENSE LICENSE-BINARIES THIRD_PARTY_NOTICES.md components.json; do
    docker cp "$container:/opt/merqa/$file" "$tmp/$file"
    mv "$tmp/$file" "$file"
  done
  docker rm -v "$container" >/dev/null
  container=
  if [ ! -e .env ]; then
    docker run --rm "$image" store keys >"$tmp/env"
    echo "MERQA_FIRST_INIT=$seed" >>"$tmp/env"
    mv "$tmp/env" .env
  fi
  old=$(setting SHOP_HOST)
  if [ "$proxy" = yes ]; then
    case "$(setting COMPOSE_FILE)" in
      *caddy.yaml*) docker compose rm -sf caddy ;;
    esac
  fi
  # Regenerate an existing installation when upgrading from the two-site layout.
  if [ -z "$domain" ] && [ -n "$old" ] && [ -z "$(setting PUBLIC_PREVIEW_PORT)" ]; then
    if [ "$(setting PUBLIC_SCHEME)" = http ]; then
      SHOP_PORT=$(setting SHOP_PORT)
      old=
    else
      domain=$old
      admin=$(setting ADMIN_HOST)
      case "$(setting COMPOSE_FILE)" in *caddy.yaml*) proxy=no ;; *) proxy=yes ;; esac
    fi
  fi
  if [ -n "$domain" ] || [ -z "$old" ]; then
    preview=9443
    files=compose.yaml
    scheme=https
    if [ -z "$domain" ]; then
      domain=localhost
      admin=127.0.0.1
      scheme=http
    fi
    admin=${admin:-$domain}
    authority=$domain
    origin=$scheme://$admin
    listen=
    if [ "$scheme" = http ]; then
      preview=${PREVIEW_PORT:-8788}
      [ "$preview" != "${SHOP_PORT:-8787}" ] || fail "Choose separate SHOP_PORT and PREVIEW_PORT"
      PREVIEW_PORT=$preview
      authority=localhost:${SHOP_PORT:-8787}
      origin=$origin:${SHOP_PORT:-8787}
    elif [ "$proxy" = no ]; then
      files=$files:caddy.yaml
    fi
    upstream=8080
    if [ "$admin" = "$domain" ]; then
      origin=$origin:8443
      listen=:8443
      upstream=8443
      if [ "$proxy" = yes ]; then files=$files:port.yaml; else files=$files:caddy-port.yaml; fi
    fi
    if [ "$scheme" = https ] && [ "$proxy" = no ]; then
      tls=
      if [ "${CADDY_INTERNAL:-}" = 1 ]; then tls="tls internal"; fi
      printf '%s {\n  %s\n  reverse_proxy merqa:8080\n}\n%s {\n  %s\n  reverse_proxy merqa:%s\n}\n' "$domain" "$tls" "$origin" "$tls" "$upstream" >"$tmp/Caddyfile"
      printf 'https://%s:9443 {\n  %s\n  reverse_proxy merqa:9080\n}\n' "$domain" "$tls" >>"$tmp/Caddyfile"
      chmod 644 "$tmp/Caddyfile"
      mv "$tmp/Caddyfile" Caddyfile
    fi
    sed -E '/^(SHOP_HOST|ADMIN_HOST|ADMIN_ORIGIN|ADMIN_LISTEN_ADDR|COMPOSE_FILE|PUBLIC_SCHEME|SHOP_AUTHORITY|PREVIEW_PORT|PUBLIC_PREVIEW_PORT|SHOP_PORT)=/d' .env >"$tmp/env"
    cat >>"$tmp/env" <<SETTINGS
SHOP_HOST=$domain
ADMIN_HOST=$admin
ADMIN_ORIGIN=$origin
ADMIN_LISTEN_ADDR=$listen
PUBLIC_SCHEME=$scheme
SHOP_AUTHORITY=$authority
PUBLIC_PREVIEW_PORT=$preview
PREVIEW_PORT=${PREVIEW_PORT:-9080}
COMPOSE_FILE=$files
SETTINGS
    if [ "$scheme" = http ]; then echo "SHOP_PORT=${SHOP_PORT:-8787}" >>"$tmp/env"; fi
    mv "$tmp/env" .env
  fi
  sed '/^MERQA_IMAGE=/d' .env >"$tmp/env"
  echo "MERQA_IMAGE=$image" >>"$tmp/env"
  mv "$tmp/env" .env
  for f in compose.yaml roles.sql port.yaml provision.sh caddy.yaml caddy-port.yaml smoke.sh install.sh; do
    mv "$tmp/$f" "$f"
  done
  chmod 644 roles.sql
  if [ -f "$tmp/update-public.pub" ] && [ "$(id -u)" = 0 ] && [ -d /run/systemd/system ] && command -v python3 >/dev/null && command -v openssl >/dev/null && command -v curl >/dev/null; then
    for f in updates.py update_compose.py updates.yaml update-public.pub update-version; do
      mv "$tmp/$f" "$f"
    done
    if ! python3 -I update_compose.py enable; then
      echo "Could not enable Admin updates. Check the installation directory and systemd." >&2
      # Never start a store with a half-configured maintenance bridge.
      if grep -q '^COMPOSE_FILE=.*updates.yaml' .env; then exit 1; fi
    fi
  fi
  first=$(setting MERQA_FIRST_INIT)
  case "$first" in
    --base|--sample) sh provision.sh "$first"
      sed '/^MERQA_FIRST_INIT=/d' .env >"$tmp/env"; mv "$tmp/env" .env ;;
    '') sh provision.sh ;;
    *) fail "Invalid first installation mode" ;;
  esac
  case "$(setting COMPOSE_FILE)" in
    *caddy.yaml*) docker compose up -d --wait merqa caddy ;;
    *) docker compose up -d --wait merqa ;;
  esac
  scheme=$(setting PUBLIC_SCHEME)
  authority=$(setting SHOP_AUTHORITY)
  # The fragment opens a password-protected shop without typing. It stays in the browser.
  access=$(docker compose exec -T postgres psql -XAt -U postgres -d merqa -c "SELECT 'password#password=' ||
    CASE WHEN password ~ '^[A-Za-z0-9._~-]+\$' THEN password
    ELSE regexp_replace(encode(convert_to(password, 'UTF8'), 'hex'), '(..)', '%\1', 'g') END
    FROM stores WHERE password_enabled")
  printf '\nShop    %s://%s/%s\n' "${scheme:-https}" "${authority:-$(setting SHOP_HOST)}" "$access"
  owner=$(docker compose exec -T postgres psql -XAt -U postgres -d merqa -c 'SELECT EXISTS(SELECT FROM users)')
  if [ "$owner" = f ]; then
    printf 'Admin   %s/sign-up#token=%s\n' "$(setting ADMIN_ORIGIN)" "$(setting ADMIN_SETUP_TOKEN)"
  else
    printf 'Admin   %s/\n' "$(setting ADMIN_ORIGIN)"
  fi
  echo 'Keep a secure copy of .env and its keys off this machine.'
}
install_merqa "$@"
