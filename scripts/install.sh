#!/bin/sh
# One-line installer for plane-ce-mcp.
#
#   curl -fsSL https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/scripts/install.sh | sh
#
# It downloads the release archive for this OS/architecture, checks it against
# checksums.txt, and installs the binary. Use --from-source to build a local
# clone instead (needs Go; avoids the parent go.work by setting GOWORK=off).
#
# Environment:
#   PLANE_MCP_REPO        GitHub owner/repo publishing releases (default kurosann/plane-ce-mcp)
#   PLANE_MCP_VERSION     tag to install, with or without the leading v (default: latest)
#   PLANE_MCP_PREFIX      install directory (default: $HOME/.local/bin)
#   PLANE_MCP_SOURCE_DIR  repository root for --from-source (default: current directory)
set -eu

REPO=${PLANE_MCP_REPO:-kurosann/plane-ce-mcp}
PREFIX=${PLANE_MCP_PREFIX:-$HOME/.local/bin}
VERSION=${PLANE_MCP_VERSION:-latest}
FROM_SOURCE=0
BIN=plane-mcp

usage() {
	cat <<'USAGE'
Install plane-ce-mcp.

  install.sh [options]

Options:
  -v, --version TAG   install a specific release tag (default: latest)
  -p, --prefix DIR    install directory (default: $HOME/.local/bin)
      --from-source   build the current clone instead of downloading a release
  -h, --help          show this help

Examples:
  curl -fsSL https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/scripts/install.sh | sh
  ./scripts/install.sh --version v1.0.0 --prefix /usr/local/bin
  ./scripts/install.sh --from-source
USAGE
}

while [ $# -gt 0 ]; do
	case "$1" in
	-v | --version)
		VERSION=${2:?--version needs a tag}
		shift 2
		;;
	-p | --prefix)
		PREFIX=${2:?--prefix needs a directory}
		shift 2
		;;
	--from-source)
		FROM_SOURCE=1
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "unknown option: $1" >&2
		usage >&2
		exit 2
		;;
	esac
done

need() {
	command -v "$1" >/dev/null 2>&1 || {
		echo "missing required command: $1" >&2
		exit 1
	}
}

mkdir -p "$PREFIX"
PREFIX=$(cd "$PREFIX" && pwd)

if [ "$FROM_SOURCE" = "1" ]; then
	need go
	src=${PLANE_MCP_SOURCE_DIR:-$(pwd)}
	[ -f "$src/go.mod" ] || {
		echo "--from-source needs the repository root; run it from the clone or set PLANE_MCP_SOURCE_DIR" >&2
		exit 1
	}
	build_version=${VERSION#v}
	# An `[ ... ] && ...` one-liner would return 1 when the test fails and, with
	# set -e, kill the script exactly when a version *was* supplied.
	if [ "$build_version" = "latest" ]; then
		build_version=0.0.0-source
	fi
	echo "building from source: $src"
	(cd "$src" && GOWORK=off go build -trimpath \
		-ldflags "-s -w -X main.version=$build_version" \
		-o "$PREFIX/$BIN" ./cmd/plane-mcp)
	echo "installed $PREFIX/$BIN ($("$PREFIX/$BIN" -version), from source)"
	exit 0
fi

case "$(uname -s)" in
Darwin) os=darwin ;;
Linux) os=linux ;;
*)
	echo "unsupported OS: $(uname -s)" >&2
	echo "download a release manually: https://github.com/$REPO/releases" >&2
	exit 1
	;;
esac

case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*)
	echo "unsupported architecture: $(uname -m)" >&2
	exit 1
	;;
esac

need curl
need tar

if [ "$VERSION" = "latest" ]; then
	latest_url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") || {
		echo "could not reach github.com/$REPO; pass --version vX.Y.Z to pin a release" >&2
		exit 1
	}
	VERSION=${latest_url##*/}
	case "$VERSION" in
	v[0-9]*) : ;;
	*)
		echo "could not resolve the latest release of $REPO (got '$VERSION'); pass --version vX.Y.Z" >&2
		exit 1
		;;
	esac
fi

VERSION=${VERSION#v}
base="https://github.com/$REPO/releases/download/v$VERSION"
asset="${BIN}_${VERSION}_${os}_${arch}.tar.gz"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

echo "downloading $asset"
curl -fsSL "$base/$asset" -o "$tmp/$asset" || {
	echo "no release asset $asset; available assets: https://github.com/$REPO/releases/tag/v$VERSION" >&2
	exit 1
}
curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt"

expected=$(awk -v f="$asset" '$2 == f { print $1 }' "$tmp/checksums.txt")
[ -n "$expected" ] || {
	echo "checksums.txt has no entry for $asset" >&2
	exit 1
}
if command -v sha256sum >/dev/null 2>&1; then
	actual=$(sha256sum "$tmp/$asset" | awk '{ print $1 }')
else
	need shasum
	actual=$(shasum -a 256 "$tmp/$asset" | awk '{ print $1 }')
fi
[ "$actual" = "$expected" ] || {
	echo "checksum mismatch for $asset" >&2
	echo "expected $expected" >&2
	echo "actual   $actual" >&2
	exit 1
}

tar -xzf "$tmp/$asset" -C "$tmp"
found=$(find "$tmp" -type f -name "$BIN" | head -n 1)
[ -n "$found" ] || {
	echo "archive did not contain $BIN" >&2
	exit 1
}

install -m 0755 "$found" "$PREFIX/$BIN"
echo "installed $PREFIX/$BIN ($("$PREFIX/$BIN" -version))"

case ":$PATH:" in
*":$PREFIX:"*) : ;;
*) echo "note: $PREFIX is not on PATH; add: export PATH=\"$PREFIX:\$PATH\"" ;;
esac

cat <<EOF

Next:
  1. export PLANE_BASE_URL=https://plane.example.com
     export PLANE_API_KEY=plane_pat_xxx
     export PLANE_WORKSPACE_SLUG=my-workspace
  2. point your MCP client at $PREFIX/$BIN (stdio), or run:
     $PREFIX/$BIN -transport http -addr 127.0.0.1:8080 -token <token>
  Client configs: https://github.com/$REPO/blob/main/docs/INSTALL.md
EOF