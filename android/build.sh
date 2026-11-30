#!/usr/bin/env bash
# Builds the KorIoT Android app: the Go core for arm64, then the APK.
# Needs Go, a JDK 17+, Gradle and the Android SDK (ANDROID_HOME).
set -euo pipefail
cd "$(dirname "$0")"
VERSION="${VERSION:-0.10.0}"
CODE="${CODE:-12}"
mkdir -p app/src/main/jniLibs/arm64-v8a
( cd ../desktop && GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" \
    -o ../android/app/src/main/jniLibs/arm64-v8a/libkorphone.so ./cmd/korphone )
echo "sdk.dir=${ANDROID_HOME:?set ANDROID_HOME}" > local.properties
gradle --no-daemon -q assembleRelease -PversionName="$VERSION" -PversionCode="$CODE"
mkdir -p dist
cp app/build/outputs/apk/release/app-release.apk "dist/KorIoT-$VERSION.apk"
echo "dist/KorIoT-$VERSION.apk"
