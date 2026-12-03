#!/usr/bin/env bash
# Cross-build lyrebird for air/OS (Haiku).
#
#   GOARCH=amd64|arm64 airos/build.sh OUTPUT [PACKAGE]
#
# Vendors the module dependencies, overlays the Haiku shims from
# airos/shims and the patches from airos/patches onto vendor/, then
# builds PACKAGE (default: ./cmd/lyrebird) for haiku/$GOARCH into OUTPUT.
#
# Environment:
#   GOROOT       Go toolchain with Haiku support (or have its go in PATH)
#   GOARCH       amd64 (default) or arm64
#   GOPATH, GOCACHE, GOMODCACHE, GOPROXY, GOFLAGS
#                passed through to go as usual
#   LYREBIRD_VERSION
#                version string to embed (default: the last upstream
#                release tag plus -airos, e.g. 0.10.1-airos)
#   LYREBIRD_BUILD_TAGS
#                Go build tags (default: none)
#   AIROS_SKIP_VENDOR=1
#                reuse the existing, already patched vendor/ tree
#
# Module downloads only happen in "go mod vendor"; with a populated
# module cache the build works with GOPROXY=off.

set -euo pipefail

die() {
	echo "airos/build.sh: $*" >&2
	exit 1
}

[ $# -ge 1 ] && [ $# -le 2 ] || die "usage: GOARCH=amd64|arm64 $0 OUTPUT [PACKAGE]"

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(dirname "$here")

output=$1
package=${2:-./cmd/lyrebird}
case $output in
/*) ;;
*) output=$PWD/$output ;;
esac

export GOOS=haiku
export GOARCH=${GOARCH:-amd64}
export CGO_ENABLED=0
export GOTOOLCHAIN=local
unset GOWORK GOEXPERIMENT || true

case $GOARCH in
amd64 | arm64) ;;
*) die "unsupported GOARCH '$GOARCH' (want amd64 or arm64)" ;;
esac

if [ -n "${GOROOT:-}" ]; then
	[ -x "$GOROOT/bin/go" ] || die "no go command in GOROOT=$GOROOT"
	go=$GOROOT/bin/go
else
	go=$(command -v go) || die "no go command found; set GOROOT"
fi
"$go" tool dist list | grep -qx "haiku/$GOARCH" ||
	die "$("$go" version) cannot target haiku/$GOARCH; use the air/OS Go toolchain"

command -v patch >/dev/null || die "the patch command is required"

cd "$root"

if [ -z "${LYREBIRD_VERSION:-}" ]; then
	# Upstream tags are plain versions (0.10.1); older ones had a
	# "lyrebird-" prefix, which the Makefile strips the same way.
	base=$(git describe --tags --abbrev=0 --match '[0-9]*' 2>/dev/null || echo devel)
	LYREBIRD_VERSION=${base#lyrebird-}-airos
fi
version=$LYREBIRD_VERSION
tags=${LYREBIRD_BUILD_TAGS-}

if [ "${AIROS_SKIP_VENDOR:-0}" != 1 ]; then
	echo "==> go mod vendor"
	# go mod vendor rewrites vendor/ from scratch, which is what makes
	# this script re-runnable: shims and patches always land on pristine
	# sources.
	rm -rf vendor
	GOFLAGS=-mod=mod "$go" mod vendor

	echo "==> overlay airos/shims"
	# shims/go.mod only keeps the shims out of lyrebird's own package list
	(cd "$here/shims" && find . -type f ! -path ./go.mod -print) | while read -r f; do
		f=${f#./}
		[ -d "vendor/$(dirname "$f")" ] ||
			die "shim $f: vendor/$(dirname "$f") does not exist (module dropped or moved?)"
		[ ! -e "vendor/$f" ] ||
			die "shim $f would overwrite an upstream file; turn it into a patch"
		cp "$here/shims/$f" "vendor/$f"
	done

	for p in "$here"/patches/*.patch; do
		[ -e "$p" ] || continue
		echo "==> patch $(basename "$p")"
		patch -d vendor -p1 --forward --no-backup-if-mismatch --fuzz=0 <"$p" ||
			die "patch $(basename "$p") does not apply"
	done
	touch vendor/.airos-patched
else
	[ -e vendor/.airos-patched ] || die "AIROS_SKIP_VENDOR=1 but vendor/ is not a patched tree"
fi

echo "==> go build $package for haiku/$GOARCH ($version)"
mkdir -p "$(dirname "$output")"
"$go" build -mod=vendor -trimpath -tags "$tags" \
	-ldflags "-s -w -X main.lyrebirdVersion=$version" \
	-o "$output" "$package"

[ -s "$output" ] || die "build produced no output at $output"
echo "==> built $output"
