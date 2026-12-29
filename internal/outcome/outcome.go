// Package outcome finds out how each recorded run went. The log never says, but the game's save counts
// every hero's runs, wins and losses, and is written when the player is back in the lobby, seconds to
// minutes after the run. The counts from before a run against those after it give the hero and the
// result. A recording may be stored before or after that, and never waits for it.
package outcome

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/raorbit/ravenswatch-recorder/internal/game"
	"github.com/raorbit/ravenswatch-recorder/internal/store"
)

const (
	pollEvery = 500 * time.Millisecond

	// settle is how long a save must have stood still before it is read, so one being written isn't.
	settle = time.Second

	saveDir      = "_Save"
	maxSaveBytes = 16 << 20
)

// Publisher sends an event to the open windows.
type Publisher interface {
	Publish(event string, payload map[string]any)
}

// Options wires a Watcher.
type Options struct {
	Store     *store.Store
	Dir       func() string // the game's folder, blank while it isn't known
	Publisher Publisher
	Logger    *slog.Logger
}

// stamp tells one version of a save from the next.
type stamp struct {
	modified time.Time
	size     int64
}

// Watcher follows the saves and writes each run's outcome to its recordings.
type Watcher struct {
	opts Options
	log  *slog.Logger

	mu sync.Mutex
	// profiles are the last readable version of each save, the "before" of the next comparison.
	profiles map[string]game.Profile
	stamps   map[string]stamp
	// runID is the latest run the log named, and over whether it has ended. outcome is its outcome once
	// a save has told it.
	runID   int64
	over    bool
	outcome *game.Outcome
	// lastRunID and lastOutcome are the run before that. Its recording goes on after the run, so it can
	// still be waiting to be stored when the next run begins.
	lastRunID   int64
	lastOutcome *game.Outcome
}

// New returns a Watcher. Feed it frames through OnFrame and start it with Run.
func New(opts Options) *Watcher {
	return &Watcher{opts: opts, log: opts.Logger, profiles: map[string]game.Profile{}, stamps: map[string]stamp{}}
}

// OnFrame keeps track of which run a changed save would be about.
func (w *Watcher) OnFrame(frame game.Frame) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch frame.State {
	case game.StateRunOver, game.StateLobby, game.StateClosed:
		w.over = w.runID != 0
	case game.StateLoading:
		// A first chapter loading is a new run, whose seed isn't known yet. If it ends before it is, its
		// save must not be read as the last run's.
		if frame.Chapter == 1 {
			w.beginRun(0)
		}
	case game.StateInRun:
		if frame.RunID == 0 || frame.RunID == w.runID {
			return
		}
		w.beginRun(frame.RunID)
		// Whatever an earlier run's save would have said, it has said by now.
		if _, err := w.opts.Store.GiveUpOnOutcomes(context.Background(), frame.RunID); err != nil {
			w.log.Warn("outcome: could not close the recordings with no outcome", "err", err)
		}
	}
}

// beginRun moves on to a new run, whose seed is 0 until it is known.
func (w *Watcher) beginRun(runID int64) {
	if w.outcome != nil {
		w.lastRunID, w.lastOutcome = w.runID, w.outcome
	}
	w.runID, w.over, w.outcome = runID, false, nil
}

// OnRecorded applies an outcome that was known before the recording's row was stored, which is usual:
// the recording goes on for a while after the run, and the game saves in the meantime.
func (w *Watcher) OnRecorded() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.apply(w.lastRunID, w.lastOutcome)
	w.apply(w.runID, w.outcome)
}

// Run polls until ctx is cancelled. The first look only takes stock.
func (w *Watcher) Run(ctx context.Context) {
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		w.poll(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Watcher) poll(now time.Time) {
	dir := strings.TrimSpace(w.opts.Dir())
	if dir == "" {
		return
	}
	paths, _ := filepath.Glob(filepath.Join(dir, saveDir, "Profile_*.ob"))
	for _, path := range paths {
		// The game writes a _Temp copy first and then the save itself.
		if strings.Contains(filepath.Base(path), "_Temp") {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue // being replaced; the next look finds it
		}
		seen := stamp{info.ModTime(), info.Size()}
		w.mu.Lock()
		known := w.stamps[path] == seen
		w.mu.Unlock()
		if known || now.Sub(info.ModTime()) < settle {
			continue
		}
		data, err := game.ReadShared(path, maxSaveBytes)
		if err != nil {
			continue
		}
		w.take(path, seen, data)
	}
}

func (w *Watcher) take(path string, seen stamp, data []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stamps[path] = seen
	after, err := game.ParseProfile(data)
	if err != nil {
		w.log.Warn("outcome: could not read the save", "file", filepath.Base(path), "err", err)
		return
	}
	before, compared := w.profiles[path]
	w.profiles[path] = after
	if !compared {
		w.log.Info("outcome: read the save", "file", filepath.Base(path), "heroes", len(after.Heroes))
		return
	}
	outcome, ok := game.OutcomeBetween(before, after)
	if !ok {
		w.log.Info("outcome: the save changed without telling how one run went", "run", w.runID)
		return
	}
	if w.outcome != nil {
		return
	}
	if w.runID == 0 || !w.over {
		w.log.Info("outcome: the save counts a run this app didn't see end")
		return
	}
	w.log.Info("outcome: the save tells how the run went", "run", w.runID, "result", outcome.Result)
	w.outcome = &outcome
	w.apply(w.runID, w.outcome)
}

func (w *Watcher) apply(runID int64, outcome *game.Outcome) {
	if outcome == nil {
		return
	}
	changed, err := w.opts.Store.ApplyOutcome(context.Background(), runID, store.Outcome{
		Hero:       outcome.Hero,
		HeroSlot:   outcome.HeroSlot,
		Result:     outcome.Result,
		Difficulty: outcome.Difficulty,
	})
	if err != nil {
		w.log.Warn("outcome: could not store the outcome", "run", runID, "err", err)
		return
	}
	if changed > 0 {
		w.opts.Publisher.Publish("match.enriched", map[string]any{"runId": runID})
	}
}

// Heroes returns the totals the save holds, by hero id. With several saves the one written last is
// the player's.
func (w *Watcher) Heroes() map[string]game.Counters {
	w.mu.Lock()
	defer w.mu.Unlock()
	var latest string
	for path := range w.profiles {
		if latest == "" || w.stamps[path].modified.After(w.stamps[latest].modified) {
			latest = path
		}
	}
	out := map[string]game.Counters{}
	for id, counters := range w.profiles[latest].Heroes {
		out[id] = counters
	}
	return out
}
