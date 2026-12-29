# Installs (or updates) Rubban for the current user.
#   powershell -ExecutionPolicy Bypass -File .\Install-Rubban.ps1
# Copies the Rubban build from this folder to %USERPROFILE%\Rubban\Rubban-Windows and adds Start menu
# (and optionally desktop) shortcuts. Settings live in %USERPROFILE%\Rubban\Rubban-Data.
# The in-app updater runs this script too, from the update it downloaded (apply-update.ps1).
param(
  [string]$Source = $PSScriptRoot,
  [string]$Destination = (Join-Path $env:USERPROFILE 'Rubban\Rubban-Windows'),
  [switch]$DesktopShortcut,
  [switch]$NoStart,
  # An in-place update (the in-app updater) keeps the shortcuts the user already has.
  [switch]$NoShortcuts
)
$ErrorActionPreference = 'Stop'
$Source = (Resolve-Path -LiteralPath $Source).Path
$Destination = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Destination)
foreach ($file in 'Rubban.exe', 'VERSION') {
  if (-not (Test-Path -LiteralPath (Join-Path $Source $file))) { throw "$file was not found in $Source. Run this script from the extracted Rubban-<version>-Windows-x64 folder." }
}
# A Rubban that is open would come to the front at the end instead of the new version. The in-app
# updater (-NoStart) has waited for it already, and one started again since is no obstacle below.
if (-not $NoStart -and (Get-Process -Name Rubban -ErrorAction SilentlyContinue)) { throw 'Close Rubban before installing.' }

# A Rubban install has Rubban.exe and either the current layout (a VERSION file next to it) or the
# Electron layout of 0.11 and earlier (resources\app\package.json). Updating from 0.11 uses this.
$electron = Test-Path -LiteralPath (Join-Path $Destination 'resources\app\package.json')
function Test-RubbanInstall([string]$Folder) {
  if (-not (Test-Path -LiteralPath (Join-Path $Folder 'Rubban.exe'))) { return $false }
  return (Test-Path -LiteralPath (Join-Path $Folder 'VERSION')) -or $electron
}
if (Test-Path -LiteralPath $Destination) {
  if ((Get-ChildItem -LiteralPath $Destination -Force | Select-Object -First 1) -and -not (Test-RubbanInstall $Destination)) { throw "$Destination is not empty and is not a Rubban install. Choose another -Destination." }
}

# Renames a file. A virus scanner can hold a new file for a moment, so a refusal is tried again.
function Move-File([string]$From, [string]$To) {
  [void][IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($To))
  for ($attempt = 1; $attempt -le 40; $attempt++) {
    try { [IO.File]::Move($From, $To); return } catch { $why = $_.Exception.GetBaseException().Message }
    Start-Sleep -Milliseconds 250
  }
  throw "$From could not be moved: $why"
}

# All files change or none do, and nothing is deleted before the new version is in place. The new files
# are first copied into a folder inside the destination; each then takes its place by renaming, which
# works even for a program that is still running (rubban-cli.exe as the MCP bridge, a kubectl). When one
# file is refused, those already moved go back. Files this build does not bring are left alone: kubectl
# and helm when it has none, the installer's marker and uninstaller, and anything else in the folder.
$swap = Join-Path $Destination ('.update-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$new = Join-Path $swap 'new'
$old = Join-Path $swap 'old'
$moves = @()
try {
  [void][IO.Directory]::CreateDirectory($new)
  # This script is only replaced where an extracted zip already has it.
  $keepScript = Test-Path -LiteralPath (Join-Path $Destination 'Install-Rubban.ps1')
  Get-ChildItem -LiteralPath $Source -Force | Where-Object { $_.Name -notlike '.update-*' -and ($keepScript -or $_.Name -ne 'Install-Rubban.ps1') } | Copy-Item -Destination $new -Recurse -Force
  # An Electron install has its bundled CLIs elsewhere: keep them when this build brings none.
  $oldTools = Join-Path $Destination 'resources\app\tools'
  if (-not (Test-Path -LiteralPath (Join-Path $new 'tools')) -and (Test-Path -LiteralPath $oldTools)) { Copy-Item -LiteralPath $oldTools -Destination (Join-Path $new 'tools') -Recurse }
  # Rubban.exe goes last: until then the previous version still starts.
  $files = @([IO.Directory]::GetFiles($new, '*', 'AllDirectories') | ForEach-Object { $_.Substring($new.Length + 1) } | Sort-Object { $_ -eq 'Rubban.exe' })
  foreach ($file in $files) {
    $place = Join-Path $Destination $file
    if (Test-Path -LiteralPath $place) {
      Move-File $place (Join-Path $old $file)
      $moves += @{ From = $place; To = (Join-Path $old $file) }
    }
    Move-File (Join-Path $new $file) $place
    $moves += @{ From = (Join-Path $new $file); To = $place }
  }
  foreach ($file in $files) {
    if (-not (Test-Path -LiteralPath (Join-Path $Destination $file))) { throw "$file is missing from $Destination." }
  }
} catch {
  $reason = $_.Exception.Message
  $stuck = @()
  [array]::Reverse($moves)
  foreach ($move in $moves) {
    if (Test-Path -LiteralPath $move.To) { try { Move-File $move.To $move.From } catch { $stuck += $move.To } }
  }
  if ($stuck) { throw "$reason These files could not be put back: $($stuck -join ', ')" }
  Remove-Item -LiteralPath $swap -Recurse -Force -ErrorAction SilentlyContinue
  throw "$reason Nothing was changed."
}

# The new version is in place. Now the previous one goes, with the rest of an Electron install and with
# what an earlier update had to leave because it was still running then. A folder of the last hour stays:
# it can belong to an update still at work, when Rubban was started again and handed over a second one.
Remove-Item -LiteralPath $swap -Recurse -Force -ErrorAction SilentlyContinue
$ours = @($files | ForEach-Object { $_.Split('\')[0] })
$hourAgo = (Get-Date).AddHours(-1)
Get-ChildItem -LiteralPath $Destination -Force | Where-Object { if ($_.Name -like '.update-*') { $_.CreationTime -lt $hourAgo } else { $electron -and $ours -notcontains $_.Name } } | Remove-Item -Recurse -Force -ErrorAction SilentlyContinue

$data = Join-Path (Split-Path $Destination -Parent) 'Rubban-Data'

$exe = Join-Path $Destination 'Rubban.exe'
$programs = [Environment]::GetFolderPath('Programs')
$desktop = [Environment]::GetFolderPath('Desktop')
$shell = New-Object -ComObject WScript.Shell
$targets = @(Join-Path $programs 'Rubban.lnk')
if ($DesktopShortcut) { $targets += Join-Path $desktop 'Rubban.lnk' }
if ($NoShortcuts) { $targets = @() }
foreach ($link in $targets) {
  $shortcut = $shell.CreateShortcut($link)
  $shortcut.TargetPath = $exe
  $shortcut.WorkingDirectory = $Destination
  $shortcut.IconLocation = "$exe,0"
  $shortcut.Description = 'Rubban Kubernetes workbench'
  $shortcut.Save()
}

$version = (Get-Content -LiteralPath (Join-Path $Destination 'VERSION') -Raw).Trim()
Write-Host "Rubban $version installed to $Destination (settings: $data)"
if (-not $NoStart) { Start-Process $exe }
