# Architecture

One Go process, `ravenrec.exe`, holds the recorder, the tray icon and, while it is open, a WebView2
window running a React app. OBS and ffmpeg are its children, in a Windows Job Object, so they never
outlive it. OBS runs only while the game does.

```
Ravenswatch ── _Logs\logs_*.txt ──► game.Source ──► frames ──► fsm.Machine ──► OBS (127.0.0.1:4486)
            └─ _Save\Profile_*.ob ─► outcome.Watcher ─► hero, result, difficulty ──► SQLite
F8 ──► hotkey ──► fsm.Machine.AddMarker
window ── REST + WebSocket, per-launch token ──► bridge (127.0.0.1:3244)
```

## The log

The game writes its log live, within a fraction of a second, with no launch option. `internal/game`
follows it. Lines read `HH-MM-SS LEVEL | text`. These are the ones that count:

| Line | Means |
| --- | --- |
| `Lobby \| Host: … \| Enter \| StateHeroSelection` | in the lobby |
| `LevelGs::StateLoadingResource - Loading level <level>.level.ot` | a chapter is loading; the first one starts the recording |
| `LevelGs::StateInGame` | the chapter is being played: a marker |
| `Seed : <number>` | the run's id, the same for all its chapters |
| `LevelGs::StateSpawnUiTransition` | chapter cleared, the next one follows |
| `LevelGs::StateSpawnUiOut` | the run is over; the recording goes on for 2 minutes, for the scoreboard |

Each launch makes a new log. The newest one from before the game started is never followed: its last
lines may describe a run that ended in a crash. An app started mid-run reads the log from the top to
learn where the run is.

`internal/game/testdata/session.log` is a real session of six runs, cut down to these lines. The full
log also holds other players' names and network details, so never commit one whole.

## The save

`Profile_1.ob` is the engine's own binary format. Every record opens with `11 11 BB AA` and a number
for its kind. Two kinds are read:

- **8, a hero:** 16 bytes of id, a flag, the hero's level as a float (8 is the highest seen), then runs,
  wins and losses as 32-bit numbers. Runs can exceed wins plus losses.
- **12, the last run:** a number not understood yet, the difficulty, then the hero's slot. The difficulty
  counts from 0: Adventure, Twilight, Darkness, Nightmare. Twilight and Nightmare have been seen, and the
  first number was 3 on both.

The game saves when the player is back in the lobby. `internal/outcome` compares the counts with those
from before the run. Exactly one hero with exactly one more run gives the outcome; anything else gives
none. It is matched to recordings by the run's seed, so a run split in two by an OBS restart gets it on
both parts.

A hero is stored by id. Names are a setting, so naming one names it in every recording. Known ids are in
`internal/settings/heroes.go`.

This was worked out from one profile and one version of the game (1.06.02.03). An update can change it. A save that
can't be read costs a run its hero and result, never its recording.

## Recording

`internal/fsm` turns frames into recordings. The state is sent again every second, so a start OBS
wasn't ready for is retried. Offsets are measured on a monotonic clock from the moment OBS confirms it
is recording. Every recording is journaled as it runs, and a crash is recovered at the next start. A
recording goes on for 2 minutes after its run (`afterRunNanos`), unless the next run starts or the game
closes first. The lobby doesn't end it, as the log doesn't say when the scoreboard is on screen. A
recording OBS stops writing is healed by restarting OBS, and the rest of the run goes into a second file.
Stopping by hand leaves the rest of that run unrecorded.

Game Capture is pinned to `Ravenswatch:OEngineWndClass:Ravenswatch.exe` (title, window class, exe). OBS
needs all three, though it falls back to the exe alone if the title changes.

## Packages

| Package | Does |
| --- | --- |
| `cmd/ravenrec` | wires everything together |
| `internal/game` | the log, the save, finding the install |
| `internal/outcome` | each run's hero and result |
| `internal/hotkey` | the marker key, taken only while recording |
| `internal/fsm` | the state machine, the journal, crash recovery |
| `internal/obs` | runs and configures OBS |
| `internal/store` | SQLite |
| `internal/bridge` | the window's API |
| `internal/clip`, `internal/retention` | cutting clips; storage caps and archive drives |
| `internal/shell` | tray, window, notifications; only it and `cmd` may import Wails |
| `internal/update` | self-updating from the GitHub releases, only in a copy the installer put there |

## Origin

This is a fork of dota-recorder, with its history. The `upstream` remote points there, with pushing disabled, so
fixes to the shared parts can be cherry-picked. Two things in the code come from that: a recorded run
is called a *match* internally, and comments that mention `0.1.x` mean the first version of the Dota
recorder.

| | Dota recorder | This app |
| --- | --- | --- |
| Data | `%APPDATA%\dota-recorder` | `%APPDATA%\ravenswatch-recorder` |
| Videos | `Videos\Dota2Rec` | `Videos\RavenswatchRec` |
| Window API | 3224 | 3244 |
| OBS control | 4466 | 4486 |
