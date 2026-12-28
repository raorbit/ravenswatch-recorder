package game

import (
	"math"
	"sync/atomic"

	"github.com/raorbit/ravenswatch-recorder/internal/clock"
)

// aliveWindowMillis is how recent a look at the running game must be for it to count as connected.
const aliveWindowMillis = 5_000

// Heartbeat tracks when the game was last seen running with its log open.
type Heartbeat struct {
	clock clock.Source
	seen  atomic.Bool
	last  atomic.Int64
}

// NewHeartbeat returns a Heartbeat that has seen nothing.
func NewHeartbeat(clk clock.Source) *Heartbeat {
	return &Heartbeat{clock: clk}
}

// Mark records that the game is running and its log is being followed.
func (h *Heartbeat) Mark() {
	h.last.Store(h.clock.Nanos())
	h.seen.Store(true)
}

// LastFrameAgoMillis returns the milliseconds since the last Mark, or math.MaxInt64 if there's been
// none. It's a monotonic delta, so a wall clock step can't fabricate a silence.
func (h *Heartbeat) LastFrameAgoMillis() int64 {
	if !h.seen.Load() {
		return math.MaxInt64
	}
	return (h.clock.Nanos() - h.last.Load()) / 1_000_000
}

// IsAlive reports whether the game was seen within the liveness window.
func (h *Heartbeat) IsAlive() bool {
	return h.LastFrameAgoMillis() <= aliveWindowMillis
}
