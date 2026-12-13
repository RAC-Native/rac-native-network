#!/bin/bash
# The whole path on one machine, with the images a server runs: a host lists its game over HTTPS, a guest finds it, joins
# through the relay and plays, both with the engine's own client. Needs Docker, cmake, a C++ compiler, curl, jq and a
# rac-engine checkout that has rac::net's Directory:
#   tests/e2e/run.sh ENGINE_DIR
set -euo pipefail
ENGINE=$(realpath "${1:?usage: run.sh ENGINE_DIR}")
cd "$(dirname "$0")/../.."
export RNN_HOST=127.0.0.1 RNN_PORT=18470 RNN_RELAY_PORT=47910 COMPOSE_PROJECT_NAME=rnn-e2e
TMP=$(mktemp -d)
PROXIED=(docker compose -f compose.yaml -f tests/e2e/compose.yaml)
PINNED=(docker compose -f compose.yaml -f compose.self-signed.yaml)
end() {
    local status=$?
    [ $status -eq 0 ] || "${PROXIED[@]}" logs --tail 30 || true
    jobs -p | xargs -r kill 2>/dev/null || true
    "${PROXIED[@]}" down -v >/dev/null 2>&1 || true
    "${PINNED[@]}" down -v >/dev/null 2>&1 || true
    rm -rf "$TMP"
    [ $status -eq 0 ] && echo "ALL PASSED" || echo "FAILED"
}
trap end EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

cmake -S tests/e2e -B build/e2e -DRAC_ENGINE_DIR="$ENGINE" -DCMAKE_BUILD_TYPE=Release >/dev/null
cmake --build build/e2e -j 2 >/dev/null
"${PROXIED[@]}" build --quiet
"${PROXIED[@]}" up -d --wait 2>/dev/null

api() { curl -sS -k --retry 10 --retry-delay 1 --retry-all-errors "$@"; }
# play NETWORK GAME_ID direct|relayed: a host and a guest meet on the list
play() {
    local way=$3 only=()
    [ "$way" = direct ] || only=(relayed)
    build/e2e/rnn-player host "$1" "$2" "e2e $way" "${only[@]}" >"$TMP/host" &
    local host=$!
    build/e2e/rnn-player join "$1" "$2" "e2e $way" "${only[@]}" >"$TMP/guest" || fail "guest: $(cat "$TMP/guest")"
    wait $host || fail "host: $(cat "$TMP/host")"
    for side in host guest; do grep -qx "DONE $way" "$TMP/$side" || fail "$side: $(cat "$TMP/$side"), wanted $way"; done
    echo "$1 game $2: listed, found, joined, 100 messages each way, $way"
}

# a public server: HTTPS at the proxy. Its certificate is local here, so the player is given its key
API=https://localhost:18443
[ "$(api $API/v1/info | jq -r .service)" = rac-native-network ] || fail info
key=$(openssl s_client -connect localhost:18443 -servername localhost </dev/null 2>/dev/null | openssl x509 -pubkey -noout |
    openssl pkey -pubin -outform der | openssl dgst -sha256 -binary | base64 | tr '+/' '-_' | tr -d '=')
for way in direct relayed; do play "localhost:18443#sha256=$key" 32343 $way; done
[ "$(api $API/v1/games/32343/lobbies | jq .total)" = 0 ] || fail "still listed"
if build/e2e/rnn-player host localhost:18443 32343 untrusted >"$TMP/host"; then fail "an unknown certificate was accepted"; fi
"${PROXIED[@]}" down >/dev/null 2>&1

"${PINNED[@]}" up -d --wait 2>/dev/null
pin() { "${PINNED[@]}" logs network | grep -o 'sha256=[A-Za-z0-9_-]*' | tail -1 | cut -d= -f2; }
first=$(pin)
std=$(tr '_-' '/+' <<<"$first")=
api --pinnedpubkey "sha256//$std" https://127.0.0.1:18470/v1/info | jq -e .api >/dev/null || fail "the right pin was refused"
play "127.0.0.1:18470#sha256=$first" 32344 direct
if curl -s -k --pinnedpubkey "sha256//$(head -c 32 /dev/zero | base64)" https://127.0.0.1:18470/v1/info >/dev/null; then fail "a wrong pin was accepted"; fi
"${PINNED[@]}" up -d --wait --force-recreate 2>/dev/null
[ "$(pin)" = "$first" ] || fail "the identity changed with the container"
echo "self-signed: the pin is accepted, another is refused, and it survives a new container"
