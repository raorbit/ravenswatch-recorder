package outcome

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/raorbit/ravenswatch-recorder/internal/game"
	"github.com/raorbit/ravenswatch-recorder/internal/store"
)

type events struct{ names []string }

func (e *events) Publish(name string, _ map[string]any) { e.names = append(e.names, name) }

type rig struct {
	t       *testing.T
	dir     string
	store   *store.Store
	events  *events
	watcher *Watcher
	age     time.Duration
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := store.OpenMigrated(context.Background(), filepath.Join(dir, "db.sqlite"), logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := os.MkdirAll(filepath.Join(dir, saveDir), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, dir: dir, store: db, events: &events{}, age: time.Hour}
	r.watcher = New(Options{Store: db, Dir: func() string { return dir }, Publisher: r.events, Logger: logger})
	return r
}

const hero = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"

// save writes a save where the one hero has these totals, played on Nightmare from slot 6.
func (r *rig) save(runs, wins, losses uint32) {
	r.t.Helper()
	mark := []byte{0x11, 0x11, 0xbb, 0xaa}
	id, _ := hex.DecodeString(hero)
	data := append([]byte{}, mark...)
	data = append(binary.LittleEndian.AppendUint32(data, 8), id...)
	for _, v := range []uint32{1, 0x41000000, runs, wins, losses} {
		data = binary.LittleEndian.AppendUint32(data, v)
	}
	data = append(data, mark...)
	for _, v := range []uint32{12, 3, 3, 6} {
		data = binary.LittleEndian.AppendUint32(data, v)
	}
	path := filepath.Join(r.dir, saveDir, "Profile_1.ob")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		r.t.Fatal(err)
	}
	// Each save is newer than the last, and all of them long settled.
	r.age -= time.Minute
	stamp := time.Now().Add(-r.age)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		r.t.Fatal(err)
	}
	r.watcher.poll(time.Now())
}

func (r *rig) frame(state game.State, run int64, chapter int) {
	r.watcher.OnFrame(game.Frame{State: state, RunID: run, Chapter: chapter})
}

func (r *rig) play(run int64) {
	r.frame(game.StateLoading, 0, 1)
	r.frame(game.StateInRun, run, 1)
	r.frame(game.StateRunOver, run, 1)
}

func (r *rig) record(run int64) int64 {
	r.t.Helper()
	id, err := r.store.InsertMatch(context.Background(), store.NewMatch{RunID: &run, CreatedAt: 1})
	if err != nil {
		r.t.Fatal(err)
	}
	r.watcher.OnRecorded()
	return id
}

func (r *rig) row(id int64) store.Match {
	r.t.Helper()
	row, err := r.store.FindMatch(context.Background(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return row
}

func TestTheSaveAfterARunGivesItsRecordingTheOutcome(t *testing.T) {
	r := newRig(t)
	r.save(10, 1, 9)
	r.play(7)
	first, second := r.record(7), r.record(7) // OBS restarted halfway
	r.save(11, 2, 9)
	for _, id := range []int64{first, second} {
		row := r.row(id)
		if row.Hero != hero || row.Result != "win" || row.EnrichmentState != "enriched" || *row.Difficulty != 3 || *row.HeroSlot != 6 {
			t.Fatalf("row %+v", row)
		}
	}
	if len(r.events.names) != 1 || r.events.names[0] != "match.enriched" {
		t.Fatalf("events %v", r.events.names)
	}
}

func TestAnOutcomeKnownBeforeTheRecordingIsStoredStillReachesIt(t *testing.T) {
	r := newRig(t)
	r.save(10, 1, 9)
	r.play(7)
	r.save(11, 1, 10)
	if row := r.row(r.record(7)); row.Result != "loss" {
		t.Fatalf("row %+v", row)
	}
}

func TestARunWithNoSeedNeverTakesTheLastRunsPlace(t *testing.T) {
	r := newRig(t)
	r.save(10, 1, 9)
	r.play(7)
	earlier := r.record(7)
	r.frame(game.StateLoading, 0, 1) // quit while the first chapter loaded
	r.frame(game.StateRunOver, 0, 1)
	r.save(11, 1, 10)
	if row := r.row(earlier); row.Result != "" || row.EnrichmentState != "pending" {
		t.Fatalf("the earlier run took another's outcome: %+v", row)
	}
}

func TestTheNextRunClosesARecordingWhoseOutcomeNeverCame(t *testing.T) {
	r := newRig(t)
	r.save(10, 1, 9)
	r.play(7)
	first := r.record(7)
	r.play(8)
	if row := r.row(first); row.EnrichmentState != "failed" {
		t.Fatalf("row %+v", row)
	}
	second := r.record(8)
	r.save(12, 1, 11) // both runs at once: no telling them apart
	if row := r.row(second); row.Result != "" {
		t.Fatalf("a save covering two runs was pinned on one: %+v", row)
	}
}

func TestASaveStillBeingWrittenIsLeftForTheNextLook(t *testing.T) {
	r := newRig(t)
	r.save(10, 1, 9)
	r.play(7)
	id := r.record(7)
	path := filepath.Join(r.dir, saveDir, "Profile_1.ob")
	if err := os.WriteFile(path, []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.watcher.poll(time.Now())
	r.save(11, 2, 9)
	if row := r.row(id); row.Result != "win" {
		t.Fatalf("row %+v", row)
	}
}

// A recording goes on after its run, so the next run can be what ends it.
func TestARecordingStoredAsTheNextRunLoadsStillGetsItsOutcome(t *testing.T) {
	r := newRig(t)
	r.save(10, 1, 9)
	r.play(7)
	r.save(11, 2, 9)
	r.frame(game.StateLoading, 0, 1)
	r.frame(game.StateLoading, 0, 1)
	id := r.record(7)
	r.frame(game.StateInRun, 8, 1)
	if row := r.row(id); row.Result != "win" || row.EnrichmentState != "enriched" {
		t.Fatalf("row %+v", row)
	}
}
