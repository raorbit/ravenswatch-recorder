package fsm

import (
	"io"
	"log/slog"

	"github.com/raorbit/ravenswatch-recorder/internal/game"
)

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// frameBuilder keeps synthetic frames readable: each test varies only what it cares about, and the
// defaults model a first chapter being played.
type frameBuilder struct{ f game.Frame }

func frame() *frameBuilder {
	return &frameBuilder{f: game.Frame{
		State:   game.StateInRun,
		Level:   "Map_Dark_Hills_LiveOps_Update5",
		Chapter: 1,
	}}
}

func (b *frameBuilder) wall(v int64) *frameBuilder       { b.f.WallClockMillis = v; return b }
func (b *frameBuilder) mono(v int64) *frameBuilder       { b.f.MonotonicNanos = v; return b }
func (b *frameBuilder) state(v game.State) *frameBuilder { b.f.State = v; return b }
func (b *frameBuilder) paused(v bool) *frameBuilder      { b.f.Paused = v; return b }
func (b *frameBuilder) runID(v int64) *frameBuilder      { b.f.RunID = v; return b }
func (b *frameBuilder) chapter(v int) *frameBuilder      { b.f.Chapter = v; return b }
func (b *frameBuilder) level(v string) *frameBuilder     { b.f.Level = v; return b }

func (b *frameBuilder) build() game.Frame { return b.f }

func playingFrame() game.Frame { return frame().build() }
func loadingFrame() game.Frame { return frame().state(game.StateLoading).build() }

// runOverFrame has no run in it, as one from the lobby doesn't.
func runOverFrame() game.Frame { return game.Frame{State: game.StateRunOver} }
