#!/bin/sh
set -eu
cd "$(dirname "$0")/.."

output=${1:-app}
release=${RELEASE:-development}
case "$release" in
    *[!a-zA-Z0-9._-]*) echo 'Invalid release tag' >&2; exit 1 ;;
esac

CGO_ENABLED=0 go build -trimpath -buildvcs=false \
    -ldflags="-s -w -buildid= -X app/routes.Release=$release" -o "$output" .
