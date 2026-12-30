#!/bin/sh
# Records docs/demo.gif from a real run against the Docker stack, and the same
# recording as dist/demo/demo.mp4. Start the stack first:
#   docker compose --profile loadgen up -d --build
set -eu

cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1

NETWORK=${NETWORK:-radius_net_local}
EVENTS_VOLUME=${EVENTS_VOLUME:-radius-loadgen-events}
RECORDER=radius-loadgen-recorder

mkdir -p dist/demo
arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o dist/demo/loadgen ./cmd/loadgen
# The users that the stack's seeder creates.
awk 'BEGIN { for (i = 1; i <= 1000; i++) printf "loaduser%04d,testpass\n", i }' >dist/demo/users.csv

docker build -q -t "$RECORDER" - <docs/demo.Dockerfile
root=$(pwd -W 2>/dev/null || pwd)
docker run --rm --network "$NETWORK" -v "$root:/vhs" \
  -v "$EVENTS_VOLUME:/events:ro" "$RECORDER" docs/demo.tape
