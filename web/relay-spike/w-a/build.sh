#!/bin/sh
# Builds candidate W-A into w-a/dist/ (not committed):
#   relay.wasm       device only: what a web client would load
#   relay-test.wasm  device + the test-only server role, for the vector replay
#   wasm_exec.js     Go's own JavaScript support file, copied from this toolchain's GOROOT
# Standard Go toolchain only. TinyGo is used only if it is already installed (never installed here).
set -eu
cd "$(dirname "$0")"
mkdir -p dist
GOOS=js GOARCH=wasm go build -trimpath -ldflags='-s -w' -o dist/relay.wasm .
GOOS=js GOARCH=wasm go build -trimpath -ldflags='-s -w' -tags relayspike_testrole -o dist/relay-test.wasm .
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" dist/wasm_exec.js
go version > dist/toolchain.txt
if command -v tinygo >/dev/null 2>&1; then
  tinygo version >> dist/toolchain.txt
  tinygo build -target wasm -no-debug -o dist/relay-tinygo.wasm . || echo "tinygo build failed" >> dist/toolchain.txt
else
  echo "tinygo: not installed (not tried)" >> dist/toolchain.txt
fi
ls -l dist
