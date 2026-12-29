package fsm

import (
	"testing"

	"github.com/raorbit/ravenswatch-recorder/internal/game"
)

func newAfterRunFixture(t *testing.T) *fixture {
	f := newFixture(t)
	f.machine.afterRun = afterRunNanos
	f.machine.OnFrame(frame().runID(7).build())
	f.advanceSeconds(600)
	f.machine.OnFrame(frame().runID(7).build())
	f.machine.OnFrame(runOverFrame())
	f.wantState(StateRecording)
	f.wantStops(0)
	return f
}

func lobbyFrame() game.Frame { return game.Frame{State: game.StateLobby} }

func TestTheRecordingGoesOnForTheScoreboard(t *testing.T) {
	f := newAfterRunFixture(t)
	f.advanceSeconds(60)
	f.machine.OnFrame(lobbyFrame())
	f.advanceSeconds(59)
	f.machine.OnFrame(lobbyFrame())
	f.wantState(StateRecording)
	f.advanceSeconds(1)
	f.machine.OnFrame(lobbyFrame())
	f.wantState(StateIdle)
	f.wantStops(1)
	rows := f.matches()
	if len(rows) != 1 || *rows[0].DurationS != 720 || *rows[0].RunID != 7 {
		t.Fatalf("rows = %+v", rows)
	}
	f.machine.OnFrame(lobbyFrame())
	f.wantStarts(1)
}

// The next run's first chapter has the same number as the last one's and no seed yet.
func TestTheNextRunCutsTheScoreboardShort(t *testing.T) {
	f := newAfterRunFixture(t)
	f.advanceSeconds(10)
	f.machine.OnFrame(loadingFrame())
	f.wantState(StateRecording)
	f.wantStops(1)
	f.wantStarts(2)
	if rows := f.matches(); len(rows) != 1 || *rows[0].DurationS != 610 {
		t.Fatalf("rows = %+v", rows)
	}
	f.machine.OnFrame(frame().runID(8).build())
	f.wantStarts(2)
}

func TestTheGameClosingEndsTheRecordingAtOnce(t *testing.T) {
	f := newAfterRunFixture(t)
	f.machine.OnFrame(game.Frame{State: game.StateClosed})
	f.wantState(StateIdle)
	f.wantStops(1)
}

func TestAShortRunsThumbnailIsTakenAsItEnds(t *testing.T) {
	f := newFixture(t)
	f.machine.afterRun = afterRunNanos
	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(runOverFrame())
	if got := f.thumbs.calls.Load(); got != 1 {
		t.Fatalf("%d thumbnails taken, want 1", got)
	}
	f.advanceSeconds(120)
	f.machine.OnFrame(lobbyFrame())
	if got := f.thumbs.calls.Load(); got != 1 {
		t.Fatalf("%d thumbnails taken, want no other in the lobby", got)
	}
}
