# Applies a downloaded Rubban update after Rubban has exited. Started detached by internal/updater:
#   powershell -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File apply-update.ps1 -Zip <zip> -Install <folder> -ProcessId <pid> -Exe <Rubban.exe> -ResultFile <json> -Version <v>
# A build put in place by the installer passes -Setup <Rubban-<v>-Setup.exe> instead of -Zip: the same
# wait, result file and restart, with the installer run silently over the existing install.
# Always starts a Rubban again (the new one, or the old one when something went wrong) and writes result.json.
# This script deletes nothing in the install folder and has nothing to put back there: the update's own
# Install-Rubban.ps1 swaps all files or none, also while a program from the folder is still running.
param(
  [string]$Zip = '',
  [string]$Setup = '',
  [Parameter(Mandatory)][string]$Install,
  [Parameter(Mandatory)][int]$ProcessId,
  [Parameter(Mandatory)][string]$Exe,
  [Parameter(Mandatory)][string]$ResultFile,
  [string]$Version = '',
  [switch]$NoStart
)
$ErrorActionPreference = 'Stop'
if (-not $Zip -and -not $Setup) { throw 'Pass -Zip or -Setup.' }
$work = Split-Path ($(if ($Setup) { $Setup } else { $Zip })) -Parent
$extract = Join-Path $work 'extract'
function Write-Result([bool]$ok, [string]$message) {
  $json = [ordered]@{ ok = $ok; version = $Version; error = $message; installedTo = $Install } | ConvertTo-Json -Compress
  [IO.File]::WriteAllText($ResultFile, $json)
}
$ok = $false; $message = ''
try {
  $deadline = (Get-Date).AddSeconds(60)
  while ((Get-Date) -lt $deadline -and ((Get-Process -Id $ProcessId -ErrorAction SilentlyContinue) -or (Get-Process -Name Rubban -ErrorAction SilentlyContinue | Where-Object { $_.Path -and $_.Path.StartsWith($Install, [StringComparison]::OrdinalIgnoreCase) }))) { Start-Sleep -Milliseconds 250 }
  if (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue) { throw 'Rubban did not close in time.' }
  if ($Setup) {
    $log = Join-Path $work 'setup.log'
    $run = Start-Process -FilePath $Setup -ArgumentList @('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/CLOSEAPPLICATIONS', "/LOG=`"$log`"") -Wait -PassThru
    if ($run.ExitCode -ne 0) { throw "The installer exited with code $($run.ExitCode). See $log." }
    $ok = $true
  } else {
  Remove-Item -LiteralPath $extract -Recurse -Force -ErrorAction SilentlyContinue
  Expand-Archive -LiteralPath $Zip -DestinationPath $extract -Force
  $source = Get-ChildItem -LiteralPath $extract -Recurse -Filter Rubban.exe | Select-Object -First 1
  if (-not $source) { throw 'The update does not contain Rubban.exe.' }
  $sourceDir = $source.DirectoryName
  $installer = Join-Path $sourceDir 'Install-Rubban.ps1'
  if (-not (Test-Path -LiteralPath $installer)) { throw 'The update does not contain Install-Rubban.ps1.' }
  # Updating in place never creates shortcuts: a portable copy must not take over the Start menu
  # entry of an installed Rubban.
  & $installer -Source $sourceDir -Destination $Install -NoStart -NoShortcuts
  $ok = $true
  }
} catch {
  $message = $_.Exception.Message
}
Remove-Item -LiteralPath $extract -Recurse -Force -ErrorAction SilentlyContinue
if ($ok) { Remove-Item -LiteralPath $(if ($Setup) { $Setup } else { $Zip }) -Force -ErrorAction SilentlyContinue }
Write-Result $ok $message
if (-not $NoStart) { Start-Process $Exe }
