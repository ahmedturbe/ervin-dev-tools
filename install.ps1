# Adds "Ervin Dev Tools" to the Start menu and the desktop on Windows, plus the `ervin-dev-tools` and `edt` commands,
# then opens it. Only Python 3.9+ is needed.
#   powershell -ExecutionPolicy Bypass -File install.ps1           add the shortcuts and commands, open Ervin Dev Tools
#   powershell -ExecutionPolicy Bypass -File install.ps1 -NoOpen   only add them
#   powershell -ExecutionPolicy Bypass -File install.ps1 -Remove   take them away again (settings and logs stay)
param([switch]$Remove, [switch]$NoOpen)
$ErrorActionPreference = 'Stop'

$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$entry = Join-Path $here 'ervin-dev-tools.py'
$startMenu = Join-Path ([Environment]::GetFolderPath('Programs')) 'Ervin Dev Tools.lnk'
$desktop = Join-Path ([Environment]::GetFolderPath('Desktop')) 'Ervin Dev Tools.lnk'
$bin = Join-Path $env:LOCALAPPDATA 'ervin-dev-tools\bin'

function Set-UserPath([string]$folder, [bool]$add) {
  $current = [Environment]::GetEnvironmentVariable('Path', 'User')
  $parts = @($current -split ';' | Where-Object { $_ -and ($_.TrimEnd('\') -ne $folder.TrimEnd('\')) })
  if ($add) { $parts += $folder }
  [Environment]::SetEnvironmentVariable('Path', ($parts -join ';'), 'User')
}

if ($Remove) {
  Remove-Item -ErrorAction SilentlyContinue $startMenu, $desktop
  Remove-Item -ErrorAction SilentlyContinue -Recurse $bin
  Set-UserPath $bin $false
  Write-Host 'Removed the shortcuts and the commands.'
  exit 0
}

# pythonw runs the tool without a console window; the py launcher finds the newest Python.
$pythonw = $null
$py = Get-Command py -ErrorAction SilentlyContinue
if ($py) {
  $found = & py -3 -c "import sys, os; print(os.path.join(os.path.dirname(sys.executable), 'pythonw.exe'))" 2>$null
  if ($found -and (Test-Path $found)) { $pythonw = $found }
}
if (-not $pythonw) {
  $python = Get-Command python -ErrorAction SilentlyContinue
  # The Microsoft Store "python" placeholder in WindowsApps only opens the Store.
  if ($python -and $python.Source -notlike '*\WindowsApps\*') { $pythonw = Join-Path (Split-Path $python.Source) 'pythonw.exe' }
}
if (-not $pythonw -or -not (Test-Path $pythonw)) {
  Write-Host 'Python 3 is missing: winget install Python.Python.3.13  (then run this again)'
  exit 1
}
$pythonExe = Join-Path (Split-Path $pythonw) 'python.exe'
& $pythonExe -c "import sys; sys.exit(sys.version_info < (3, 9))"
if ($LASTEXITCODE -ne 0) { Write-Host 'Python 3.9 or newer is needed.'; exit 1 }

$shell = New-Object -ComObject WScript.Shell
foreach ($path in @($startMenu, $desktop)) {
  $link = $shell.CreateShortcut($path)
  $link.TargetPath = $pythonw
  $link.Arguments = "`"$entry`""
  $link.WorkingDirectory = $here
  $link.Description = 'Containers, databases, phones and emulators of any project folder'
  $link.Save()
}

# `ervin-dev-tools [folder]` and `edt [folder]` in a terminal.
New-Item -ItemType Directory -Force -Path $bin | Out-Null
foreach ($name in @('ervin-dev-tools', 'edt')) {
  Set-Content -Encoding ASCII -Path (Join-Path $bin "$name.cmd") -Value "@echo off`r`n`"$pythonExe`" `"$entry`" %*"
}
Set-UserPath $bin $true

Write-Host "Shortcuts: Start menu and desktop, 'Ervin Dev Tools'. Commands (in a new terminal): ervin-dev-tools or edt"
Write-Host 'Containers without Docker Desktop: Docker Engine inside WSL 2 (wsl --install, then in Ubuntu: sudo apt install docker.io docker-compose-v2).'
if (-not $NoOpen) {
  Write-Host 'Opening Ervin Dev Tools...'
  Start-Process -FilePath $pythonw -ArgumentList "`"$entry`"" -WorkingDirectory $here
}
