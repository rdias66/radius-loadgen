#!/bin/sh
# Builds the release archives into dist/: one per platform, plus SHA256SUMS.
# Usage: sh infra/scripts/build-release.sh v0.1.0
set -eu

cd "$(dirname "$0")/../.."

version=${1:?usage: build-release.sh VERSION}
platforms="linux/amd64 linux/arm64 windows/amd64 darwin/amd64 darwin/arm64"

rm -rf dist
mkdir dist

# The binaries contain Go and these modules, so their licences ship with them.
licences() {
    printf 'The binaries in this archive include the Go standard library and the modules below.\n'
    printf '\n===== Go (https://go.dev) =====\n\n'
    cat "$(go env GOROOT)/LICENSE"
    go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' \
        ./cmd/api ./cmd/loadgen ./cmd/seed >dist/modules
    sort -u dist/modules | while read -r module module_version; do
        [ -n "$module" ] || continue
        printf '\n===== %s %s =====\n' "$module" "$module_version"
        printf 'Source: https://pkg.go.dev/%s@%s\n\n' "$module" "$module_version"
        cat "$(go list -m -f '{{.Dir}}' "$module")/LICENSE"
    done
    rm dist/modules
}

go mod download
licences >dist/THIRD_PARTY_LICENSES.txt

# JOBS platforms at a time. xargs fails if any build fails.
export version
# shellcheck disable=SC2086 # one platform per word
printf '%s\n' $platforms | xargs -P "${JOBS:-2}" -I '{}' sh -euc '
    platform=$1
    os=${platform%/*}
    arch=${platform#*/}
    name="radius-loadgen_${version}_${os}_${arch}"
    echo "building $name" >&2
    mkdir "dist/$name"
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch \
        go build -trimpath -ldflags "-s -w" -o "dist/$name/" ./cmd/api ./cmd/loadgen ./cmd/seed
    cp LICENSE README.md REFERENCE.md dist/THIRD_PARTY_LICENSES.txt "dist/$name/"
    tar -C dist -czf "dist/$name.tar.gz" "$name"
    rm -r "dist/$name"
' build '{}'

rm dist/THIRD_PARTY_LICENSES.txt
(cd dist && sha256sum -- *.tar.gz >SHA256SUMS)
