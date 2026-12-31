<#
.SYNOPSIS
Installs the packaged app, starts it, updates it over itself and uninstalls it. For CI only.

.DESCRIPTION
It uses the app's real folders, registry keys and firewall rule, and it ends a running recorder, so it
refuses to run outside CI.
#>
$ErrorActionPreference = 'Stop'
if ($env:CI -ne 'true') { throw 'This installs and uninstalls the real app, so it runs only in CI.' }

$root = Split-Path $PSScriptRoot
$setup = Get-Item (Join-Path $root 'bin\Ravenswatch-Recorder-Setup-*.exe')
$target = Join-Path $env:LOCALAPPDATA 'Programs\Ravenswatch Recorder'
$exe = Join-Path $target 'ravenrec.exe'
$link = Join-Path ([Environment]::GetFolderPath('Programs')) 'Ravenswatch Recorder.lnk'
$data = Join-Path $env:APPDATA 'ravenswatch-recorder'
$rule = 'Ravenswatch Recorder OBS WebSocket'

function Assert-That($what, $condition) {
  if (-not $condition) { throw "failed: $what" }
  Write-Host "ok: $what"
}
function Get-UninstallEntry {
  Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*' |
    Where-Object { $_.PSObject.Properties['DisplayName'] -and $_.DisplayName -eq 'Ravenswatch Recorder' }
}
function Invoke-Setup($path, $arguments) {
  $process = Start-Process $path -ArgumentList $arguments -PassThru
  if (-not $process.WaitForExit(300000)) { throw "$path $arguments is still running after 5 minutes" }
  if ($process.ExitCode -ne 0) { throw "$path $arguments exited with $($process.ExitCode)" }
}
# The window's API answers once the recorder has started: without its token, with a refusal.
function Wait-ForApp {
  foreach ($attempt in 1..60) {
    $client = New-Object Net.Sockets.TcpClient
    try { $client.Connect('127.0.0.1', 3244); return $true } catch { Start-Sleep 1 } finally { $client.Dispose() }
  }
  return $false
}

try {
  Invoke-Setup $setup.FullName '/S'
  foreach ($file in 'ravenrec.exe', 'uninstall.exe', 'LICENSE', 'obs\bin\64bit\obs64.exe', 'ffmpeg\ffmpeg.exe', 'ffmpeg\LICENSE') {
    Assert-That "installed $file" (Test-Path (Join-Path $target $file))
  }
  Assert-That 'the Start menu entry' (Test-Path $link)
  Assert-That 'the Apps entry' ((Get-UninstallEntry).InstallLocation -eq $target)
  Assert-That 'the firewall rule' (Get-NetFirewallRule -DisplayName $rule -ErrorAction SilentlyContinue)

  Start-Process $exe -ArgumentList '--hidden'
  Assert-That 'the app starts' (Wait-ForApp)
  $first = (Get-Process ravenrec).Id

  # What the updater runs, over the running app.
  Invoke-Setup $setup.FullName '/S /UPDATE'
  Assert-That 'the update starts the app again' (Wait-ForApp)
  Assert-That 'as a new process' ((Get-Process ravenrec).Id -ne $first)

  # _?= keeps the uninstaller in place, so it can be waited for. It can't then delete itself.
  Invoke-Setup (Join-Path $target 'uninstall.exe') "/S _?=$target"
  Assert-That 'the uninstall closed the app' (-not (Get-Process ravenrec -ErrorAction SilentlyContinue))
  foreach ($gone in $exe, (Join-Path $target 'obs'), (Join-Path $target 'ffmpeg'), $link) {
    Assert-That "removed $gone" (-not (Test-Path $gone))
  }
  Assert-That 'removed the Apps entry' (-not (Get-UninstallEntry))
  Assert-That 'removed the firewall rule' (-not (Get-NetFirewallRule -DisplayName $rule -ErrorAction SilentlyContinue))
  Assert-That 'kept the library' (Test-Path (Join-Path $data 'ravenswatch-recorder.sqlite'))
} catch {
  Get-ChildItem (Join-Path $data 'log') -File -ErrorAction SilentlyContinue | ForEach-Object { Write-Host "--- $($_.Name)"; Get-Content $_.FullName -Tail 60 }
  throw
}
