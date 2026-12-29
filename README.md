# Ravenswatch Recorder

A local-only Windows app that records every Ravenswatch run automatically and marks its timeline. It
sits in the tray, starts when a run starts, stops shortly after it ends, and keeps one video per run.
It brings its own OBS, so there is nothing to set up in OBS.

It is made from [Dota 2 Recorder](https://github.com/raorbit/dota-recorder) and runs beside it.

## What it does

- **One video per run**, from the first loading screen to the scoreboard, across every chapter. It
  records for 2 minutes after the run ends, or until the next run starts or the game closes.
- **Chapter markers.** Click one to jump to where the chapter starts.
- **A marker key** (F8, changeable) for deaths, bosses or anything else worth finding again. Clicking
  such a marker lands 10 seconds before the key was pressed.
- **Hero, difficulty and result** for each run, filled in once the game saves, a few seconds to a few
  minutes after the run ends.
- **Clips**, cut out of a run in the player.
- **Storage caps.** Past 50 GB (changeable) it deletes unstarred videos: losses first, then the
  oldest, with the last 7 days kept until nothing older is left. The run stays in the list.

## Installing it

```powershell
task fetch     # once: OBS and ffmpeg, about 280 MB, checksum-verified
task build     # makes bin\ravenrec.exe
task install   # copies it to your Programs folder, adds a Start menu entry and starts it
```

To update, quit it from the tray, then run `task build` and `task install` again.
**Settings → General → Launch at login** starts it hidden in the tray when you sign in.

Recordings go to `Videos\RavenswatchRec`. The library, settings and log are in
`%APPDATA%\ravenswatch-recorder`.

If Windows Firewall asks about OBS, choose **Cancel**: the recorder talks to it on this PC only.

## Naming the heroes

All 13 heroes are named already. If the game adds one, it shows as a number until you name it in
**Settings → Game**, which lists every hero with its runs and wins. Match those to the game's own numbers
and type the name in once: every recording, old and new, then shows it. You can rename any hero there too.

## What it can't know

- **Deaths, revives and bosses** aren't in the game's log, which is why there is a marker key.
- **Difficulty** has been checked for Twilight and Nightmare. Adventure and Darkness are named by their
  place in the game's order.
- **The result of a run** needs the save from before it and the one after it. A run gets none if the app
  wasn't running for both, or if the next run began before the game saved.

## How it knows

The game writes a plain-text log and a save in its install folder. The recorder reads both and changes
neither, and never touches the game's memory. [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) has the details.

Nothing leaves your PC: no account, no telemetry, no server.
