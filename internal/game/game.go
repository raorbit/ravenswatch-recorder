// Package game reads what Ravenswatch writes to disk: the log it keeps while it runs, which says when
// a run starts, moves on to the next chapter and ends, and the save, which says afterwards who was
// played and how it went. It only ever reads. Nothing here touches the game's memory or its files.
package game

import (
	"strings"
)

const (
	// Exe is the game's executable.
	Exe = "Ravenswatch.exe"

	// logDirName sits in the game's install folder.
	logDirName = "_Logs"
)

// State is where the game is, as far as recording is concerned.
type State string

const (
	// StateUnknown is before the log has said anything useful. The recorder holds still on it.
	StateUnknown State = "UNKNOWN"
	// StateLobby is hero selection.
	StateLobby State = "LOBBY"
	// StateLoading is a chapter being loaded: the first one of a run, or the next one.
	StateLoading State = "LOADING"
	// StateInRun is a chapter being played.
	StateInRun State = "IN_RUN"
	// StateRunOver is the run having ended, won, lost or left. The scoreboard follows it.
	StateRunOver State = "RUN_OVER"
	// StateClosed is the game having closed, or started over with a new log. Nothing is left to record.
	StateClosed State = "CLOSED"
)

// Frame is one look at the game. WallClockMillis is for storage and display. MonotonicNanos is what
// video offsets are computed from, so a clock step can't move a marker.
type Frame struct {
	WallClockMillis int64
	MonotonicNanos  int64
	State           State
	// RunID is the run's seed. It is 0 until the first chapter has loaded, which is when the game
	// logs it, and the same for every chapter of a run.
	RunID int64
	// Level is the level as the game names it, and Chapter its place in the run from 1.
	Level   string
	Chapter int
	// Paused is always false: the log doesn't say when the game is paused.
	Paused bool
}

// levelNames are the chapters by the part of the level name that stays the same between updates.
var levelNames = []struct{ part, name string }{
	{"Dark_Hills", "Dark Hills"},
	{"Storm_Island", "Storm Island"},
	{"Avalon", "Avalon"},
	{"Baba_Yaga", "Baba Yaga"},
}

// LevelName is a level's name for people. One it doesn't know is tidied up rather than hidden, so a
// chapter a later update adds still gets a usable label.
func LevelName(level string) string {
	for _, known := range levelNames {
		if strings.Contains(level, known.part) {
			return known.name
		}
	}
	name := strings.TrimPrefix(level, "Map_")
	for _, suffix := range []string{"_LiveOps", "_Update"} {
		if at := strings.Index(name, suffix); at > 0 {
			name = name[:at]
		}
	}
	return strings.TrimSpace(strings.ReplaceAll(name, "_", " "))
}
