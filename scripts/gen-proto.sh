#!/bin/sh
# Generate Go, TypeScript and OpenAPI code from proto/ using pinned local tools.
#
# Usage: scripts/gen-proto.sh            (from the repository root)
#
# Requirements: Go and Node/npm (web/discopanel dependencies installed with
# `npm ci`, which provides protoc-gen-es at the version in package-lock.json).
# Go tools are installed into ./.tools/bin at the versions in
# scripts/proto-tools.conf. Nothing is fetched from the Buf Schema Registry.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"
. "$ROOT/scripts/proto-tools.conf"

TOOLS_BIN=${TOOLS_BIN:-"$ROOT/.tools/bin"}
mkdir -p "$TOOLS_BIN"

install_tool() {
	# $1 = binary name, $2 = module path, $3 = version
	stamp="$TOOLS_BIN/.$1.version"
	if [ -x "$TOOLS_BIN/$1" ] && [ -f "$stamp" ] && [ "$(cat "$stamp")" = "$3" ]; then
		return 0
	fi
	echo "Installing $1 $3..."
	GOBIN="$TOOLS_BIN" CGO_ENABLED=0 go install "$2@$3"
	echo "$3" >"$stamp"
}

if [ "${SKIP_TOOL_INSTALL:-0}" != "1" ]; then
	install_tool buf github.com/bufbuild/buf/cmd/buf "$BUF_VERSION"
	install_tool protoc-gen-go google.golang.org/protobuf/cmd/protoc-gen-go "$PROTOC_GEN_GO_VERSION"
	install_tool protoc-gen-connect-go connectrpc.com/connect/cmd/protoc-gen-connect-go "$PROTOC_GEN_CONNECT_GO_VERSION"
	install_tool protoc-gen-connect-openapi github.com/sudorandom/protoc-gen-connect-openapi "$PROTOC_GEN_CONNECT_OPENAPI_VERSION"
fi

ES_BIN="$ROOT/web/discopanel/node_modules/.bin"
if [ ! -x "$ES_BIN/protoc-gen-es" ]; then
	echo "protoc-gen-es not found. Run 'npm ci' in web/discopanel first." >&2
	exit 1
fi

PATH="$TOOLS_BIN:$ES_BIN:$PATH"
export PATH

# Remove stale generated output so deleted protos don't leave orphans behind.
rm -rf pkg/proto web/discopanel/src/lib/proto
mkdir -p pkg/proto web/discopanel/src/lib/proto web/discopanel/static docs/discopanel/public

buf generate
echo "Proto generation complete."
