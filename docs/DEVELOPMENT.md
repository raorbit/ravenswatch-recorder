# Development

Needs Go, Node, [Task](https://taskfile.dev) and `wails3`.

```powershell
task fetch         # OBS and ffmpeg, once
task build         # bin\ravenrec.exe
task build:debug   # bin\ravenrec-debug.exe, with a WebView2 debugging port on 9333
task test          # vet, Go tests, and the window's typecheck, tests and lint
```

`ravenrec.exe --dry-run` follows the game and fills the library without starting OBS.

## Releasing

1. Set the new version in `frontend/package.json`, `frontend/package-lock.json` and
   `build/windows/info.json`, and merge it to `main`.
2. Tag that commit `v<version>` and push the tag. The `package` workflow builds the installer, installs,
   updates and uninstalls it on a clean machine, and attaches it to a draft release.
3. Write the notes and publish the draft. Installed copies with automatic updates on
   install it from then on; the rest see it when the user checks.

`task package` builds the same installer locally into `bin\`. It needs [NSIS](https://nsis.sourceforge.io)
on the PATH.

## Trying a build

To try a build without touching the real library, start it with `APPDATA` and `LOCALAPPDATA` pointing at
an empty folder. `gameDir` in `settings.json` can point at a folder with a stand-in for the game: an
`_Logs` folder to write lines into, a `_Save` folder, and an exe named `Ravenswatch.exe`.
