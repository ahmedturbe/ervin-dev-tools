#!/usr/bin/env bash
# Builds the release archives for one target into dist/. CI runs it per system (the release workflow); it also
# works locally for the targets this computer can build.
#   tools/package.sh linux-amd64 0.2.0    Linux with its own window (cgo, GTK3 / WebKitGTK 4.1), on Linux amd64
#   tools/package.sh linux-arm64 0.2.0    the same on Linux arm64
#   tools/package.sh cross 0.2.0          Windows amd64 + arm64, and Linux "headless" (no own window, no cgo)
#   tools/package.sh darwin-arm64 0.2.0   macOS app (on a Mac of that kind); darwin-amd64 likewise
# Archive names carry no version, so releases/latest/download/<name> always points at the newest one.
set -euo pipefail

TARGET="${1:?target: linux-amd64, linux-arm64, cross, darwin-arm64 or darwin-amd64}"
VERSION="${2:?version, e.g. 0.2.0}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$DIST"
LDFLAGS="-s -w -X github.com/ahmedturbe/ervin-dev-tools/internal/api.Version=$VERSION"

build() { # build <goos> <goarch> <cgo> <tags> <output> [extra ldflags]
  echo "build $1/$2 tags=[$4] -> $(basename "$5")"
  (cd "$ROOT" && CGO_ENABLED="$3" GOOS="$1" GOARCH="$2" go build -trimpath -tags "$4" -ldflags "$LDFLAGS ${6:-}" -o "$5" ./cmd/edt)
}

docs() { cp "$ROOT/README.md" "$ROOT/LICENSE" "$1/"; }

tarball() { # tarball <folder in WORK> <archive name>
  tar -C "$WORK" -czf "$DIST/$2" "$1"
  echo "  dist/$2"
}

zipped() { # zipped <folder in WORK> <archive name>: python's zipfile keeps the file modes and runs everywhere
  (cd "$WORK" && python3 -m zipfile -c "$DIST/$2" "$1")
  echo "  dist/$2"
}

linux_folder() { # linux_folder <goarch> <cgo> <tags> <archive name>
  local folder="$WORK/ervin-dev-tools"
  rm -rf "$folder" && mkdir -p "$folder"
  build linux "$1" "$2" "$3" "$folder/edt"
  cp "$ROOT/install.sh" "$ROOT/web/icon.svg" "$ROOT/assets/icon-256.png" "$folder/"
  docs "$folder"
  tarball ervin-dev-tools "$4"
}

case "$TARGET" in
  linux-amd64 | linux-arm64)
    linux_folder "${TARGET#linux-}" 1 window,gtk3,production "ervin-dev-tools_linux_${TARGET#linux-}.tar.gz"
    ;;
  cross)
    for arch in amd64 arm64; do
      linux_folder "$arch" 0 "" "ervin-dev-tools_linux_${arch}_headless.tar.gz"
      folder="$WORK/ervin-dev-tools"
      rm -rf "$folder" && mkdir -p "$folder"
      # edt.exe for a terminal; edtw.exe (no console window) for the shortcuts.
      build windows "$arch" 0 window,production "$folder/edt.exe"
      build windows "$arch" 0 window,production "$folder/edtw.exe" "-H=windowsgui"
      cp "$ROOT/install.ps1" "$ROOT/install.cmd" "$ROOT/assets/icon.ico" "$folder/"
      docs "$folder"
      zipped ervin-dev-tools "ervin-dev-tools_windows_$arch.zip"
    done
    ;;
  darwin-arm64 | darwin-amd64)
    arch="${TARGET#darwin-}"
    app="$WORK/Ervin Dev Tools.app"
    mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
    build darwin "$arch" 1 window,production "$app/Contents/MacOS/edt"
    cp "$ROOT/assets/icon.icns" "$app/Contents/Resources/icon.icns"
    cat >"$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>Ervin Dev Tools</string>
  <key>CFBundleDisplayName</key><string>Ervin Dev Tools</string>
  <key>CFBundleIdentifier</key><string>io.github.ahmedturbe.ervin-dev-tools</string>
  <key>CFBundleExecutable</key><string>edt</string>
  <key>CFBundleIconFile</key><string>icon</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>$VERSION</string>
  <key>CFBundleVersion</key><string>$VERSION</string>
  <key>LSMinimumSystemVersion</key><string>11.0</string>
  <key>NSHighResolutionCapable</key><true/>
</dict></plist>
PLIST
    # No paid Apple certificate: an ad-hoc signature, which Apple silicon needs to run the app at all.
    codesign --force --deep --sign - "$app"
    folder="$WORK/ervin-dev-tools"
    mkdir -p "$folder" && mv "$app" "$folder/" && cp "$ROOT/install.sh" "$folder/"
    docs "$folder"
    (cd "$WORK" && ditto -c -k --sequesterRsrc --keepParent ervin-dev-tools "$DIST/ervin-dev-tools_macos_$arch.zip")
    echo "  dist/ervin-dev-tools_macos_$arch.zip"
    ;;
  *)
    echo "unknown target $TARGET" >&2
    exit 2
    ;;
esac
