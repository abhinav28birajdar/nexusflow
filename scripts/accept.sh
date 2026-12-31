#!/bin/sh
# Creates a new disposable Compose project. Published loopback ports must be free.
set -eu
export COMPOSE_PROJECT_NAME="nf-check-$(date +%s)-$$"
export NF_DISPOSABLE=yes
unset NF_LAB
stack() { docker compose -f compose.yaml -f compose.full.yaml --profile full "$@"; }
trap 'stack down' EXIT
stack up --build --wait --wait-timeout 300
LAB_PASS=$(openssl rand -hex 32)
export LAB_PASS
printf '%s\n' "$LAB_PASS" | stack exec -T gateway /gateway bootstrap admin
if printf '%s\n' "$LAB_PASS" | stack exec -T gateway /gateway bootstrap admin; then exit 1; fi
stack restart gateway replica
stack up -d --wait --wait-timeout 120
make smoke integration e2e
(cd frontend && node contract.mjs --live)
stack exec -T postgres sh -ec 'pg_dump -U nexus -Fc -f /tmp/test.dump nexus
createdb -U nexus restored
pg_restore --exit-on-error -U nexus -d restored /tmp/test.dump
test "$(psql -U nexus -d restored -Atc "select revision from gateway_settings")" = "$(psql -U nexus -d nexus -Atc "select revision from gateway_settings")"'
stack restart gateway replica
stack up -d --wait --wait-timeout 120
make smoke
echo "Stopped project $COMPOSE_PROJECT_NAME retains isolated volumes."
