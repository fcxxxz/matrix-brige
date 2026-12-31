#!/bin/sh
set -eu
if [ -z "${LIBRARY_PATH:-}" ] && [ -d /opt/homebrew ]; then
	echo "Using /opt/homebrew for LIBRARY_PATH and CPATH"
	export LIBRARY_PATH=/opt/homebrew/lib
	export CPATH=/opt/homebrew/include
fi
export MAUTRIX_VERSION=$(cat go.mod | grep 'maunium.net/go/mautrix ' | awk '{ print $2 }')
export GO_LDFLAGS="-s -w -X main.Tag=$(git describe --exact-match --tags 2>/dev/null || true) -X main.Commit=${COMMIT:-$(git rev-parse --verify HEAD 2>/dev/null || echo unknown)} -X 'main.BuildTime=$(date -u '+%Y-%m-%dT%H:%M:%SZ')' -X 'maunium.net/go/mautrix.GoModVersion=$MAUTRIX_VERSION'"
go build -trimpath -ldflags "$GO_LDFLAGS" "$@" ./cmd/matrix-pylon
