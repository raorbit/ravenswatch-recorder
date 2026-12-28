# Development

Needs Go, Node, [Task](https://taskfile.dev) and `wails3`.

```powershell
task fetch         # OBS and ffmpeg, once
task build         # bin\ravenrec.exe
task build:debug   # bin\ravenrec-debug.exe, with a WebView2 debugging port on 9333
task test          # vet, Go tests, and the window's typecheck, tests and lint
```

`ravenrec.exe --dry-run` follows the game and fills the library without starting OBS.

To try a build without touching the real library, start it with `APPDATA` and `LOCALAPPDATA` pointing at
an empty folder. `gameDir` in `settings.json` can point at a folder with a stand-in for the game: an
`_Logs` folder to write lines into, a `_Save` folder, and an exe named `Ravenswatch.exe`.
