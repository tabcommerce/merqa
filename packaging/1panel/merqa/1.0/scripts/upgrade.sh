#!/bin/bash
set -eu
docker compose stop merqa
docker compose up -d --wait postgres
docker compose run --rm maintenance migrate up
docker compose run --rm maintenance migrate roles
