#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT_PATH="${1:-$SCRIPT_DIR/../ios/Frameworks/Gostcore.xcframework}"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "error: building Gostcore.xcframework requires macOS with Xcode installed." >&2
  exit 1
fi

if ! command -v go >/dev/null 2>&1; then
  echo "error: Go is not installed." >&2
  exit 1
fi

# go-gost/gost v3.0.0-rc7 pins quic-go v0.32.0, which requires Go 1.20.
export GOTOOLCHAIN="${GOTOOLCHAIN:-go1.20.14}"

echo "Using Go: $(go version)"

if ! command -v gomobile >/dev/null 2>&1; then
  echo "Installing gomobile and gobind (Go 1.20 compatible revision)..."
  go install golang.org/x/mobile/cmd/gomobile@v0.0.0-20231127183840-76ac6878050a
  go install golang.org/x/mobile/cmd/gobind@v0.0.0-20231127183840-76ac6878050a
fi

export PATH="$(go env GOPATH)/bin:$PATH"
# Skip `gomobile init`: it runs `go install golang.org/x/mobile/cmd/gobind@latest`,
# which fails on Go 1.20 because newer x/mobile requires a newer Go version.
# `gomobile bind` uses the pinned `gobind` already on PATH.

# Xcode 15+ uses the new linker by default, which can fail on binaries produced by Go 1.20.
# Opt into -ld_classic automatically when supported by clang.
if clang -Wl,-ld_classic -x c - -o /dev/null <<<'int main(){return 0;}' >/dev/null 2>&1; then
  echo "Detected Xcode 15+ linker; enabling -Wl,-ld_classic for Go 1.20 compatibility."
  export CGO_LDFLAGS="${CGO_LDFLAGS:-} -Wl,-ld_classic"
fi

mkdir -p "$(dirname "$OUT_PATH")"
rm -rf "$OUT_PATH"

cd "$SCRIPT_DIR"
gomobile bind \
  -target=ios \
  -iosversion=15.0 \
  -ldflags="-s -w" \
  -o "$OUT_PATH" \
  .

echo "Built $OUT_PATH successfully."
