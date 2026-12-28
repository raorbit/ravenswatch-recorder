package fsm

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/raorbit/ravenswatch-recorder/internal/game"
)

const (
	// silenceThresholdMS is how long the game may go unseen, while recording, before the recording is
	// cut without it. The game closing is normally seen within seconds, so this only catches a reader
	// that got stuck. It tolerates a hitch.
	silenceThresholdMS = 30_000

	watchdogTickEvery    = 5 * time.Second
	orphanRetryTickEvery = 30 * time.Second
)

// watched is what the Watchdog drives on the Machine.
type watched interface {
	SuperviseRecording()
	ReleaseIdleAudio()
	State() State
	ForceFinalize()
	RetryOrphanedStop()
}

// Watchdog force-finalizes a recording whose game is no longer being followed, or OBS would record
// forever and write no row. Each tick also heals a recording OBS stopped writing and lets idle audio go.
type Watchdog struct {
	machine   watched
	heartbeat *game.Heartbeat
	log       *slog.Logger

	tickEvery        time.Duration
	orphanRetryEvery time.Duration
}

// NewWatchdog returns a Watchdog over the machine and the heartbeat.
func NewWatchdog(machine watched, heartbeat *game.Heartbeat, logger *slog.Logger) *Watchdog {
	return &Watchdog{
		machine:          machine,
		heartbeat:        heartbeat,
		log:              logger,
		tickEvery:        watchdogTickEvery,
		orphanRetryEvery: orphanRetryTickEvery,
	}
}

// Tick runs one pass.
func (w *Watchdog) Tick() {
	// First, so a recording OBS stopped writing is healed before the silence check looks at it.
	w.machine.SuperviseRecording()
	w.machine.ReleaseIdleAudio()
	if w.machine.State() != StateRecording {
		return
	}
	if ago := w.heartbeat.LastFrameAgoMillis(); ago >= silenceThresholdMS {
		w.log.Warn("fsm: the game went silent while recording, force-finalizing", "ms", ago)
		w.machine.ForceFinalize()
	}
}

// OrphanRetryTick drives the bounded orphaned-stop retries, a no-op unless finalize retained one.
func (w *Watchdog) OrphanRetryTick() {
	w.machine.RetryOrphanedStop()
}

// Run ticks until ctx is cancelled. The two loops are separate so a slow orphan retry can't delay the
// silence check.
func (w *Watchdog) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { runEvery(ctx, w.tickEvery, w.Tick) })
	wg.Go(func() { runEvery(ctx, w.orphanRetryEvery, w.OrphanRetryTick) })
	wg.Wait()
}

func runEvery(ctx context.Context, every time.Duration, tick func()) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick()
		}
	}
}
