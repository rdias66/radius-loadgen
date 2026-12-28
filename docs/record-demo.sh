#!/bin/sh
# Records docs/demo.gif from a real run against the Docker stack. Start it first:
#   docker compose --profile loadgen up -d --build
set -eu

cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1

NETWORK=${NETWORK:-radius_net_local}
VHS_IMAGE=${VHS_IMAGE:-ghcr.io/charmbracelet/vhs:v2.0.1}

mkdir -p dist/demo
arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o dist/demo/loadgen ./cmd/loadgen
# The users that the stack's seeder creates.
awk 'BEGIN { for (i = 1; i <= 1000; i++) printf "loaduser%04d,testpass\n", i }' >dist/demo/users.csv

root=$(pwd -W 2>/dev/null || pwd)
docker run --rm --network "$NETWORK" -v "$root:/vhs" "$VHS_IMAGE" docs/demo.tape
