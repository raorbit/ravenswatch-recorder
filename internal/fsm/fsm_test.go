package fsm

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/raorbit/ravenswatch-recorder/internal/clock"
	"github.com/raorbit/ravenswatch-recorder/internal/game"
	"github.com/raorbit/ravenswatch-recorder/internal/store"
)

func wallNow() int64 { return time.Now().UnixMilli() }

func TestARunAlreadyBeingPlayedIsAValidEntry(t *testing.T) {
	f := newFixture(t)

	f.machine.OnFrame(playingFrame())

	f.wantState(StateRecording)
	f.wantStarts(1)
}

// Idle OBS holds no audio captures, so the start has to add them before the readiness gate looks.
func TestStartAttachesTheAudioCapturesBeforeTheReadinessGate(t *testing.T) {
	f := newFixture(t)
	f.obs.readyNeedsAudio = true

	f.machine.OnFrame(playingFrame())

	if !f.obs.audioAttached {
		t.Error("audio was not attached")
	}
	f.wantState(StateRecording)
}

func TestReleaseIdleAudioOnlyWhileNothingRecords(t *testing.T) {
	f := newFixture(t)

	f.machine.ReleaseIdleAudio()
	if f.obs.detachCalls != 1 {
		t.Fatalf("idle: detach calls = %d, want 1", f.obs.detachCalls)
	}

	f.machine.OnFrame(playingFrame())
	f.machine.ReleaseIdleAudio()
	if f.obs.detachCalls != 1 {
		t.Fatalf("recording: detach calls = %d, want the captures kept", f.obs.detachCalls)
	}

	f.machine.OnFrame(runOverFrame())
	f.obs.recording = true // an output the machine no longer tracks, e.g. started by hand in OBS
	f.machine.ReleaseIdleAudio()
	if f.obs.detachCalls != 1 {
		t.Fatalf("OBS still recording: detach calls = %d, want the captures kept", f.obs.detachCalls)
	}
}

// During the blocking start OBS isn't recording yet, so a non-idle state is what keeps the updater
// from tearing OBS down mid-arm.
func TestArmingReportsArmedDuringTheBlockingStart(t *testing.T) {
	f := newFixture(t)
	var during State
	f.obs.duringStart = func() { during = f.machine.State() }

	f.machine.OnFrame(playingFrame())

	if during != StateArmed {
		t.Fatalf("state during start = %v, want armed", during)
	}
	f.wantState(StateRecording)
}

func TestFailedStartResetsToIdleSoTheNextFrameRetries(t *testing.T) {
	f := newFixture(t)
	f.obs.startFails = true

	f.machine.OnFrame(playingFrame())

	f.wantState(StateIdle)
	f.wantStarts(1)
}

// OnFrame no-ops on armed, so anything escaping the start must still un-arm, or recording silently
// dies for the session and the updater reads busy forever.
func TestFailedStartWithAnUnexpectedErrorAlsoResetsToIdle(t *testing.T) {
	f := newFixture(t)
	f.obs.startFailsRaw = true

	f.machine.OnFrame(playingFrame())

	f.wantState(StateIdle)
	f.wantStarts(1)
}

func TestPanicDuringTheStartAlsoResetsToIdle(t *testing.T) {
	f := newFixture(t)
	f.obs.startPanics = true

	f.machine.OnFrame(playingFrame())

	f.wantState(StateIdle)
	f.wantStarts(1)
}

// A finalize that gave up leaves OBS writing with the machine idle, and ForceFinalize is a no-op
// there. Without this the stop button the user sees couldn't actually stop OBS.
func TestStopOrphanedRecordingWhileIdleWithOBSStillRecordingStopsIt(t *testing.T) {
	f := newFixture(t)
	f.obs.recording = true

	if !f.machine.StopOrphanedRecording() {
		t.Fatal("expected the output to be stopped")
	}

	f.wantStops(1)
	if f.obs.recording {
		t.Error("OBS is still recording")
	}
}

func TestStopOrphanedRecordingIsANoOpWhileRecordingNormally(t *testing.T) {
	f := newFixture(t)
	f.machine.OnFrame(playingFrame())

	if f.machine.StopOrphanedRecording() {
		t.Fatal("a tracked recording is the machine's to finalize")
	}

	f.wantStops(0)
	f.wantState(StateRecording)
}

func TestStopOrphanedRecordingIsANoOpWhenOBSIsNotRecording(t *testing.T) {
	f := newFixture(t)

	if f.machine.StopOrphanedRecording() {
		t.Fatal("nothing to stop")
	}
	f.wantStops(0)
}

func TestStopOrphanedRecordingReportsFalseWhenTheStopFails(t *testing.T) {
	f := newFixture(t)
	f.obs.recording = true
	f.obs.stopFailsHard = true

	if f.machine.StopOrphanedRecording() {
		t.Fatal("the failed stop must be reported as not stopped")
	}
	if !f.obs.recording {
		t.Error("OBS should still be recording")
	}
}

func TestTheFirstChapterLoadingStartsTheRecording(t *testing.T) {
	f := newFixture(t)

	f.machine.OnFrame(frame().state(game.StateLoading).build())

	f.wantState(StateRecording)
	f.wantStarts(1)
}

func TestDuplicateFramesStartExactlyOnce(t *testing.T) {
	f := newFixture(t)

	for range 3 {
		f.machine.OnFrame(playingFrame())
	}

	f.wantStarts(1)
	f.wantState(StateRecording)
}

// The state is sent again every second. Repeats are all the same run.
func TestRepeatedLoadingFramesDoNotRoll(t *testing.T) {
	f := newFixture(t)
	draft := frame().state(game.StateLoading).build()

	f.machine.OnFrame(draft)
	for range 10 {
		f.machine.OnFrame(draft)
	}
	for range 6 {
		f.machine.OnFrame(frame().state(game.StateLoading).build())
	}

	f.wantStarts(1)
	f.wantStops(0)
	if rows := f.matches(); len(rows) != 0 {
		t.Fatalf("rows = %d, want none", len(rows))
	}
	f.wantState(StateRecording)
}

// The game logs the seed only once the first chapter has loaded, well into the recording.
func TestTheSeedArrivingLateBelongsToTheSameRecording(t *testing.T) {
	f := newFixture(t)
	f.machine.OnFrame(frame().state(game.StateLoading).build())
	f.wantState(StateRecording)

	f.machine.OnFrame(frame().runID(111).state(game.StateLoading).build())
	f.machine.OnFrame(frame().runID(111).build())

	f.wantStops(0)
	f.wantStarts(1)
	if f.machine.session.runID != 111 {
		t.Fatalf("run id = %d", f.machine.session.runID)
	}
}

func TestARunIsOneRecordingWithAMarkerForEachChapter(t *testing.T) {
	f := newFixture(t)
	at := func(seconds int64, b *frameBuilder) { f.machine.OnFrame(b.mono(anchorNanos + seconds*1e9).build()) }
	at(0, frame().state(game.StateLoading))
	at(10, frame().runID(42))
	at(11, frame().runID(42))
	at(60, frame().runID(42).state(game.StateLoading))
	at(62, frame().runID(42).state(game.StateLoading).chapter(2).level("Map_Storm_Island_LiveOps_Update5"))
	at(70, frame().runID(42).chapter(2).level("Map_Storm_Island_LiveOps_Update5"))
	f.advanceSeconds(100)
	f.machine.OnFrame(runOverFrame())

	f.wantState(StateIdle)
	f.wantStarts(1)
	f.wantStops(1)
	rows := f.matches()
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if *row.RunID != 42 || *row.Chapter != 2 || row.Level != "Map_Storm_Island_LiveOps_Update5" || *row.DurationS != 100 ||
		row.VideoPath != `C:\videos\match.mkv` || row.EnrichmentState != "pending" {
		t.Fatalf("row = %+v", row)
	}
	markers := f.markers(row.ID)
	if len(markers) != 2 || markers[0].Label != "Dark Hills" || markers[0].VideoOffsetS != 10 ||
		markers[1].Label != "Storm Island" || markers[1].VideoOffsetS != 70 {
		t.Fatalf("markers = %+v", markers)
	}

	// A screenshot after the scene goes idle is black, so the thumbnail must come first.
	if f.thumbs.calls.Load() != 1 {
		t.Fatalf("thumbnail calls = %d", f.thumbs.calls.Load())
	}
	if f.thumbs.atSeq.Load() >= f.obs.stoppedAtSeq {
		t.Error("the thumbnail must be captured before the stop")
	}
	if f.events.count("match.recorded") != 1 {
		t.Errorf("match.recorded events = %d", f.events.count("match.recorded"))
	}
}

func TestARecordingThatBeginsMidChapterSaysWhereItIs(t *testing.T) {
	f := newFixture(t)
	f.machine.OnFrame(frame().chapter(3).level("Map_Avalon_LiveOps_Update5").mono(anchorNanos).build())
	f.machine.OnFrame(runOverFrame())
	if markers := f.markers(f.matches()[0].ID); len(markers) != 1 || markers[0].Label != "Avalon" || markers[0].VideoOffsetS != 0 {
		t.Fatalf("markers = %+v", markers)
	}
}

func TestTheLobbyEndsARecordingToo(t *testing.T) {
	f := newFixture(t)
	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(game.Frame{State: game.StateLobby})
	f.wantState(StateIdle)
	f.wantStops(1)
}

// The end of a run can be missed. The next run must still get a recording of its own.
func TestAnotherRunWhileRecordingFinalizesAndStartsAgain(t *testing.T) {
	for name, next := range map[string]game.Frame{
		"another seed":        frame().runID(222).build(),
		"back to chapter one": loadingFrame(),
		"both":                frame().runID(222).build(),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.machine.OnFrame(frame().runID(111).chapter(2).build())
			f.machine.OnFrame(next)
			f.wantState(StateRecording)
			f.wantStops(1)
			f.wantStarts(2)
			if rows := f.matches(); len(rows) != 1 || *rows[0].RunID != 111 {
				t.Fatalf("rows = %+v", rows)
			}
			if got := f.machine.session.runID; got != next.RunID {
				t.Fatalf("the new recording's run is %d, want %d", got, next.RunID)
			}
		})
	}
}

func TestTheHotkeyMarksTheMomentWhileRecording(t *testing.T) {
	f := newFixture(t)
	if f.machine.AddMarker() {
		t.Fatal("marked with nothing recording")
	}
	f.machine.OnFrame(loadingFrame())
	f.advanceSeconds(30)
	if !f.machine.AddMarker() {
		t.Fatal("not marked while recording")
	}
	if events := f.events_(f.machine.session.surrogateID); len(events) != 1 || events[0].Type != "marker" {
		t.Fatalf("the marker isn't in the journal: %+v", events)
	}
	f.advanceSeconds(30)
	f.machine.OnFrame(runOverFrame())
	markers := f.markers(f.matches()[0].ID)
	if len(markers) != 1 || markers[0].Type != "manual" || markers[0].VideoOffsetS != 30 || markers[0].Source != "hotkey" {
		t.Fatalf("markers = %+v", markers)
	}
}

// The next frame comes a second later. Without the hold it would start recording again.
func TestStoppingByHandLeavesTheRestOfTheRunAlone(t *testing.T) {
	f := newFixture(t)
	f.machine.OnFrame(playingFrame())
	f.machine.StopByUser()
	f.wantState(StateIdle)
	for range 3 {
		f.machine.OnFrame(playingFrame())
	}
	f.machine.OnFrame(frame().chapter(2).build())
	f.wantStarts(1)

	f.machine.OnFrame(runOverFrame())
	f.machine.OnFrame(loadingFrame())
	f.wantState(StateRecording)
	f.wantStarts(2)
}

func TestUnknownStateIsANoOp(t *testing.T) {
	f := newFixture(t)

	f.machine.OnFrame(frame().state(game.StateUnknown).build())
	f.machine.OnFrame(frame().state("SOME_FUTURE_STATE").build())

	f.wantState(StateIdle)
	f.wantStarts(0)
}

func TestOBSDownStaysIdleAndRetriesOnTheNextFrame(t *testing.T) {
	f := newFixture(t)
	f.obs.connected = false

	f.machine.OnFrame(playingFrame())
	f.wantState(StateIdle)
	f.wantStarts(0)

	f.obs.connected = true
	f.machine.OnFrame(playingFrame())
	f.wantState(StateRecording)
	f.wantStarts(1)
}

func TestOBSConnectedButNotReadyStaysIdleAndRetriesWhenReady(t *testing.T) {
	f := newFixture(t)
	f.obs.ready = false

	f.machine.OnFrame(playingFrame())
	f.wantState(StateIdle)
	f.wantStarts(0)

	f.obs.ready = true
	f.machine.OnFrame(playingFrame())
	f.wantState(StateRecording)
	f.wantStarts(1)
}

// run_id isn't unique, so a split run keeps its link on every part and each gets the outcome.
func TestARunThatAlreadyHasARecordingKeepsTheLinkOnBoth(t *testing.T) {
	f := newFixture(t)
	const runID = int64(8873844218)
	existing, err := f.store.InsertMatch(ctx, store.NewMatch{
		RunID:               int64Ptr(runID),
		EnrichmentState:     "enriched",
		Result:              "loss",
		DurationS:           intPtr(600),
		PlayedAt:            int64Ptr(1_000),
		VideoPath:           `C:\videos\first.mkv`,
		CreatedAt:           1_000,
		RecordStartedWallMs: int64Ptr(1_000),
	})
	if err != nil {
		t.Fatal(err)
	}

	f.machine.OnFrame(frame().runID(runID).build())
	f.wantState(StateRecording)
	f.machine.OnFrame(runOverFrame())

	f.wantState(StateIdle)
	rows := f.matches()
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	var fresh store.Match
	for _, row := range rows {
		if *row.RunID != runID {
			t.Fatalf("row lost its match link: %+v", row)
		}
		if row.ID != existing {
			fresh = row
		}
	}
	if fresh.EnrichmentState != "pending" || fresh.VideoPath != `C:\videos\match.mkv` {
		t.Fatalf("fresh = %+v", fresh)
	}
	if f.events.count("match.recorded") != 1 {
		t.Errorf("match.recorded events = %d", f.events.count("match.recorded"))
	}
}

func TestJournalTracksTheSessionAndIsDeletedOnASuccessfulFinalize(t *testing.T) {
	f := newFixture(t)
	f.machine.OnFrame(frame().wall(1_000).state(game.StateLoading).build())

	sessionID := f.machine.session.surrogateID
	sessions := f.unfinished()
	if len(sessions) != 1 || sessions[0].SessionID != sessionID || sessions[0].State != "recording" ||
		*sessions[0].Chapter != 1 || *sessions[0].LastFrameWallMs != 1_000 {
		t.Fatalf("sessions = %+v", sessions)
	}

	f.machine.OnFrame(frame().wall(2_000).paused(true).build())
	f.machine.OnFrame(frame().wall(3_000).paused(false).build())

	events := f.events_(sessionID)
	if len(events) != 3 || events[0].Type != "marker" || events[1].Type != "pause_open" || events[2].Type != "pause_close" {
		t.Fatalf("events = %+v", events)
	}

	f.machine.OnFrame(frame().wall(4_000).state(game.StateRunOver).build())

	if rows := f.matches(); len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}
	if sessions := f.unfinished(); len(sessions) != 0 {
		t.Fatalf("sessions = %+v", sessions)
	}
	if events := f.events_(sessionID); len(events) != 0 {
		t.Fatalf("events = %+v", events)
	}
}

func steppingClock(nanos func(read int) int64, wall func() int64) clock.Source {
	var reads atomic.Int64
	return clock.New(func() int64 { return nanos(int(reads.Add(1) - 1)) }, wall)
}

func TestPersistedAnchorAndMarkerOffsetsUseTheOBSConfirmedStart(t *testing.T) {
	f := newFixture(t)
	confirmedMs := wallNow() - 10_000
	f.obs.nextConfirmedAt = confirmedMs
	machine := f.newMachine(steppingClock(func(read int) int64 {
		if read == 0 {
			return anchorNanos
		}
		return anchorNanos + 8_000_000_000
	}, wallNow))

	machine.OnFrame(frame().wall(confirmedMs - 20_000).mono(anchorNanos).state(game.StateLoading).build())
	// If the offset regressed to the wall clock this would read 13.5, not 3.5.
	machine.OnFrame(frame().wall(confirmedMs + 10_000).mono(anchorNanos + 3_500_000_000).build())
	machine.OnFrame(frame().wall(confirmedMs + 8_000).mono(anchorNanos + 8_000_000_000).state(game.StateRunOver).build())

	row := f.matches()[0]
	if *row.RecordStartedWallMs != confirmedMs {
		t.Errorf("record started = %d, want %d", *row.RecordStartedWallMs, confirmedMs)
	}
	markers := f.markers(row.ID)
	if len(markers) != 1 || markers[0].Type != "chapter" || math.Abs(markers[0].VideoOffsetS-3.5) > 0.001 {
		t.Fatalf("markers = %+v", markers)
	}
}

// A backward NTP step mustn't shrink the stored duration or drag late markers to zero.
func TestFinalizeDurationAndMarkerClampFollowTheMonotonicClock(t *testing.T) {
	f := newFixture(t)
	const anchor = int64(2_000_000_000_000)
	finalize := anchor + 300*1_000_000_000
	backwardWall := wallNow() - 3_600_000
	machine := f.newMachine(steppingClock(func(read int) int64 {
		if read == 0 {
			return anchor
		}
		return finalize
	}, func() int64 { return backwardWall }))

	machine.OnFrame(frame().mono(anchor).state(game.StateLoading).build())
	machine.OnFrame(frame().mono(anchor + 250*1_000_000_000).build())
	machine.OnFrame(runOverFrame())

	row := f.matches()[0]
	if *row.DurationS != 300 {
		t.Errorf("duration = %d, want 300", *row.DurationS)
	}
	markers := f.markers(row.ID)
	if len(markers) != 1 || markers[0].Type != "chapter" || math.Abs(markers[0].VideoOffsetS-250) > 0.001 {
		t.Fatalf("markers = %+v", markers)
	}
}

// duration_s is floored for storage, but flooring the clamp would seek up to a second early.
func TestAMarkerInTheFinalPartialSecondIsNotFlooredByTheDurationClamp(t *testing.T) {
	f := newFixture(t)
	const anchor = int64(2_000_000_000_000)
	finalize := anchor + 300_750_000_000
	machine := f.newMachine(steppingClock(func(read int) int64 {
		if read == 0 {
			return anchor
		}
		return finalize
	}, wallNow))

	machine.OnFrame(frame().mono(anchor).state(game.StateLoading).build())
	machine.OnFrame(frame().mono(anchor + 300_500_000_000).build())
	machine.OnFrame(runOverFrame())

	row := f.matches()[0]
	if *row.DurationS != 300 {
		t.Errorf("duration = %d, want the floored 300", *row.DurationS)
	}
	markers := f.markers(row.ID)
	if len(markers) != 1 || math.Abs(markers[0].VideoOffsetS-300.5) > 0.001 {
		t.Fatalf("markers = %+v", markers)
	}
}

func TestFinalizePersistsTheRealVideoFileSizeForRetention(t *testing.T) {
	f := newFixture(t)
	video := filepath.Join(f.dir, "sized-video.mkv")
	if err := os.WriteFile(video, []byte("pretend obs wrote these bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.obs.savedPath = video

	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(runOverFrame())

	row := f.matches()[0]
	info, _ := os.Stat(video)
	if row.VideoPath != video || *row.FileSizeBytes != info.Size() {
		t.Fatalf("row = %+v", row)
	}
}

// OBS answers the stop and then writes on for a moment, so the size finalize read is short.
func TestTheFileOBSClosesAfterFinalizeCorrectsTheStoredSize(t *testing.T) {
	f := newFixture(t)
	video := filepath.Join(f.dir, "still-closing.mp4")
	if err := os.WriteFile(video, []byte("what obs had written when it answered the stop"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.obs.savedPath = video
	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(runOverFrame())
	early := *f.matches()[0].FileSizeBytes

	file, err := os.OpenFile(video, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(", then the rest of its buffer and the index"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	f.machine.RecordingFileClosed(video)

	info, _ := os.Stat(video)
	if got := *f.matches()[0].FileSizeBytes; got != info.Size() || got <= early {
		t.Fatalf("size = %d, want the closed file's %d, more than the early %d", got, info.Size(), early)
	}
}

func TestAClosedFileThatIsNoRowsVideoChangesNothing(t *testing.T) {
	f := newFixture(t)
	video := filepath.Join(f.dir, "sized-video.mp4")
	if err := os.WriteFile(video, []byte("a recording"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.obs.savedPath = video
	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(runOverFrame())
	before := f.matches()

	stray := filepath.Join(f.dir, "obs-stopped-this-one-itself.mp4")
	if err := os.WriteFile(stray, []byte("an output no row points at yet"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.machine.RecordingFileClosed(stray)
	f.machine.RecordingFileClosed(filepath.Join(f.dir, "gone-before-it-was-read.mp4"))

	if after := f.matches(); !reflect.DeepEqual(after, before) {
		t.Fatalf("rows = %+v, want %+v", after, before)
	}
	f.wantState(StateIdle)
}

func TestThumbnailFailureDoesNotLoseTheRecording(t *testing.T) {
	f := newFixture(t)
	f.thumbs.err = errors.New("no scene")

	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(runOverFrame())

	rows := f.matches()
	if len(rows) != 1 || rows[0].ThumbPath != "" {
		t.Fatalf("rows = %+v", rows)
	}
	f.wantState(StateIdle)
	if f.events.count("match.recorded") != 1 {
		t.Errorf("match.recorded events = %d", f.events.count("match.recorded"))
	}
}

func TestThumbnailPanicDoesNotLoseTheRecording(t *testing.T) {
	f := newFixture(t)
	f.thumbs.panics = true
	f.thumbs.panicMsg = "boom"

	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(runOverFrame())

	if rows := f.matches(); len(rows) != 1 {
		t.Fatalf("rows = %d, want the row persisted anyway", len(rows))
	}
	f.wantState(StateIdle)
}

// Seen on 2026-12-28: the game had faded to black by the time the run was known to be over.
func TestTheThumbnailComesFromBeforeTheRunEnded(t *testing.T) {
	f := newFixture(t)
	calls := func(want int64, when string) {
		t.Helper()
		if got := f.thumbs.calls.Load(); got != want {
			t.Fatalf("%s: %d thumbnails taken, want %d", when, got, want)
		}
	}
	f.machine.OnFrame(loadingFrame())
	f.machine.OnFrame(playingFrame())
	f.advanceSeconds(19)
	f.machine.OnFrame(playingFrame())
	calls(0, "as the chapter opens")
	f.advanceSeconds(1)
	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(playingFrame())
	calls(1, "once it has settled")
	f.advanceSeconds(120)
	f.machine.OnFrame(playingFrame())
	calls(2, "two minutes on")
	f.advanceSeconds(120)
	f.machine.OnFrame(loadingFrame())
	f.machine.OnFrame(playingFrame())
	calls(2, "between chapters")

	f.machine.OnFrame(runOverFrame())

	calls(2, "after the run")
	if rows := f.matches(); len(rows) != 1 || rows[0].ThumbPath == "" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestForceFinalizeStopsAnInFlightRecording(t *testing.T) {
	f := newFixture(t)
	f.machine.OnFrame(playingFrame())
	f.wantState(StateRecording)

	f.machine.ForceFinalize()

	f.wantState(StateIdle)
	f.wantStops(1)
	if rows := f.matches(); len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}

	f.machine.ForceFinalize()
	if rows := f.matches(); len(rows) != 1 {
		t.Fatalf("rows = %d, want the idle call to be a no-op", len(rows))
	}
}

// A stuck STOPPING would silently kill recording for the rest of the session.
func TestPersistFailureDuringFinalizeDoesNotStrandStoppingAndCanRecordAgain(t *testing.T) {
	f := newFixture(t)
	f.machine.OnFrame(playingFrame())
	f.wantState(StateRecording)
	f.failWrites("matches")

	f.machine.OnFrame(runOverFrame())
	f.wantState(StateIdle)
	f.wantStops(1)

	f.machine.OnFrame(playingFrame())
	f.wantState(StateRecording)
	f.wantStarts(2)
}

func TestPersistFailureDuringFinalizeKeepsTheJournalForRecovery(t *testing.T) {
	f := newFixture(t)
	f.machine.OnFrame(playingFrame())
	sessionID := f.machine.session.surrogateID
	f.failWrites("matches")

	f.machine.OnFrame(runOverFrame())

	if rows := f.matches(); len(rows) != 0 {
		t.Fatalf("rows = %d", len(rows))
	}
	sessions := f.unfinished()
	if len(sessions) != 1 || sessions[0].SessionID != sessionID || sessions[0].State != "stopping" {
		t.Fatalf("sessions = %+v", sessions)
	}
}

// Must not abort finalize and strand OBS recording with no row written.
func TestAnUnexpectedStopFailureStillPersistsTheRowAndResetsToIdle(t *testing.T) {
	f := newFixture(t)
	f.obs.stopFailsHard = true

	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(runOverFrame())

	f.wantState(StateIdle)
	f.wantStops(2)
	rows := f.matches()
	if len(rows) != 1 || rows[0].VideoPath != "" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestATransientStopFailureRetriesOnceAndPersistsTheVideoPath(t *testing.T) {
	f := newFixture(t)
	f.obs.stopFailures = 1

	f.machine.OnFrame(playingFrame())
	f.machine.OnFrame(runOverFrame())

	f.wantState(StateIdle)
	f.wantStops(2)
	rows := f.matches()
	if len(rows) != 1 || rows[0].VideoPath != `C:\videos\match.mkv` {
		t.Fatalf("rows = %+v", rows)
	}
	if f.obs.recording {
		t.Error("OBS is still recording")
	}
}

func TestAStopFailureWithoutAnActiveRecordingDoesNotRetry(t *testing.T) {
	f := newFixture(t)
	f.obs.stopFailures = 1

	f.machine.OnFrame(playingFrame())
	f.obs.recording = false
	f.machine.OnFrame(runOverFrame())

	f.wantState(StateIdle)
	f.wantStops(1)
	rows := f.matches()
	if len(rows) != 1 || rows[0].VideoPath != "" {
		t.Fatalf("rows = %+v", rows)
	}
}

// OBS ended the output first (an encode error, or the user in the OBS window), but the file it closed
// is still this recording's.
func TestAStopFailureAfterOBSStoppedTheOutputItselfKeepsTheFileItReported(t *testing.T) {
	f := newFixture(t)
	f.obs.stopFailures = 1

	f.machine.OnFrame(playingFrame())
	f.obs.recording = false
	f.obs.lastStoppedPath = `C:\videos\stopped-by-obs.mkv`
	f.machine.OnFrame(runOverFrame())

	f.wantState(StateIdle)
	f.wantStops(1)
	rows := f.matches()
	if len(rows) != 1 || rows[0].VideoPath != `C:\videos\stopped-by-obs.mkv` {
		t.Fatalf("rows = %+v", rows)
	}
	if f.machine.HasPendingOrphanedStop() {
		t.Error("nothing is left to retry")
	}
}

// Both paths flip to STOPPING before any side effect, so exactly one stop and one row result however
// the race goes. Under -race this also proves the session is never touched unguarded.
func TestConcurrentForceFinalizeAndPostGameFinalizeExactlyOnce(t *testing.T) {
	for range 25 {
		f := newFixture(t)
		f.machine.OnFrame(playingFrame())
		f.wantState(StateRecording)

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			<-start
			f.machine.ForceFinalize()
		})
		wg.Go(func() {
			<-start
			f.machine.OnFrame(runOverFrame())
		})
		close(start)

		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("deadlock: the two finalizes never finished")
		}

		f.wantState(StateIdle)
		f.wantStops(1)
		if rows := f.matches(); len(rows) != 1 {
			t.Fatalf("rows = %d, want exactly one", len(rows))
		}
	}
}

// The frame feed, the watchdog and the manual stop all drive the machine at once. The state must
// come out consistent, with one row per recording that finalized, and nothing left hanging.
func TestFramesWatchdogAndManualStopRaceWithoutCorruptingTheMachine(t *testing.T) {
	f := newFixture(t)
	f.obs.set(func(o *fakeOBS) {
		o.recordStatus = &RecordOutputStatus{Active: true, DurationMs: int64Ptr(1_000), OutputBytes: int64Ptr(100)}
	})
	const frames = 200

	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range frames {
			switch {
			case i%50 == 49:
				f.machine.OnFrame(runOverFrame())
			default:
				f.machine.OnFrame(frame().chapter(1 + i%50).build())
			}
		}
	})
	wg.Go(func() {
		for range frames {
			f.machine.SuperviseRecording()
			f.machine.ReleaseIdleAudio()
			f.machine.RetryOrphanedStop()
		}
	})
	wg.Go(func() {
		for range frames / 4 {
			f.machine.ForceFinalize()
			time.Sleep(time.Millisecond)
		}
	})
	wg.Go(func() {
		for range frames {
			_ = f.machine.State()
			_ = f.machine.HasPendingOrphanedStop()
		}
	})
	wg.Wait()

	f.machine.ForceFinalize()
	f.wantState(StateIdle)
	if f.machine.session != nil {
		t.Fatalf("session = %+v, want none", f.machine.session)
	}
	if got, want := len(f.matches()), f.obs.stops(); got != want {
		t.Fatalf("rows = %d, stops = %d: every stop must leave exactly one row", got, want)
	}
	if sessions := f.unfinished(); len(sessions) != 0 {
		t.Fatalf("sessions = %+v, want every journal closed", sessions)
	}
}

func TestStateIsReadableWithoutWaitingForABlockingStart(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	entered := make(chan struct{})
	f.obs.duringStart = func() {
		close(entered)
		<-release
	}

	done := make(chan struct{})
	go func() {
		f.machine.OnFrame(playingFrame())
		close(done)
	}()
	<-entered

	read := make(chan State, 1)
	go func() {
		_ = f.machine.HasPendingOrphanedStop()
		read <- f.machine.State()
	}()
	select {
	case state := <-read:
		if state != StateArmed {
			t.Fatalf("state = %v, want armed", state)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a status read blocked behind the start")
	}

	close(release)
	<-done
	f.wantState(StateRecording)
}

func TestDeleteIfEmptyOnlyTouchesEmptyFiles(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.mkv")
	full := filepath.Join(dir, "full.mkv")
	os.WriteFile(empty, nil, 0o644)
	os.WriteFile(full, []byte("frames"), 0o644)

	deleteIfEmpty(empty, quietLog())
	deleteIfEmpty(full, quietLog())
	deleteIfEmpty("", quietLog())

	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Errorf("empty file: %v", err)
	}
	if _, err := os.Stat(full); err != nil {
		t.Errorf("file with bytes: %v", err)
	}
}
