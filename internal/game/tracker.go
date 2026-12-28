package game

import (
	"regexp"
	"strconv"
	"strings"
)

// The lines that say where a run is. The game writes them to its log without any launch option, as
// "HH-MM-SS LEVEL | text", and within a fraction of a second of the event.
const (
	lobbyMarker      = "| Enter | StateHeroSelection"
	loadingMarker    = "LevelGs::StateLoadingResource - Loading level "
	inGameMarker     = "LevelGs::StateInGame"
	transitionMarker = "LevelGs::StateSpawnUiTransition"
	runOverMarker    = "LevelGs::StateSpawnUiOut"
	seedMarker       = "Seed : "
	levelSuffix      = ".level.ot"
)

var logLine = regexp.MustCompile(`^\d+-\d\d-\d\d \w+[ *]*\| (.*)$`)

// tracker turns log lines into the state of the current run.
type tracker struct {
	state   State
	runID   int64
	level   string
	chapter int
}

func newTracker() tracker { return tracker{state: StateUnknown} }

// line takes one line of the log and reports whether it changed anything a Frame carries.
func (t *tracker) line(raw string) bool {
	match := logLine.FindStringSubmatch(raw)
	if match == nil {
		return false
	}
	text := match[1]
	before := *t
	switch {
	case strings.HasPrefix(text, "Lobby |") && strings.HasSuffix(text, lobbyMarker):
		*t = tracker{state: StateLobby}
	case strings.HasPrefix(text, loadingMarker):
		if !t.inRun() {
			*t = tracker{}
		}
		t.state = StateLoading
		t.level = strings.TrimSuffix(strings.TrimSpace(text[len(loadingMarker):]), levelSuffix)
		t.chapter++
	case text == inGameMarker:
		// Without a level loaded first there is no run to be in.
		if t.state == StateLoading {
			t.state = StateInRun
		}
	case strings.HasPrefix(text, seedMarker):
		// Other parts of the game could log a seed of their own, so only a run's is taken.
		if seed, err := strconv.ParseInt(strings.TrimSpace(text[len(seedMarker):]), 10, 64); err == nil && t.state == StateInRun {
			t.runID = seed
		}
	case text == transitionMarker:
		if t.state == StateInRun {
			t.state = StateLoading
		}
	case text == runOverMarker:
		if t.inRun() {
			t.state = StateRunOver
		}
	}
	return *t != before
}

func (t *tracker) inRun() bool { return t.state == StateLoading || t.state == StateInRun }

func (t *tracker) frame(wallMillis, monotonicNanos int64) Frame {
	return Frame{
		WallClockMillis: wallMillis,
		MonotonicNanos:  monotonicNanos,
		State:           t.state,
		RunID:           t.runID,
		Level:           t.level,
		Chapter:         t.chapter,
	}
}
