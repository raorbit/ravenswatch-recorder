<#
.SYNOPSIS
Installs the built app for this user, or updates the copy already installed.

.DESCRIPTION
Copies bin\ravenrec.exe with OBS and ffmpeg to %LOCALAPPDATA%\Programs\Ravenswatch Recorder, adds a
Start menu entry and starts the app. Run `task fetch` and `task build` first. The library, settings and
recordings live elsewhere and are never touched. To remove the app, turn off Launch at login, quit it,
and delete that folder and the Start menu entry.
#>
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot
$target = Join-Path $env:LOCALAPPDATA 'Programs\Ravenswatch Recorder'
$link = Join-Path ([Environment]::GetFolderPath('Programs')) 'Ravenswatch Recorder.lnk'

foreach ($needed in 'bin\ravenrec.exe', 'build\obs\obs-portable\bin\64bit\obs64.exe', 'build\ffmpeg\ffmpeg.exe') {
  if (-not (Test-Path (Join-Path $root $needed))) { throw "$needed is missing. Run 'task fetch' and 'task build' first." }
}
if (Get-Process ravenrec -ErrorAction SilentlyContinue) {
  throw 'Ravenswatch Recorder is running. Quit it from the tray first.'
}

# /MIR only inside obs, which holds nothing but the app's read-only copy.
robocopy (Join-Path $root 'build\obs\obs-portable') (Join-Path $target 'obs') /MIR /NFL /NDL /NJH /NJS /NP | Out-Null
if ($LASTEXITCODE -ge 8) { throw "copying OBS failed (robocopy $LASTEXITCODE)" }
New-Item -ItemType Directory -Force (Join-Path $target 'ffmpeg') | Out-Null
Copy-Item (Join-Path $root 'build\ffmpeg\ffmpeg.exe'), (Join-Path $root 'build\ffmpeg\LICENSE') (Join-Path $target 'ffmpeg') -Force
Copy-Item (Join-Path $root 'bin\ravenrec.exe') $target -Force

$shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($link)
$shortcut.TargetPath = Join-Path $target 'ravenrec.exe'
$shortcut.WorkingDirectory = $target
$shortcut.Save()

# Through Explorer, so the app starts as it does from the Start menu, whatever this script runs in.
explorer.exe $link
Write-Host "Installed to $target"
exit 0
