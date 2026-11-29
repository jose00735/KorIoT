#!/bin/sh
# Builds dist/koriot-lab.exe, the NSIS installer, and the release zip (installer inside a zip).
# Needs: Go 1.24+, makensis (NSIS), zip. Run from desktop/build.
set -eu
VERSION="${VERSION:-0.2.0}"
cd "$(dirname "$0")"
mkdir -p ../dist
if command -v rsrc >/dev/null 2>&1; then
  rsrc -manifest koriot-lab.manifest -ico koriot-lab.ico -arch amd64 -o ../rsrc_windows_amd64.syso
fi
( cd .. && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
    -ldflags "-H windowsgui -s -w -X main.version=${VERSION}" -o dist/koriot-lab.exe . )
makensis -V2 -DVERSION="${VERSION}" installer.nsi
( cd ../dist && rm -f "KorIoT-Lab-${VERSION}-windows.zip" && zip -q "KorIoT-Lab-${VERSION}-windows.zip" "KorIoT-Lab-Setup-${VERSION}.exe" )
ls -la ../dist
