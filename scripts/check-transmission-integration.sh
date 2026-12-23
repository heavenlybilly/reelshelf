#!/usr/bin/env bash
# Real Transmission integration tests with an isolated Docker network and storage.
set -euo pipefail
cd "$(dirname "$0")/.."

checks_image=${REELSHELF_CHECKS_IMAGE:-reelshelf-checks:stage5-local}
transmission_image=${REELSHELF_TRANSMISSION_IMAGE:-lscr.io/linuxserver/transmission:latest}
name="reelshelf-8c-$$"
network="$name-net"
volume="$name-data"

cleanup() {
    docker rm -f "$name-seed" "$name-leech" >/dev/null 2>&1 || true
    docker network rm "$network" >/dev/null 2>&1 || true
    docker volume rm "$volume" >/dev/null 2>&1 || true
}
trap cleanup EXIT

# No public ports, production volumes, or credentials are used.
docker network create --internal "$network" >/dev/null
docker volume create "$volume" >/dev/null
docker run --rm --network none --user 0:0 --mount "source=$volume,target=/stage8c" "$checks_image" sh -ec 'chown 1000:1000 /stage8c'

start_transmission() {
    docker run --rm -d --name "$name-$1" --network "$network" --network-alias "$1" \
        -e PUID=1000 -e PGID=1000 -e USER=integration -e PASS=integration-only -e PEERPORT=51413 \
        --mount "source=$volume,target=/stage8c" \
        --mount "type=bind,source=$PWD/scripts/transmission-init.sh,target=/custom-cont-init.d/10-reelshelf.sh,readonly" \
        "$transmission_image" >/dev/null
}
start_transmission seed
start_transmission leech

docker run --rm --init --network "$network" --network-alias checks \
    -e REELSHELF_STAGE8C_ROOT=/stage8c -e REELSHELF_STAGE8C_SEED=http://seed:9091/transmission/rpc \
    -e REELSHELF_STAGE8C_LEECH=http://leech:9091/transmission/rpc \
    --mount "source=$volume,target=/stage8c" \
    --mount "type=bind,source=$PWD/apps/server-go/internal,target=/workspace/apps/server-go/internal,readonly" \
    --mount "type=bind,source=$PWD/apps/server-go/migrations,target=/workspace/apps/server-go/migrations,readonly" \
    "$checks_image" sh -ec 'go -C apps/server-go test ./internal/webapp -run "^TestStage8CRealTransmission$" -count=1 -v -timeout 5m'
