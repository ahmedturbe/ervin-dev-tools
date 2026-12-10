## Install or update

| System | Run in a terminal |
|---|---|
| Linux, macOS | `curl -fsSL https://github.com/ahmedturbe/ervin-dev-tools/releases/latest/download/install.sh \| sh` |
| Windows (PowerShell) | `irm https://github.com/ahmedturbe/ervin-dev-tools/releases/latest/download/install.ps1 \| iex` |

The installer picks the archive for your system, checks it against `SHA256SUMS` and adds the launchers and the
`edt` command. Or download an archive below, unpack it and run `./install.sh` (Windows: `install.cmd`).

| Archive | For |
|---|---|
| `ervin-dev-tools_linux_amd64.tar.gz`, `_linux_arm64` | Linux with the app's own window (WebKitGTK 4.1) |
| `ervin-dev-tools_linux_amd64_headless.tar.gz`, `_arm64_headless` | Linux without WebKitGTK, servers, WSL: the page opens in a browser |
| `ervin-dev-tools_macos_arm64.zip` / `_macos_amd64.zip` | Apple silicon / Intel Macs |
| `ervin-dev-tools_windows_amd64.zip` / `_windows_arm64.zip` | Windows 10 and 11 |

**Not signed with a paid Apple or Microsoft certificate**, so macOS and Windows may warn when the file was downloaded
with a browser. The warning says nothing about what the program does; the install commands above avoid it. See
[Why macOS and Windows may warn](https://github.com/ahmedturbe/ervin-dev-tools#why-macos-and-windows-may-warn-and-why-it-is-safe-to-go-on).
Every file here was built by GitHub Actions from this tag; `SHA256SUMS` lists their checksums.
