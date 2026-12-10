#!/usr/bin/env bash
# Build one release archive with cgo. Native, or cross: set CC (and PKG_CONFIG_LIBDIR for Linux arm64) before the call.
# Usage: scripts/package.sh <goos> <goarch> <version>   (writes dist/fnb58_<version>_<goos>_<goarch>.*)
set -euo pipefail
os="$1"; arch="$2"; ver="$3"
name="fnb58_${ver}_${os}_${arch}"
exe="fnb58"; [ "$os" = "windows" ] && exe="fnb58.exe"
rm -rf "dist/${name}"; mkdir -p "dist/${name}"
CGO_ENABLED=1 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "-s -w -X main.version=${ver}" -o "dist/${name}/${exe}" .
cp README.md "dist/${name}/"
[ "$os" = "linux" ] && cp contrib/99-fnb58.rules "dist/${name}/"
cd dist
if [ "$os" = "windows" ]; then
  if command -v zip >/dev/null; then zip -qr "${name}.zip" "${name}"; else powershell -Command "Compress-Archive -Path ${name} -DestinationPath ${name}.zip"; fi
else
  tar -czf "${name}.tar.gz" "${name}"
fi
rm -rf "${name}"
ls -l
