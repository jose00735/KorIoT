#!/bin/sh
# Builds dist/koriot.exe (with the Raspberry Pi hub programs inside), the NSIS
# installer, and the release zip (installer inside a zip).
# Needs: Go 1.24+, makensis (NSIS), zip. Run from anywhere.
set -eu
VERSION="${VERSION:-0.6.0}"
cd "$(dirname "$0")"
mkdir -p ../dist
# 1. korhub for the Raspberry Pi: 64-bit (Pi Zero 2 W, 3, 4, 5) and ARMv6 (original Pi Zero W)
BIN=../internal/homeapp/bin
( cd ../../core && \
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "../desktop/internal/homeapp/bin/korhub-linux-arm64" ./cmd/korhub && \
  GOOS=linux GOARCH=arm GOARM=6 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "../desktop/internal/homeapp/bin/korhub-linux-arm" ./cmd/korhub )
ls -la "$BIN"
# 2. the Windows app
if command -v rsrc >/dev/null 2>&1; then
  rsrc -manifest koriot-lab.manifest -ico koriot-lab.ico -arch amd64 -o ../rsrc_windows_amd64.syso
fi
( cd .. && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
    -ldflags "-H windowsgui -s -w -X main.version=${VERSION}" -o dist/koriot.exe . )
# 3. installer inside a zip
makensis -V2 -DVERSION="${VERSION}" installer.nsi
( cd ../dist && rm -f "KorIoT-${VERSION}-windows.zip" && zip -q "KorIoT-${VERSION}-windows.zip" "KorIoT-Setup-${VERSION}.exe" )
ls -la ../dist
