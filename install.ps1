# Installs Ervin Dev Tools on Windows, for this user only (no administrator): the app in %LOCALAPPDATA%, Start menu
# and desktop shortcuts, and the `edt` and `ervin-dev-tools` commands.
#
#   irm https://github.com/ahmedturbe/ervin-dev-tools/releases/latest/download/install.ps1 | iex
#   install.cmd (double-click) or: powershell -ExecutionPolicy Bypass -File install.ps1
#                                       from an unpacked release zip: installs what is next to it
#   ... -File install.ps1 -NoOpen     install without opening the app
#   ... -File install.ps1 -Remove     take the app, shortcuts and commands away (settings and logs stay)
#
# Without the app next to it, the script downloads the newest release for this PC and checks its SHA-256 against
# the release's SHA256SUMS before anything is installed. $env:EDT_VERSION = 'v0.2.0' picks another release;
# $env:EDT_DOWNLOAD_URL = '<folder URL>' takes the archives from elsewhere (tests).
param([switch]$Remove, [switch]$NoOpen)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'  # Invoke-WebRequest is many times slower with its progress bar

$repo = 'ahmedturbe/ervin-dev-tools'
$version = if ($env:EDT_VERSION) { $env:EDT_VERSION } else { 'latest' }
$dest = Join-Path $env:LOCALAPPDATA 'ervin-dev-tools\app'
$edt = Join-Path $dest 'edt.exe'
$edtw = Join-Path $dest 'edtw.exe'
$oldBin = Join-Path $env:LOCALAPPDATA 'ervin-dev-tools\bin'  # the commands of version 0.1
$startMenu = Join-Path ([Environment]::GetFolderPath('Programs')) 'Ervin Dev Tools.lnk'
$desktop = Join-Path ([Environment]::GetFolderPath('Desktop')) 'Ervin Dev Tools.lnk'

function Set-UserPath([string]$folder, [bool]$add) {
  $current = [Environment]::GetEnvironmentVariable('Path', 'User')
  $parts = @($current -split ';' | Where-Object { $_ -and ($_.TrimEnd('\') -ne $folder.TrimEnd('\')) })
  if ($add) { $parts += $folder }
  [Environment]::SetEnvironmentVariable('Path', ($parts -join ';'), 'User')
}

# A running server (also one of an older version) is stopped first: its files are about to be replaced.
# Containers, Metro, dev servers and emulators keep running.
function Stop-Running {
  foreach ($command in @($edt, (Join-Path $oldBin 'edt.cmd'))) {
    if (Test-Path $command) {
      # Windows PowerShell turns a native command's stderr into an error under 'Stop': caught, it only means "not running".
      try { & $command --stop 2>$null | Out-Null } catch { }
      break
    }
  }
  # The window process may take a moment to end and free its file.
  for ($i = 0; $i -lt 20; $i++) {
    $busy = Get-Process -ErrorAction SilentlyContinue -Name edt, edtw | Where-Object { $_.Path -and $_.Path.StartsWith($dest) }
    if (-not $busy) { break }
    Start-Sleep -Milliseconds 250
  }
}

# The work is a function that returns: `exit` would close the PowerShell window of someone who ran `irm ... | iex`.
$scriptPath = $MyInvocation.MyCommand.Path
function Install-ErvinDevTools {
  if ($Remove) {
    Stop-Running
    Remove-Item -ErrorAction SilentlyContinue $startMenu, $desktop
    Remove-Item -ErrorAction SilentlyContinue -Recurse $dest, $oldBin
    Set-UserPath $dest $false
    Set-UserPath $oldBin $false
    Write-Host 'Removed Ervin Dev Tools, its shortcuts and commands. Settings stay in %APPDATA%\ervin-dev-tools.'
    return $true
  }

  # What to install: the unpacked zip next to this script, or a downloaded one ------------------------------------------

  $here = if ($scriptPath) { Split-Path -Parent $scriptPath } else { $null }
  $temp = $null
  if ($here -and (Test-Path (Join-Path $here 'edt.exe'))) {
    $source = $here
  } else {
    $arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') { 'arm64' } else { 'amd64' }
    $asset = "ervin-dev-tools_windows_$arch.zip"
    $temp = Join-Path ([IO.Path]::GetTempPath()) ("edt-install-" + [Guid]::NewGuid())
    New-Item -ItemType Directory -Path $temp | Out-Null
    $base = if ($env:EDT_DOWNLOAD_URL) { $env:EDT_DOWNLOAD_URL } elseif ($version -eq 'latest') { "https://github.com/$repo/releases/latest/download" } else { "https://github.com/$repo/releases/download/$version" }
    Write-Host "Downloading $asset ($version)..."
    foreach ($name in @($asset, 'SHA256SUMS')) {
      try {
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$name" -OutFile (Join-Path $temp $name)
      } catch {
        $gh = Get-Command gh -ErrorAction SilentlyContinue
        $got = $false
        if ($gh) {
          $tag = if ($version -eq 'latest') { @() } else { @($version) }
          try {
            & gh release download @tag --repo $repo --pattern $name --dir $temp --clobber 2>$null
            $got = ($LASTEXITCODE -eq 0)
          } catch { $got = $false }
        }
        if (-not $got) {
          Write-Host "Could not download $name from $base. Check the connection; if the repository is private, sign in first: gh auth login"
          Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $temp
          return $false
        }
      }
    }
    $line = Get-Content (Join-Path $temp 'SHA256SUMS') | Where-Object { $_ -match " $([regex]::Escape($asset))$" } | Select-Object -First 1
    $expected = if ($line) { ($line -split ' ')[0].ToLower() } else { '' }
    $actual = (Get-FileHash -Algorithm SHA256 (Join-Path $temp $asset)).Hash.ToLower()
    if (-not $expected -or $expected -ne $actual) {
      Write-Host 'The download does not match the release''s SHA256SUMS: nothing was installed.'
      Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $temp
      return $false
    }
    Write-Host 'Checksum OK.'
    Expand-Archive -Path (Join-Path $temp $asset) -DestinationPath $temp
    $source = Join-Path $temp 'ervin-dev-tools'
  }

  # Install ------------------------------------------------------------------------------------------------------------

  try {
    Stop-Running
    New-Item -ItemType Directory -Force -Path $dest | Out-Null
    foreach ($name in @('edt.exe', 'edtw.exe', 'icon.ico')) {
      $file = Join-Path $source $name
      Copy-Item -Force $file $dest
      # A file downloaded with a browser carries a "from the internet" mark that makes SmartScreen ask before every
      # start; this copy was checked above or unpacked by you.
      Unblock-File -ErrorAction SilentlyContinue (Join-Path $dest $name)
    }
    Set-Content -Encoding ASCII -Path (Join-Path $dest 'ervin-dev-tools.cmd') -Value "@echo off`r`n`"$edt`" %*"
  } finally {
    if ($temp) { Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $temp }
  }

  $shell = New-Object -ComObject WScript.Shell
  foreach ($path in @($startMenu, $desktop)) {
    $link = $shell.CreateShortcut($path)
    $link.TargetPath = $edtw
    $link.WorkingDirectory = $env:USERPROFILE
    $link.IconLocation = (Join-Path $dest 'icon.ico') + ',0'
    $link.Description = 'Containers, databases, phones and emulators of any project folder'
    $link.Save()
  }
  # The commands of version 0.1 called Python; the app's own folder replaces them on PATH.
  Remove-Item -ErrorAction SilentlyContinue -Recurse $oldBin
  Set-UserPath $oldBin $false
  Set-UserPath $dest $true

  $installed = & $edt --version
  Write-Host "Installed $installed. Shortcuts: Start menu and desktop, 'Ervin Dev Tools'."
  Write-Host 'Commands (in a new terminal): edt [folder]  or  ervin-dev-tools [folder]'
  Write-Host 'Containers without Docker Desktop: Docker Engine inside WSL 2 (wsl --install, then in Ubuntu: sudo apt install docker.io docker-compose-v2).'
  if (-not $NoOpen) {
    Write-Host 'Opening Ervin Dev Tools...'
    Start-Process -FilePath $edtw -WorkingDirectory $env:USERPROFILE
  }
  return $true
}

$ok = Install-ErvinDevTools
if (-not $ok -and $scriptPath) { exit 1 }
