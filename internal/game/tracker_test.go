package game

import (
	"os"
	"strings"
	"testing"
)

type step struct {
	state   State
	chapter int
	name    string
}

// The log of a real session, cut down to the lines about the lobby and the levels: six runs, the
// fifth of two chapters and the last of four.
func TestARealSessionIsReadAsItWasPlayed(t *testing.T) {
	body, err := os.ReadFile("testdata/session.log")
	if err != nil {
		t.Fatal(err)
	}
	track := newTracker()
	type run struct {
		id     int64
		levels []string
	}
	var runs []run
	ended := 0
	for _, line := range strings.Split(string(body), "\n") {
		before := track.state
		if !track.line(strings.TrimRight(line, "\r")) {
			continue
		}
		if track.runID != 0 && track.state == StateInRun {
			if len(runs) == 0 || runs[len(runs)-1].id != track.runID {
				runs = append(runs, run{id: track.runID})
			}
			current := &runs[len(runs)-1]
			if len(current.levels) < track.chapter {
				current.levels = append(current.levels, LevelName(track.level))
			}
		}
		if track.state == StateRunOver && before != StateRunOver {
			ended++
		}
	}
	if len(runs) != 6 || ended != 6 {
		t.Fatalf("%d runs and %d ends, want 6 and 6", len(runs), ended)
	}
	for i, want := range []string{"Dark Hills", "Dark Hills", "Dark Hills", "Dark Hills", "Dark Hills, Storm Island", "Dark Hills, Storm Island, Avalon, Baba Yaga"} {
		if got := strings.Join(runs[i].levels, ", "); got != want {
			t.Errorf("run %d went through %q, want %q", i+1, got, want)
		}
	}
	if track.state != StateLobby {
		t.Errorf("the session ends in %s, want the lobby", track.state)
	}
}

func TestLinesMoveTheRunAlong(t *testing.T) {
	track := newTracker()
	for _, c := range []struct {
		line string
		want step
	}{
		{"00-00-10 INFO     | LevelGs::StateInGame", step{StateUnknown, 0, ""}}, // nothing loaded
		{"00-00-20 INFO     | Seed : 5", step{StateUnknown, 0, ""}},
		{"00-00-24 INFO     | Lobby | Host: false | Enter | StateHeroSelection", step{StateLobby, 0, ""}},
		{"00-01-36 INFO     | LevelGs::StateLoadingResource - Loading level Map_Dark_Hills_LiveOps_Update5.level.ot", step{StateLoading, 1, "Dark Hills"}},
		{"00-01-47 INFO     | LevelGs::StateInGame", step{StateInRun, 1, "Dark Hills"}},
		{"00-01-47 INFO     | Seed : -7", step{StateInRun, 1, "Dark Hills"}},
		{"00-20-00 INFO     | LevelGs::StateSpawnUiTransition", step{StateLoading, 1, "Dark Hills"}},
		{"00-20-02 INFO     | LevelGs::StateLoadingResource - Loading level Map_Storm_Island_LiveOps_Update5.level.ot", step{StateLoading, 2, "Storm Island"}},
		{"00-20-10 INFO     | LevelGs::StateInGame", step{StateInRun, 2, "Storm Island"}},
		{"someone said: LevelGs::StateSpawnUiOut", step{StateInRun, 2, "Storm Island"}},
		{"00-30-00 INFO     | Chat | LevelGs::StateSpawnUiOut", step{StateInRun, 2, "Storm Island"}},
		{"00-30-10 INFO     | LevelGs::StateSpawnUiOut", step{StateRunOver, 2, "Storm Island"}},
		{"100-30-20 INFO     | LevelGs::StateLoadingResource - Loading level Map_Dark_Hills_LiveOps_Update5.level.ot", step{StateLoading, 1, "Dark Hills"}},
	} {
		track.line(c.line)
		if got := (step{track.state, track.chapter, LevelName(track.level)}); got != c.want {
			t.Fatalf("after %q: %+v, want %+v", c.line, got, c.want)
		}
		if track.state == StateRunOver && track.runID != -7 {
			t.Fatalf("the run is %d, want its seed", track.runID)
		}
	}
	if track.runID != 0 {
		t.Fatalf("a new run still carries the last one's seed %d", track.runID)
	}
}

func TestAnUnknownLevelStillGetsAReadableName(t *testing.T) {
	for level, want := range map[string]string{
		"Baba_Yaga_Map_Update3":            "Baba Yaga",
		"Map_Frozen_Marsh_LiveOps_Update6": "Frozen Marsh",
		"":                                 "",
	} {
		if got := LevelName(level); got != want {
			t.Errorf("LevelName(%q) = %q, want %q", level, got, want)
		}
	}
}
