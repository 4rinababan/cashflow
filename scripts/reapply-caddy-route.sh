#!/usr/bin/env bash
# Idempotently ensures the shared Caddy container (another app's, on the
# same VPS â€” see docs/ops/production-deployment.md) has a live route for
# api.laburaku.com -> catetin-api-1:8080 over the catetin_edge network.
# Safe to run repeatedly (e.g. from cron as a self-healing check) â€” does nothing if the route is already present.
#
# Why this exists at all: the route lives only in Caddy's in-memory config,
# added via its admin API rather than by editing that other app's own
# Caddyfile (which is managed by ITS OWN CI/CD and would silently discard
# an edit on its next deploy). The cost of that choice is that a restart of
# the shared Caddy container (a host reboot, or the other app's own deploy
# restarting it) drops the route â€” this script exists to notice and fix
# that automatically rather than requiring someone to remember.
#
# The admin API listens on 127.0.0.1:2019 inside the Caddy container. It is
# reached from a throwaway curl container sharing Caddy's network namespace,
# because the caddy image's busybox wget can only GET and POST, and updating a
# route by id needs PATCH.
#
# Usage: scripts/reapply-caddy-route.sh   (CADDY_CONTAINER overrides the default)
set -euo pipefail

CADDY_CONTAINER="${CADDY_CONTAINER:-rxtrade-caddy-1}"
API_CONTAINER="catetin-api-1"
# Serves catetin.online (the web app); /api and assetlinks go to the API.
WEB_CONTAINER="catetin-web-1"
# A dedicated network holding only Caddy and the Catetin API. Never attach
# Caddy to catetin_default: there the Catetin API carries the compose
# alias `api`, and the other app's Caddyfile proxies to `api:8080`, so its
# traffic would land on Catetin. `docker network connect` adds no service
# alias, so on this network the API is reachable only as catetin-api-1.
EDGE_NETWORK="catetin_edge"
ROUTE_ID="catetin-api"
ROUTE_FILE="$(dirname "$0")/../catetin-caddy-route.json"
ADMIN_ROUTES="http://127.0.0.1:2019/config/apps/http/servers/srv0/routes"

for c in "$CADDY_CONTAINER" "$API_CONTAINER" "$WEB_CONTAINER"; do
  if ! docker inspect "$c" >/dev/null 2>&1; then
    echo "Container $c not found â€” Catetin is not being served." >&2
    exit 1
  fi
done

docker network inspect "$EDGE_NETWORK" >/dev/null 2>&1 \
  || docker network create "$EDGE_NETWORK" >/dev/null

on_network() {
  docker inspect "$1" \
    --format '{{range $name, $_ := .NetworkSettings.Networks}}{{$name}} {{end}}' \
    | grep -qw "$2"
}

for c in "$CADDY_CONTAINER" "$API_CONTAINER" "$WEB_CONTAINER"; do
  on_network "$c" "$EDGE_NETWORK" || docker network connect "$EDGE_NETWORK" "$c"
done

# Guard: the other app's `api` name must never resolve to Catetin.
API_IP="$(docker inspect "$API_CONTAINER" \
  --format "{{(index .NetworkSettings.Networks \"$EDGE_NETWORK\").IPAddress}}")"
if on_network "$CADDY_CONTAINER" catetin_default \
  || docker exec "$CADDY_CONTAINER" nslookup api 127.0.0.11 2>/dev/null \
    | grep '^Address' | grep -v ':53' | grep -qw "$API_IP"; then
  echo "In $CADDY_CONTAINER, 'api' could resolve to $API_CONTAINER â€” detaching." >&2
  docker network disconnect "$EDGE_NETWORK" "$CADDY_CONTAINER"
  docker network disconnect catetin_default "$CADDY_CONTAINER" 2>/dev/null || true
  exit 1
fi

CURL_IMAGE="curlimages/curl:8.11.1"
admin() { # admin <curl args...>: call Caddy's admin API; stdin is passed through, so GETs redirect it from /dev/null
  docker run --rm -i --network "container:$CADDY_CONTAINER" "$CURL_IMAGE" -sS "$@"
}
ADMIN_ID="http://127.0.0.1:2019/id/$ROUTE_ID"

if admin -f -o /dev/null "$ADMIN_ID" </dev/null 2>/dev/null; then
  # Compare as JSON (Caddy may reorder keys), so an unchanged route is left alone.
  if admin -f "$ADMIN_ID" </dev/null | python3 -c 'import json,sys; sys.exit(json.load(sys.stdin) != json.load(open(sys.argv[1])))' "$ROUTE_FILE"; then
    echo "Route $ROUTE_ID already up to date — nothing to do."
    exit 0
  fi
  echo "Route $ROUTE_ID differs from $ROUTE_FILE — replacing it."
  admin -f -X PATCH -H 'Content-Type: application/json' --data-binary @- "$ADMIN_ID" < "$ROUTE_FILE"
else
  echo "Route $ROUTE_ID missing — adding it."
  admin -f -X POST -H 'Content-Type: application/json' --data-binary @- "$ADMIN_ROUTES" < "$ROUTE_FILE"
fi
echo "Route $ROUTE_ID applied."
