#!/usr/bin/env bash
# Adds the "Ervin Dev Tools" launcher on Linux and macOS, plus the `ervin-dev-tools` and `edt` commands. Nothing else
# is installed: the tool needs only Python 3.9+.
#   ./install.sh            add the launchers (Linux: app menu, desktop and "Open with" for folders; macOS:
#                           ~/Applications), then open Ervin Dev Tools
#   ./install.sh --no-open  only add the launchers
#   ./install.sh --remove   take the launchers away again (settings and logs stay)
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ENTRY="$HERE/ervin-dev-tools.py"
ICON="$HERE/ervin_dev_tools/web/icon.svg"
BIN="$HOME/.local/bin"

if ! command -v python3 >/dev/null; then
  echo "Python 3 is missing. Linux: sudo apt install python3   macOS: xcode-select --install (or brew install python)" >&2
  exit 1
fi
if ! python3 -c 'import sys; sys.exit(sys.version_info < (3, 9))'; then
  echo "Python 3.9 or newer is needed; this one is $(python3 --version)." >&2
  exit 1
fi
# The launchers call this exact Python. A launcher started from Finder, the Dock or a desktop menu doesn't get the
# terminal's PATH, so `python3` there could be another one (on macOS: Apple's /usr/bin/python3, which may stop at
# "agree to the Xcode license" or "install the command line tools" with nobody seeing the message).
PYTHON="$(python3 -c 'import sys; print(sys.executable)')"
chmod +x "$ENTRY"
VERSION="$(sed -n 's/^__version__ = "\(.*\)"/\1/p' "$HERE/ervin_dev_tools/__init__.py")"

remove_commands() {
  rm -f "$BIN/ervin-dev-tools" "$BIN/edt"
}

add_commands() {
  mkdir -p "$BIN"
  for name in ervin-dev-tools edt; do
    printf '#!/bin/sh\nexec "%s" "%s" "$@"\n' "$PYTHON" "$ENTRY" >"$BIN/$name"
    chmod +x "$BIN/$name"
  done
  case ":$PATH:" in
    *":$BIN:"*) echo "Terminal: ervin-dev-tools [folder]  or  edt [folder]" ;;
    *) echo "Terminal: $BIN/edt [folder]  (add $BIN to PATH to type only edt)" ;;
  esac
}

if [ "$(uname -s)" = Darwin ]; then
  APP="$HOME/Applications/Ervin Dev Tools.app"
  if [ "${1:-}" = --remove ]; then
    rm -rf "$APP"
    remove_commands
    echo "Removed $APP and the commands."
    exit 0
  fi
  case "$HERE/" in
    "$HOME/Desktop/"* | "$HOME/Documents/"* | "$HOME/Downloads/"*)
      echo "Note: this folder is in Desktop, Documents or Downloads, so macOS will ask whether Ervin Dev Tools may read"
      echo "      it. Answer Allow, or move the folder (e.g. to ~/ervin-dev-tools) and run ./install.sh again."
      ;;
  esac
  mkdir -p "$APP/Contents/MacOS" "$HOME/Library/Logs"
  cat >"$APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>Ervin Dev Tools</string>
  <key>CFBundleDisplayName</key><string>Ervin Dev Tools</string>
  <key>CFBundleIdentifier</key><string>io.github.ahmedturbe.ervin-dev-tools</string>
  <key>CFBundleExecutable</key><string>ervin-dev-tools</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>$VERSION</string>
  <key>LSMinimumSystemVersion</key><string>11.0</string>
  <key>LSUIElement</key><true/>
  <!-- The executable is a script, so macOS can't read its CPU type from it: without these, an Apple silicon Mac
       may ask to install Rosetta first or run Python as Intel code. -->
  <key>LSArchitecturePriority</key><array><string>arm64</string><string>x86_64</string></array>
  <key>LSRequiresNativeExecution</key><true/>
</dict></plist>
PLIST
  # Output goes to a log, so a failed start can be read (Console app, or: cat ~/Library/Logs/ervin-dev-tools.log).
  printf '#!/bin/bash\nexec "%s" "%s" "$@" >>"$HOME/Library/Logs/ervin-dev-tools.log" 2>&1\n' "$PYTHON" "$ENTRY" \
    >"$APP/Contents/MacOS/ervin-dev-tools"
  chmod +x "$APP/Contents/MacOS/ervin-dev-tools"
  add_commands
  echo "Launcher: $APP (also in Spotlight and Launchpad as \"Ervin Dev Tools\")"
  echo "If it doesn't open: cat ~/Library/Logs/ervin-dev-tools.log"
else
  DESKTOP_FILE="$HOME/.local/share/applications/ervin-dev-tools.desktop"
  DESKTOP_DIR="$(xdg-user-dir DESKTOP 2>/dev/null || echo "$HOME/Desktop")"
  if [ "${1:-}" = --remove ]; then
    rm -f "$DESKTOP_FILE" "$DESKTOP_DIR/ervin-dev-tools.desktop"
    remove_commands
    echo "Removed the launchers and the commands."
    exit 0
  fi
  ENTRY_TEXT="[Desktop Entry]
Type=Application
Name=Ervin Dev Tools
GenericName=Developer tools
Comment=Containers, databases, phones and emulators of any project folder
Exec=\"$PYTHON\" \"$ENTRY\" %f
Icon=$ICON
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
  update-desktop-database "$HOME/.local/share/applications" 2>/dev/null || true
  add_commands
  echo "Launcher: \"Ervin Dev Tools\" in the app menu and on the desktop; a folder's right-click \"Open With\" lists it too."
fi
if [ "${1:-}" = --no-open ]; then
  echo "Open it from the launcher; + adds a project folder."
  exit 0
fi
echo "Opening Ervin Dev Tools… (next time: the launcher; + adds another project folder)"
if [ "$(uname -s)" = Darwin ]; then
  open "$APP"
else
  nohup "$PYTHON" "$ENTRY" >/dev/null 2>&1 &
fi
