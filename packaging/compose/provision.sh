#!/bin/sh
# Shared by the standalone installer and the 1Panel hook. Only an unfinished
# first install may pass --sample or --base. An upgrade never seeds a catalog.
set -eu
docker compose up -d --wait postgres
docker compose run --rm -T --no-deps --entrypoint sh maintenance -ec '
  merqa-server migrate up
  merqa-server migrate roles
'
current=$(docker compose exec -T postgres psql -XAt -U postgres -d merqa -c 'SELECT store_id FROM public.store_identity')
docker compose run --rm -T --no-deps -e EXISTING_ID="$current" --entrypoint sh maintenance -ec '
  if [ -z "$EXISTING_ID" ]; then
    merqa-server store init --id "$MERQA_STORE_ID"
  elif [ "$EXISTING_ID" != "$MERQA_STORE_ID" ]; then
    echo "Store identity mismatch" >&2
    exit 1
  fi
  exec merqa-server store init --primary-domain "$SHOP_HOST" "$@"
' provision "$@"
