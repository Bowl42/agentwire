#!/bin/sh
# Captures one pi turn against the synthetic model, in a throwaway container, into $1
# (default /tmp/aw-pi-slice). No account, no credentials; the image is removed afterwards.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-/tmp/aw-pi-slice}
arch=$(docker version --format '{{.Server.Arch}}')
mkdir -p "$here/bin" "$out"
GOOS=linux GOARCH=$arch CGO_ENABLED=0 go build -o "$here/bin/fakemodel" "$here/fakemodel"
GOOS=linux GOARCH=$arch CGO_ENABLED=0 go build -o "$here/bin/driver" "$here/driver"
docker build -q -t agentwire-pi-slice "$here"
docker run --rm --network none -v "$out:/out" agentwire-pi-slice || { cat "$out"/*.log; exit 1; }
docker rmi agentwire-pi-slice >/dev/null
rm -rf "$here/bin"
echo "captured into $out"
