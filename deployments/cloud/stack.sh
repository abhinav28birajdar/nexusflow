#!/bin/sh
# Run on a dedicated server with Docker Engine and Compose v2.24.4+.
set -eu
cd "$(dirname "$0")/../.."
umask 077
state=.local/cloud
compose() {
    docker compose -p nexusflow-cloud -f compose.yaml -f compose.full.yaml -f compose.cloud.yaml --profile full "$@"
}
if [ -f "$state/domain" ]; then
    NF_DOMAIN=$(cat "$state/domain")
fi
export NF_DOMAIN
case "${NF_DOMAIN:-}" in
    ''|*[!a-z0-9.-]*|.*|*..*|*.) echo "Set NF_DOMAIN to a public DNS name or IPv4 address." >&2; exit 1 ;;
    *.*) ;;
    *) echo "A fully qualified DNS name is required." >&2; exit 1 ;;
esac
mode=${1:-}
if [ "$mode" != install ] && [ "$mode" != renew ]; then
    compose "$@"
    exit
fi

[ "$(id -u)" = 0 ] || { echo "Use root for installation and TLS renewal on the dedicated VM." >&2; exit 1; }
for tool in docker openssl python3; do command -v "$tool" >/dev/null; done
compose config --quiet
mkdir -p "$state/tls"
chmod 700 .local "$state"
chmod 755 "$state/tls"
printf '%s\n' "$NF_DOMAIN" >"$state/domain"

# Only gateways receive this private key. The public edge trusts the leaf.
if [ ! -s "$state/tls/server.pem" ] || ! openssl x509 -in "$state/tls/server.pem" -checkend 2592000 -noout; then
    openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -x509 -nodes -days 365 \
        -subj /CN=gateway -addext 'subjectAltName=DNS:gateway,DNS:replica' \
        -addext 'basicConstraints=critical,CA:FALSE' -addext 'extendedKeyUsage=serverAuth' \
        -keyout "$state/tls/next.key" -out "$state/tls/next.pem"
    mv "$state/tls/next.key" "$state/tls/server.key"
    mv "$state/tls/next.pem" "$state/tls/server.pem"
    touch "$state/renewed"
fi
test -s "$state/tls/server.key"
chown 65532:65532 "$state/tls/server.key"
chmod 400 "$state/tls/server.key"
chmod 444 "$state/tls/server.pem"
if [ "$mode" = install ]; then
    compose build
    compose up -d --wait --wait-timeout 240
fi
if [ -f "$state/renewed" ]; then
    compose up -d --no-deps --force-recreate --wait --wait-timeout 120 gateway replica
    compose up -d --no-deps --force-recreate --wait --wait-timeout 60 edge
    rm "$state/renewed"
fi
if [ "$mode" = renew ]; then exit 0; fi
users=$(compose exec -T postgres psql -X -U nexus -d nexus -Atc 'select count(*) from users')
if [ "$users" = 0 ]; then
    if [ ! -s "$state/admin.pass" ]; then openssl rand -hex 32 >"$state/admin.pass"; fi
    compose exec -T gateway /gateway bootstrap admin <"$state/admin.pass"
fi
rev=$(compose exec -T postgres psql -X -U nexus -d nexus -Atc 'select revision from gateway_settings')
if [ "$rev" = 1 ] && [ -s "$state/admin.pass" ] && [ ! -e "$state/seeded" ]; then
    python3 deployments/cloud/seed.py <"$state/admin.pass"
    touch "$state/seeded"
fi
compose exec -T gateway /gateway check
compose exec -T replica /gateway check
printf 'Both gateways are ready. Check https://%s/ after certificate issuance.\n' "$NF_DOMAIN"
