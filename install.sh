#!/bin/sh
# Installs Ervin Dev Tools on Linux or macOS, for this user only (no sudo): the app, a launcher (Linux: app menu,
# desktop and "Open with" for folders; macOS: ~/Applications), and the `edt` and `ervin-dev-tools` commands.
#
#   curl -fsSL https://github.com/ahmedturbe/ervin-dev-tools/releases/latest/download/install.sh | sh
#   ./install.sh              from an unpacked release archive: installs what is next to it
#   ./install.sh --no-open    install without opening the app
#   ./install.sh --remove     take the app, launchers and commands away (settings and logs stay)
#
# Without an archive next to it, the script downloads the newest release for this system and checks its SHA-256
# against the release's SHA256SUMS before anything is installed. EDT_VERSION=v0.2.0 picks another release;
# EDT_DOWNLOAD_URL=<folder URL> takes the archives from elsewhere (tests).
set -eu

REPO="ahmedturbe/ervin-dev-tools"
VERSION="${EDT_VERSION:-latest}"
OPEN=1
REMOVE=0
for arg in "$@"; do
  case "$arg" in
    --no-open) OPEN=0 ;;
    --remove) REMOVE=1 ;;
    *) echo "Unknown option $arg (use --no-open or --remove)" >&2; exit 2 ;;
  esac
done

BIN="$HOME/.local/bin"
SYSTEM="$(uname -s)"
case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) echo "This computer's processor ($(uname -m)) has no release build; see README: build from source." >&2; exit 1 ;;
esac
if [ "$SYSTEM" = Darwin ]; then
  APP="$HOME/Applications/Ervin Dev Tools.app"
  EDT="$APP/Contents/MacOS/edt"
else
  DEST="${XDG_DATA_HOME:-$HOME/.local/share}/ervin-dev-tools/app"
  EDT="$DEST/edt"
  DESKTOP_FILE="${XDG_DATA_HOME:-$HOME/.local/share}/applications/ervin-dev-tools.desktop"
  DESKTOP_DIR="$(xdg-user-dir DESKTOP 2>/dev/null || echo "$HOME/Desktop")"
fi

# A running server (also one of an older version) is stopped first: its file is about to be replaced. Containers,
# Metro, dev servers and emulators keep running.
stop_running() {
  for command in "$EDT" "$BIN/edt"; do
    if [ -x "$command" ]; then
      "$command" --stop >/dev/null 2>&1 || true
      return
    fi
  done
}

if [ "$REMOVE" = 1 ]; then
  stop_running
  rm -f "$BIN/edt" "$BIN/ervin-dev-tools"
  if [ "$SYSTEM" = Darwin ]; then
    rm -rf "$APP"
  else
    rm -rf "$DEST"
    rm -f "$DESKTOP_FILE" "$DESKTOP_DIR/ervin-dev-tools.desktop"
    update-desktop-database "$(dirname "$DESKTOP_FILE")" 2>/dev/null || true
  fi
  echo "Removed Ervin Dev Tools, its launchers and commands. Settings stay in ~/.config/ervin-dev-tools."
  exit 0
fi

# What to install: the unpacked archive next to this script, or a downloaded one ---------------------------------

HERE=""
case "$0" in
  */install.sh | install.sh) HERE="$(cd "$(dirname "$0")" && pwd)" ;;
esac
TEMP=""
cleanup() { if [ -n "$TEMP" ]; then rm -rf "$TEMP"; fi; }
trap cleanup EXIT

has_webkit() {
  # The own window needs WebKitGTK 4.1 (most desktops have it); without it the headless build opens the browser.
  ldconfig -p 2>/dev/null | grep -q 'libwebkit2gtk-4.1\.so\.0' && return 0
  for dir in /usr/lib /usr/lib64 /usr/lib/x86_64-linux-gnu /usr/lib/aarch64-linux-gnu; do
    [ -e "$dir/libwebkit2gtk-4.1.so.0" ] && return 0
  done
  return 1
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

fetch() { # fetch <asset> <into folder>: curl from the release; gh for a private repository
  if [ -n "${EDT_DOWNLOAD_URL:-}" ]; then  # tests: the archives from another place
    url="$EDT_DOWNLOAD_URL/$1"
  elif [ "$VERSION" = latest ]; then
    url="https://github.com/$REPO/releases/latest/download/$1"
  else
    url="https://github.com/$REPO/releases/download/$VERSION/$1"
  fi
  if curl -fsSL --retry 2 -o "$2/$1" "$url" 2>/dev/null; then
    return 0
  fi
  if command -v gh >/dev/null 2>&1; then
    if [ "$VERSION" = latest ]; then
      gh release download --repo "$REPO" --pattern "$1" --dir "$2" --clobber >/dev/null 2>&1 && return 0
    else
      gh release download "$VERSION" --repo "$REPO" --pattern "$1" --dir "$2" --clobber >/dev/null 2>&1 && return 0
    fi
  fi
  echo "Could not download $1 from $url." >&2
  echo "Check the connection; if the repository is private, sign in first: gh auth login" >&2
  exit 1
}

# An unpacked archive: the app and its icon. (A source checkout with a built ./edt has no icon.svg next to it.)
if [ -n "$HERE" ] && { { [ -x "$HERE/edt" ] && [ -f "$HERE/icon.svg" ]; } || [ -d "$HERE/Ervin Dev Tools.app" ]; }; then
  SOURCE="$HERE"
else
  if [ "$SYSTEM" = Darwin ]; then
    ASSET="ervin-dev-tools_macos_$ARCH.zip"
  elif has_webkit; then
    ASSET="ervin-dev-tools_linux_$ARCH.tar.gz"
  else
    ASSET="ervin-dev-tools_linux_${ARCH}_headless.tar.gz"
    echo "Note: WebKitGTK 4.1 is not installed, so the app opens in the browser instead of its own window."
    echo "      For the window: sudo apt install libwebkit2gtk-4.1-0 (Fedora: sudo dnf install webkit2gtk4.1;"
    echo "      Arch: sudo pacman -S webkit2gtk-4.1), then run this installer again."
  fi
  TEMP="$(mktemp -d)"
  echo "Downloading $ASSET ($VERSION)…"
  fetch "$ASSET" "$TEMP"
  fetch SHA256SUMS "$TEMP"
  expected="$(grep " $ASSET\$" "$TEMP/SHA256SUMS" | cut -d' ' -f1)"
  actual="$(sha256 "$TEMP/$ASSET")"
  if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
    echo "The download does not match the release's SHA256SUMS: nothing was installed." >&2
    exit 1
  fi
  echo "Checksum OK."
  case "$ASSET" in
    *.zip) (cd "$TEMP" && ditto -x -k "$ASSET" .) ;;
    *) tar -C "$TEMP" -xzf "$TEMP/$ASSET" ;;
  esac
  SOURCE="$TEMP/ervin-dev-tools"
fi

# Install ------------------------------------------------------------------------------------------------------------

stop_running
mkdir -p "$BIN"
if [ "$SYSTEM" = Darwin ]; then
  mkdir -p "$HOME/Applications"
  rm -rf "$APP"
  ditto "$SOURCE/Ervin Dev Tools.app" "$APP"
  # A zip downloaded with a browser is marked as "from the internet"; Gatekeeper would then refuse the app, which has
  # no paid Apple signature. This copy was checked above or unpacked by you, so the mark is taken off.
  xattr -dr com.apple.quarantine "$APP" 2>/dev/null || true
  echo "App: $APP (also in Spotlight and Launchpad as \"Ervin Dev Tools\")"
else
  mkdir -p "$DEST"
  # Copy beside, then rename: a running old binary is never written over.
  cp "$SOURCE/edt" "$DEST/edt.new" && chmod +x "$DEST/edt.new" && mv -f "$DEST/edt.new" "$DEST/edt"
  cp "$SOURCE/icon.svg" "$SOURCE/icon-256.png" "$DEST/"
  ENTRY_TEXT="[Desktop Entry]
Type=Application
Name=Ervin Dev Tools
GenericName=Developer tools
Comment=Containers, databases, phones and emulators of any project folder
Exec=\"$EDT\" %f
Icon=$DEST/icon.svg
Terminal=false
Categories=Development;
Keywords=docker;containers;database;sql;android;emulator;
MimeType=inode/directory;
StartupWMClass=ervin-dev-tools"
  mkdir -p "$(dirname "$DESKTOP_FILE")"
  printf '%s\n' "$ENTRY_TEXT" >"$DESKTOP_FILE"
  if [ -d "$DESKTOP_DIR" ]; then
    printf '%s\n' "$ENTRY_TEXT" >"$DESKTOP_DIR/ervin-dev-tools.desktop"
    chmod +x "$DESKTOP_DIR/ervin-dev-tools.desktop"
    gio set "$DESKTOP_DIR/ervin-dev-tools.desktop" metadata::trusted true 2>/dev/null || true
  fi
  update-desktop-database "$(dirname "$DESKTOP_FILE")" 2>/dev/null || true
  echo "Launcher: \"Ervin Dev Tools\" in the app menu and on the desktop; a folder's right-click \"Open With\" lists it too."
fi
for name in edt ervin-dev-tools; do
  ln -sf "$EDT" "$BIN/$name"
done
echo "Installed $("$EDT" --version)."
case ":$PATH:" in
  *":$BIN:"*) echo "Terminal: edt [folder]  or  ervin-dev-tools [folder]" ;;
  *) echo "Terminal: $BIN/edt [folder]  (add $BIN to PATH to type only edt)" ;;
esac

if [ "$OPEN" = 0 ]; then
  exit 0
fi
echo "Opening Ervin Dev Tools… (next time: the launcher; + adds a project folder)"
if [ "$SYSTEM" = Darwin ]; then
  open "$APP"
else
  nohup "$EDT" >/dev/null 2>&1 &
fi
