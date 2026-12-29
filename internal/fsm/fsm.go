// Package fsm is the run state machine: it reads the frames made from the game's log and decides when
// to start and stop recording, tags the timeline, and keeps the journal that makes a recording survive
// a crash.
//
// Recording starts while the first chapter loads, so OBS's start latency can't clip the opening of the
// run, and one recording covers every chapter. A run already being played is a valid entry too, for
// an app started late. Once the run has ended the recording goes on for afterRunNanos, for the
// scoreboard. That time running out, the next run, the game closing, or a forced finalize from the
// watchdog cuts the recording: thumbnail before stop, then the match row and its markers in one transaction. A run's
// row says "match" throughout the code, the name this app's origin, a Dota recorder, gave it.
package fsm

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"sync"
	"sync/atomic"

	"github.com/raorbit/ravenswatch-recorder/internal/clock"
	"github.com/raorbit/ravenswatch-recorder/internal/game"
	"github.com/raorbit/ravenswatch-recorder/internal/settings"
	"github.com/raorbit/ravenswatch-recorder/internal/store"
)

const (
	// liveDurationClamp is the bound for live tagging, which has no final duration yet. Offsets are
	// naturally inside it, and finalize clamps them again to the real one.
	liveDurationClamp = math.MaxFloat64

	// orphanStopMaxAttempts bounds the retries for a stop that failed: one per watchdog tick, then
	// give up loudly.
	orphanStopMaxAttempts = 10

	// orphanStopFloorSlackMS is the allowance on the orphaned-stop duration floor. The abandoned
	// output never stopped, so its reported duration must have grown by about the monotonic time
	// elapsed. A ratchet alone is vacuous off a near-zero baseline: any active output passes it,
	// including one the user started by hand in the managed OBS window. The slack is kept tight,
	// because too small only falsely cancels and the file is adopted at next boot, while too large
	// lets a hand-started recording be cut.
	orphanStopFloorSlackMS = 5_000

	// outputFirstCheckMS is how old a recording must be before its output is judged: encoder warm-up.
	outputFirstCheckMS = 10_000

	// outputStallMS is how long OBS's byte count may stand still before a recording counts as stalled.
	outputStallMS = 15_000

	// outputDeadMS is how long OBS may write nothing before a recording counts as dead even though OBS
	// still renders. OBS counts every encoded packet, sound included, so only a recording that is paused
	// or dead stands still this long. It's longer than outputStallMS because nothing else confirms it.
	outputDeadMS = 30_000

	// renderProbeIntervalMS spaces the probes of whether OBS can render. Starts are retried on every
	// frame while a match waits to record, and a screenshot per frame is pointless.
	renderProbeIntervalMS = 5_000

	// A thumbnail is taken this long into a chapter, and then again this often.
	thumbSettleNanos = 20_000_000_000
	thumbEveryNanos  = 120_000_000_000

	// afterRunNanos is how long a recording goes on once its run is over, so the scoreboard is in it.
	afterRunNanos = 120_000_000_000

	// logEvery spaces repeated lines out while a start is retried once a second: one a
	// minute, after the first.
	logEvery = 60

	// unconfirmedRunsBeforeX264 is how many runs of OBS in a row may accept a start and never start it
	// before an auto-picked hardware encoder is switched to x264. The first one restarts OBS, which
	// clears a dialog left open or a lost renderer; a fresh OBS failing the same way points at the
	// encoder. So a run counts once however often it fails: while the healer refuses, since it spaces
	// restarts out, the same OBS fails again, which says nothing new. A video folder OBS can't record
	// into fails every run too. The fallback itself leaves the encoder alone while the folder is
	// missing or its drive has under 50 MB free, which OBS refuses before any encoder opens; a folder
	// that exists but can't be written to isn't told apart, and still counts toward x264.
	unconfirmedRunsBeforeX264 = 2
)

var background = context.Background()

// State is where the machine is in the recording lifecycle.
type State int32

const (
	StateIdle State = iota
	StateArmed
	StateRecording
	StateStopping
)

func (s State) String() string {
	switch s {
	case StateIdle:
		return "IDLE"
	case StateArmed:
		return "ARMED"
	case StateRecording:
		return "RECORDING"
	case StateStopping:
		return "STOPPING"
	}
	return fmt.Sprintf("State(%d)", int32(s))
}

// ErrStartNotConfirmed means OBS took StartRecord and then did nothing: its outputs are disabled by a
// dialog left open, or its renderer is gone, which a fresh OBS fixes, unlike a rejected request. Or it
// can't open its encoder, which a fresh OBS alone doesn't fix: once a second run of OBS fails this
// way, or the OBS that took the request crashed while it started the output (ErrOBSExitedDuringStart),
// the machine switches an auto-picked hardware encoder to x264 (see EncoderFallback). A video folder
// that is missing or full fails the same way, before OBS opens any encoder; the fallback leaves the
// encoder alone then.
var ErrStartNotConfirmed = errors.New("OBS accepted StartRecord but never confirmed OUTPUT_STARTED")

// ErrOBSExitedDuringStart comes wrapped with ErrStartNotConfirmed when the OBS that accepted the start
// exited before confirming it. It crashed while it started the output, which is where it opens the
// encoder: some drivers crash OBS there instead of failing the start.
var ErrOBSExitedDuringStart = errors.New("the OBS that accepted StartRecord exited before confirming it")

// RecordOutputStatus is a live snapshot of the record output. DurationMs and OutputBytes are nil when
// OBS omitted them.
type RecordOutputStatus struct {
	Active      bool
	Paused      bool
	DurationMs  *int64
	OutputBytes *int64
}

// Recorder is the machine's seam onto OBS. Nothing here may assume OBS is running.
type Recorder interface {
	// EnsureConnected reports whether OBS is connected and speaking obs-websocket v5, connecting if
	// needed. It never fails on a down OBS.
	EnsureConnected() bool
	// IsReady reports whether OBS has an active scene and a live audio source, the arm-time gate that
	// keeps a game that is seen from recording a black or silent file.
	IsReady() bool
	// IsRecording reports whether OBS believes a recording is active.
	IsRecording() bool
	// IsRenderBroken reports whether OBS is connected yet refuses to render its scene: a lost
	// graphics device. False whenever that can't be established.
	IsRenderBroken() bool
	// AttachAudio adds the audio captures ahead of a recording. Idle OBS holds none.
	AttachAudio()
	// DetachIdleAudio removes them once no start has asked for a while.
	DetachIdleAudio()
	// StartRecording blocks until OBS confirms OUTPUT_STARTED.
	StartRecording() error
	// StopRecording returns the saved file's path, blank if OBS reported none.
	StopRecording() (string, error)
	// LastStoppedOutputPath is the file of the current recording if OBS already stopped it on its own.
	LastStoppedOutputPath() string
	// RecordConfirmedWallMillis is when OBS confirmed the current recording, on the wall clock.
	RecordConfirmedWallMillis() (int64, bool)
	// ProbeRecordStatus asks OBS about the record output, or returns nil if it can't be asked.
	ProbeRecordStatus() *RecordOutputStatus
	// ConnectionEpoch counts the connections made to OBS. A recording confirmed under one epoch whose
	// output is inactive under a later one ended while nothing could hear it stop: most often its OBS
	// crashed and the app has since connected to the relaunch.
	ConnectionEpoch() uint64
}

// Thumbnailer grabs a match thumbnail, replacing an earlier one with the same id. It has to run before the stop: after the scene goes idle the
// screenshot comes back black.
type Thumbnailer interface {
	CaptureCurrentScene(id string) (string, error)
}

// Restarter ends a wedged OBS so it comes back fresh, reporting whether it ended one.
type Restarter interface {
	RestartOBS(reason string) bool
}

// Publisher tells the UI about what happened.
type Publisher interface {
	Publish(event string, payload map[string]any)
}

type noPublisher struct{}

func (noPublisher) Publish(string, map[string]any) {}

type noRestarter struct{}

func (noRestarter) RestartOBS(string) bool { return false }

// EncoderFallback switches the recording encoder to x264 when OBS can't start recording with the
// hardware encoder it was given. The OBS config writer implements it.
type EncoderFallback interface {
	// FallBackToX264 switches an auto-picked hardware encoder to x264 in the OBS profile for the rest of
	// this process, and reports whether it did. A running OBS keeps the profile it loaded, so x264
	// records from the next OBS launched.
	FallBackToX264() bool
}

type noEncoderFallback struct{}

func (noEncoderFallback) FallBackToX264() bool { return false }

// EncoderFallbackState is what an EncoderFallback can also tell about its switch, for the Settings
// page, where it is otherwise invisible: the encoder still reads Auto, and the switch holds for the
// rest of the process, which can be days of a tray session.
type EncoderFallbackState interface {
	// AutoEncoderFallbackFrom names the hardware encoder Auto picked and FallBackToX264 replaced with
	// x264, or returns blank while Auto runs the one it picked.
	AutoEncoderFallbackFrom() string
	// DropAutoEncoderFallback undoes the switch, for an encoder the user changed in Settings: their pick
	// applies as picked, and back on Auto the probed encoder is tried again, as a restart of the app
	// would. The caller rewrites the profile.
	DropAutoEncoderFallback()
}

// AutoEncoderFallbackFrom names the hardware encoder Auto swapped for x264 in this process, or returns
// blank when it swapped none or the EncoderFallback can't say.
func (m *Machine) AutoEncoderFallbackFrom() string {
	if state, ok := m.encoder.(EncoderFallbackState); ok {
		return state.AutoEncoderFallbackFrom()
	}
	return ""
}

// DropAutoEncoderFallback undoes Auto's switch to x264, when the EncoderFallback can.
func (m *Machine) DropAutoEncoderFallback() {
	if state, ok := m.encoder.(EncoderFallbackState); ok {
		state.DropAutoEncoderFallback()
	}
}

// Options wires a Machine.
type Options struct {
	Recorder  Recorder
	Thumbs    Thumbnailer
	Store     *store.Store
	Settings  *settings.Store
	Publisher Publisher // optional
	Clock     clock.Source
	Restarter Restarter // optional
	// EncoderFallback is optional. Without one the encoder is never switched.
	EncoderFallback EncoderFallback
	Logger          *slog.Logger
}

// Machine interprets frames. Every transition holds mu, so the feed, the watchdog, the
// marker hotkey and the manual stop can't interleave and a recording finalizes exactly once. State and
// HasPendingOrphanedStop stay lock-free, because a status poll mustn't wait behind a start that can
// block for 15 seconds.
type Machine struct {
	recorder  Recorder
	thumbs    Thumbnailer
	store     *store.Store
	settings  *settings.Store
	publisher Publisher
	clock     clock.Source
	restarter Restarter
	encoder   EncoderFallback
	log       *slog.Logger
	diff      func(curr *game.Frame, state *taggerState, recordConfirmedNanos int64, durationS float64) []PendingMarker

	// afterRun is afterRunNanos, except in tests that aren't about it.
	afterRun int64

	mu      sync.Mutex
	state   atomic.Int32
	session *session

	// orphaned retains ownership of an output whose stop failed. It's set when finalize gives up with
	// OBS still writing, and only ever written under mu. It's in memory only: an app quit loses it and
	// the next boot's orphan scan adopts the file instead.
	orphaned atomic.Pointer[orphanedStop]

	// stoppedByUser holds off a new recording until the run the user stopped recording is over.
	stoppedByUser        bool
	notConnectedCount    int
	notReadyCount        int
	renderProbed         bool
	lastRenderProbeNanos int64
	lastRenderBroken     bool

	// unconfirmedRuns counts the runs of OBS in a row that accepted a start but never confirmed it: back
	// to zero on a confirmed start, and after each time the encoder fallback is asked.
	unconfirmedRuns int
	// unconfirmedEpoch is the connection of the last run unconfirmedRuns counted, while
	// unconfirmedRunCounted: from the first count until a confirmed start. Asking the fallback keeps
	// them, so the run that asked can't count again as the first of the next streak.
	unconfirmedEpoch      uint64
	unconfirmedRunCounted bool
}

// New returns an idle Machine.
func New(opts Options) *Machine {
	m := &Machine{
		recorder:  opts.Recorder,
		thumbs:    opts.Thumbs,
		store:     opts.Store,
		settings:  opts.Settings,
		publisher: opts.Publisher,
		clock:     opts.Clock,
		restarter: opts.Restarter,
		log:       opts.Logger,
		diff:      diff,
		afterRun:  afterRunNanos,
	}
	if m.publisher == nil {
		m.publisher = noPublisher{}
	}
	if m.restarter == nil {
		m.restarter = noRestarter{}
	}
	m.encoder = opts.EncoderFallback
	if m.encoder == nil {
		m.encoder = noEncoderFallback{}
	}
	return m
}

// State returns the current state without taking the lock.
func (m *Machine) State() State {
	return State(m.state.Load())
}

func (m *Machine) setState(s State) {
	m.state.Store(int32(s))
}

// HasPendingOrphanedStop reports whether a stop-failed output is still being retried, so OBS has to
// stay up for it.
func (m *Machine) HasPendingOrphanedStop() bool {
	return m.orphaned.Load() != nil
}

// ReleaseIdleAudio lets OBS drop the audio captures it only holds for recording. Under the lock so it
// can't detach between a start's attach and its StartRecord.
func (m *Machine) ReleaseIdleAudio() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.State() == StateIdle && m.orphaned.Load() == nil && !m.recorder.IsRecording() {
		m.recorder.DetachIdleAudio()
	}
}

// OnFrame drives the machine from one frame.
func (m *Machine) OnFrame(frame game.Frame) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onFrame(frame)
}

func (m *Machine) onFrame(frame game.Frame) {
	switch m.State() {
	case StateIdle:
		if !inRun(&frame) {
			m.stoppedByUser = false
		} else if !m.stoppedByUser {
			m.startRecording(frame)
		}
	case StateRecording:
		switch {
		case frame.State == game.StateClosed:
			m.finalizeRecording()
		case frame.State == game.StateRunOver || frame.State == game.StateLobby:
			m.recordAfterRun(frame)
		case m.shouldRollToNewRecording(&frame):
			m.log.Info("fsm: new run while recording, finalizing the current one first",
				"state", frame.State, "match_id", frame.RunID)
			m.finalizeRecording()
			if m.State() == StateIdle {
				m.onFrame(frame)
			}
		default:
			m.tagAndObserve(frame)
		}
	}
	// ARMED and STOPPING are transient, and a frame arriving during them is a no-op.
}

// recordAfterRun keeps recording for a while once the run is over. The lobby doesn't cut that short: the
// log doesn't say when the scoreboard is on screen.
func (m *Machine) recordAfterRun(frame game.Frame) {
	s := m.session
	now := m.clock.Nanos()
	if !s.runOver {
		s.runOver = true
		s.stopDueNanos = now + m.afterRun
		m.log.Info("fsm: the run is over, recording on for the scoreboard", "session", s.surrogateID, "seconds", m.afterRun/1_000_000_000)
		if s.thumbPath == "" {
			// Too short a run to have one. Later there would only be menus to take it of.
			m.takeThumbnail(s)
		}
	}
	if now >= s.stopDueNanos {
		m.finalizeRecording()
		return
	}
	m.tagAndObserve(frame)
}

// ForceFinalize finalizes the in-flight recording as if the run had ended, for when the feed died
// mid-run. A no-op when not recording.
func (m *Machine) ForceFinalize() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.State() == StateRecording {
		m.log.Info("fsm: force-finalizing the recording in flight")
		m.finalizeRecording()
	}
}

// StopByUser finalizes the recording in flight and leaves the rest of the run unrecorded. The next run
// records again. Without the hold the next frame, a second later, would start a new recording.
func (m *Machine) StopByUser() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.State() == StateRecording {
		m.log.Info("fsm: stopped by the user")
		m.finalizeRecording()
		m.stoppedByUser = true
	}
}

// SuperviseRecording heals a recording OBS has stopped writing. A recording counts as broken when
// OBS's written-bytes count stands still (zero after the warm-up, or flat for the stall window) and
// OBS also refuses to render: the signature of a lost graphics device. A count that stands still for
// longer, outputDeadMS, is enough by itself. When one of OBS's threads crashes, OBS puts up a message
// box and waits for a click, and until then the rest of it runs on: it renders, answers, and accepts a
// recording that it never writes a byte of. A paused recording stands still too and is left alone.
// An empty recording is discarded and a partial one kept, and either way OBS is restarted and the next
// in-match frame records the rest.
//
// An output OBS ended on its own counts as broken when OBS can't render either, because with a hardware
// encoder a mid-match GPU reset makes OBS stop the output with an encode error rather than leave it
// flat. An output that stopped while OBS still renders is left for the end of the run: the user did that, or
// the disk filled, and a restart can't fix either.
//
// An output found inactive on a later connection than the last one it was seen active on is the
// exception. Nothing heard it stop: most often its OBS crashed and was relaunched, so the OBS answering
// now is fresh and idle, and more rarely OBS ended it while the socket was down. Either way the part
// written is kept and the next in-match frame records the rest, with no restart. A socket blip
// reconnects too, but OBS keeps recording through one, so its output is still active, the match isn't
// split, and a stop OBS makes later on that connection is its own again.
func (m *Machine) SuperviseRecording() {
	m.mu.Lock()
	defer m.mu.Unlock()

	s := m.session
	if m.State() != StateRecording || s == nil {
		return
	}
	now := m.clock.Nanos()
	ageMs := (now - s.recordConfirmedNanos) / 1_000_000
	if ageMs < outputFirstCheckMS {
		return
	}
	// Read before the probe: a reconnect landing between the two then can't credit an answer from the
	// old connection to the new one.
	epoch := m.recorder.ConnectionEpoch()
	status := m.recorder.ProbeRecordStatus()
	if status == nil {
		return
	}
	if !status.Active {
		if epoch != s.obsEpoch {
			// finalize's stop fails against the new OBS, which never had this output, and falls back to
			// the file the old one was writing.
			m.log.Warn("fsm: the OBS that was recording is gone and its relaunch isn't recording; keeping what it recorded")
			m.finalizeRecording()
			return
		}
		if !m.recorder.IsRenderBroken() {
			return
		}
		// Keep what OBS wrote before it gave up: finalize's stop fails against the stopped output and
		// falls back to the path OBS reported when it stopped.
		m.log.Warn("fsm: OBS stopped the recording on its own and can't render; keeping what it recorded and restarting OBS")
		m.finalizeRecording()
		m.restartOBS("it stopped the recording on its own")
		return
	}
	// Still writing on this connection, so from here on a stop seen on it is OBS's own.
	s.obsEpoch = epoch
	if status.OutputBytes == nil {
		return
	}
	bytes := *status.OutputBytes
	if status.Paused {
		// The time spent paused mustn't count as a stall once the recording resumes.
		s.outputGrewAtNanos = now
		return
	}
	stalledMs := s.observeOutputBytes(bytes, now)
	if bytes == 0 {
		stalledMs = ageMs // it has written nothing since it started, not since the first look
	} else if stalledMs < outputStallMS {
		return
	}
	if stalledMs < outputDeadMS && !m.recorder.IsRenderBroken() {
		return
	}
	if bytes == 0 {
		m.log.Warn("fsm: OBS has written nothing; discarding the recording and restarting OBS", "seconds", ageMs/1000)
		m.discardRecording()
	} else {
		m.log.Warn("fsm: OBS stopped writing; keeping what it recorded and restarting OBS", "bytes", bytes, "stalled_ms", stalledMs)
		m.finalizeRecording()
	}
	m.restartOBS("it stopped writing the recording")
}

// discardRecording drops the recording without a match row, because OBS wrote nothing worth keeping.
// The stop is best-effort so OBS releases the file, and only an exactly empty file is ever deleted.
func (m *Machine) discardRecording() {
	s := m.session
	m.setState(StateStopping)
	defer func() {
		m.session = nil
		m.setState(StateIdle)
	}()

	path, err := m.recorder.StopRecording()
	if err != nil {
		path = m.recorder.LastStoppedOutputPath()
		m.log.Warn("fsm: stopping the empty recording failed, cleaning up its file", "err", err, "path", path)
	}
	deleteIfEmpty(path, m.log)
	if s.thumbPath != "" {
		if err := os.Remove(s.thumbPath); err != nil {
			m.log.Debug("fsm: could not delete a discarded recording's thumbnail", "path", s.thumbPath, "err", err)
		}
	}
	if _, err := m.store.DeleteSession(background, s.surrogateID); err != nil {
		m.log.Warn("fsm: could not drop the journal of a discarded recording", "session", s.surrogateID, "err", err)
	}
}

func deleteIfEmpty(path string, log *slog.Logger) {
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() != 0 {
		return
	}
	if err := os.Remove(path); err != nil {
		log.Debug("fsm: could not delete an empty recording", "path", path, "err", err)
	}
}

// holdStartForBrokenRenderer reports whether a start must wait because OBS can't render. It probes at
// most every renderProbeIntervalMS of frame time, and only a fresh probe that finds it broken logs
// and asks for a restart. Without that, each frame logged a warning and a restart request.
func (m *Machine) holdStartForBrokenRenderer(now int64) bool {
	if m.renderProbed && now-m.lastRenderProbeNanos < renderProbeIntervalMS*1_000_000 {
		return m.lastRenderBroken
	}
	wasBroken := m.lastRenderBroken
	m.renderProbed = true
	m.lastRenderProbeNanos = now
	m.lastRenderBroken = m.recorder.IsRenderBroken()
	if !m.lastRenderBroken {
		return false
	}
	if wasBroken {
		m.log.Debug("fsm: OBS still can't render a frame; asking for another restart")
	} else {
		m.log.Warn("fsm: OBS can't render a frame; restarting it before recording")
	}
	m.restartOBS("it can't render a frame")
	return true
}

// restartOBS asks for a restart. When one happens the cached verdict is forgotten: it described the
// OBS that was just ended, and would hold the fresh one's first starts on a stale "broken".
func (m *Machine) restartOBS(reason string) {
	if m.restarter.RestartOBS(reason) {
		m.renderProbed = false
		m.lastRenderBroken = false
	}
}

// StopOrphanedRecording stops an output the machine no longer tracks, reachable when a finalize's
// stop failed twice and left OBS writing. The status card still shows Recording then, and without
// this its stop button couldn't actually stop OBS. It's user-initiated only and never scheduled: an
// active output while idle is also what a recording started by hand in the OBS window looks like.
//
// The stopped file isn't imported here. The next boot's orphan scan adopts it.
func (m *Machine) StopOrphanedRecording() bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.State() == StateRecording {
		return false
	}
	if !m.recorder.IsRecording() {
		m.orphaned.Store(nil)
		return false
	}
	path, err := m.recorder.StopRecording()
	if err != nil {
		// The output is still plausibly ours, so the bounded retries stay armed.
		m.log.Warn("fsm: could not stop the orphaned recording", "err", err)
		return false
	}
	m.orphaned.Store(nil)
	m.log.Warn("fsm: stopped an orphaned recording; the orphan scan adopts it on next boot", "path", path)
	return true
}

func inRun(frame *game.Frame) bool {
	return frame.State == game.StateLoading || frame.State == game.StateInRun
}

// shouldRollToNewRecording reports a frame of another run than the one being recorded, for when the
// end of that one was missed or it is still recording its scoreboard. A seed can only be compared once
// both are known, and a chapter number never goes down within a run.
func (m *Machine) shouldRollToNewRecording(frame *game.Frame) bool {
	s := m.session
	if s == nil || !inRun(frame) {
		return false
	}
	if s.runOver {
		return true
	}
	if s.runID != 0 && frame.RunID != 0 && frame.RunID != s.runID {
		return true
	}
	return frame.Chapter != 0 && frame.Chapter < s.chapter
}

// AddMarker marks this moment of the recording, and reports whether there was one to mark.
func (m *Machine) AddMarker() bool {
	// Read before the lock, which a slow finalize can hold: the press is the moment that counts.
	pressed := m.clock.Nanos()
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.session
	if m.State() != StateRecording || s == nil {
		return false
	}
	m.addMarker(s, PendingMarker{
		Type:         markerManual,
		VideoOffsetS: offsetSeconds(pressed, s.recordConfirmedNanos, liveDurationClamp),
		Source:       "hotkey",
	}, m.clock.WallMillis())
	m.log.Info("fsm: marker added by hotkey", "session", s.surrogateID)
	return true
}

func (m *Machine) addMarker(s *session, marker PendingMarker, wallMs int64) {
	s.markers = append(s.markers, marker)
	m.appendJournalEvent(s, "marker", wallMs, marker.GameClock, m.markerPayload(marker))
}

func (m *Machine) startRecording(frame game.Frame) {
	if !m.recorder.EnsureConnected() {
		m.logEveryN(&m.notConnectedCount, "fsm: cannot start recording, OBS is not connected; will retry on the next frame")
		return
	}
	// The captures exist only while a match records, so add them before the gate that looks for one.
	m.recorder.AttachAudio()
	if !m.recorder.IsReady() {
		m.logEveryN(&m.notReadyCount, "fsm: OBS is connected but not ready to record (no active scene or no live audio); will retry on the next frame")
		return
	}
	// A lost graphics device leaves OBS ready by every check above, and StartRecord writes an empty file.
	if m.holdStartForBrokenRenderer(frame.MonotonicNanos) {
		return
	}
	if o := m.orphaned.Load(); o != nil {
		// This start's corrective StopRecord supersedes the bounded retries, so they stand down first.
		m.log.Info("fsm: new run arming, cancelling the orphaned-stop retries", "match_row", o.matchRowID)
		m.orphaned.Store(nil)
	}

	// Non-idle before the blocking call, so the updater's recording gate sees busy through the
	// StartRecord to OUTPUT_STARTED window and can't tear OBS down mid-arm.
	m.setState(StateArmed)
	if err := m.callStart(); err != nil {
		// Everything here must un-arm: OnFrame no-ops on armed, so a lingering one would silently end
		// recording for the session.
		m.setState(StateIdle)
		if errors.Is(err, ErrStartNotConfirmed) {
			// Which connection took the request, read before anything else: the start held the OBS
			// controller's lock through its wait, and a reconnect needs that lock, so this is the
			// connection StartRecord went over.
			m.startNotConfirmed(err, m.recorder.ConnectionEpoch())
			return
		}
		m.log.Warn("fsm: recording not confirmed by OBS, staying idle", "err", err)
		return
	}
	// Stamped the instant the start is confirmed, on the same clock each frame's arrival is stamped
	// with, so marker offsets are immune to a wall clock step.
	confirmedNanos := m.clock.Nanos()
	m.notConnectedCount = 0
	m.notReadyCount = 0
	m.unconfirmedRuns = 0
	m.unconfirmedRunCounted = false

	s := newSession()
	s.surrogateID = newSurrogateID()
	// The wall-clock fallback is purely defensive: a successful start always has a confirmed instant.
	anchor := frame.WallClockMillis
	if confirmed, ok := m.recorder.RecordConfirmedWallMillis(); ok {
		anchor = confirmed
	}
	s.recordConfirmedWallMs = anchor
	s.recordConfirmedNanos = confirmedNanos
	s.recordStartedWallMs = anchor
	s.obsEpoch = m.recorder.ConnectionEpoch()
	s.observe(&frame)
	s.lastFrame = &frame
	// Edges are only detected from the second frame on, so a run joined while paused would lose its
	// leading span.
	startsPaused := frame.State == game.StateInRun && frame.Paused
	if startsPaused {
		s.openPause(frame.WallClockMillis)
	}
	m.openJournal(s, &frame)
	if startsPaused {
		m.appendJournalEvent(s, "pause_open", frame.WallClockMillis, nil, "")
	}
	m.tag(s, &frame)

	m.session = s
	m.setState(StateRecording)
	m.log.Info("fsm: recording started", "session", s.surrogateID, "anchor", anchor)
}

// startNotConfirmed handles a start OBS accepted and never confirmed, which went over connection epoch.
//
// OBS took the request and did nothing: its outputs are disabled by a dialog left open, its renderer
// is gone, or its encoder can't open. A fresh OBS fixes the first two, so OBS is restarted. The third
// fails the fresh OBS too: OBS can offer a hardware encoder it can't open (it offers QSV on any Intel
// GPU), and that one fails every record start. So once a second run of OBS in a row fails this way,
// counting each run once (see unconfirmedRunsBeforeX264), an auto-picked hardware encoder is switched
// to x264 in the profile first. The switch is written before the restart is asked for, because ending
// OBS relaunches it at once and the relaunch reads the profile as it comes up; if the healer refuses
// this restart for now, a later failure's restart relaunches OBS on x264 instead. The switch is one
// way for the rest of the process, and the restart is the rate-limited one every failure asks for, so
// this can't loop. Asking starts the count from zero, and the run that asked stays counted, so a
// streak that goes on asks again every second new run of OBS, however often each run fails.
//
// Runs are told apart by their connection: a relaunched OBS is reached over a new one. A socket blip
// to the same OBS makes a new connection too, which can only bring the switch early, never skip it.
//
// An OBS that exited before confirming crashed while it started the output, where it opens the
// encoder. That asks for x264 at once: waiting for a second run let such crashes use up the
// relaunches the supervisor allows before x264 was written, which left OBS down for the rest of the
// session. Nor is OBS restarted: the supervisor relaunched it as soon as it exited, so a heal
// would only end that fresh OBS and spend one more of those relaunches. The relaunch may have read the
// profile before the switch, and then crashes the same way once more; the one after it loads x264.
// This can't loop either: a crash never asks for a restart, so only the supervisor relaunches OBS, and
// it stops after a few crashes in a row.
func (m *Machine) startNotConfirmed(err error, epoch uint64) {
	if errors.Is(err, ErrOBSExitedDuringStart) {
		m.log.Warn("fsm: recording not confirmed, and the OBS it went to has exited, so it crashed starting the recording; not restarting OBS, which was relaunched when it exited", "err", err)
		m.unconfirmedRuns = 0
		m.encoder.FallBackToX264()
		return
	}
	m.log.Warn("fsm: recording not confirmed by OBS, restarting it", "err", err)
	if !m.unconfirmedRunCounted || epoch != m.unconfirmedEpoch {
		m.unconfirmedRuns++
		m.unconfirmedEpoch = epoch
		m.unconfirmedRunCounted = true
	}
	if m.unconfirmedRuns >= unconfirmedRunsBeforeX264 {
		m.unconfirmedRuns = 0
		m.encoder.FallBackToX264()
	}
	m.restartOBS("it accepted StartRecord but never started recording")
}

// callStart turns a panic from the OBS client into an error, so even that un-arms the machine.
func (m *Machine) callStart() (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("start panicked: %v", failure)
		}
	}()
	return m.recorder.StartRecording()
}

func (m *Machine) tagAndObserve(frame game.Frame) {
	s := m.session
	if s == nil {
		return
	}
	last := s.lastFrame
	m.tag(s, &frame)

	// A recording that opens mid-pause has its leading span seeded at the start, so last is set by
	// here. The matches row only exists at finalize, so spans are buffered until then.
	was := last != nil && last.Paused
	if !was && frame.Paused {
		s.openPause(frame.WallClockMillis)
		m.appendJournalEvent(s, "pause_open", frame.WallClockMillis, nil, "")
	} else if was && !frame.Paused {
		s.closePause(frame.WallClockMillis)
		m.appendJournalEvent(s, "pause_close", frame.WallClockMillis, nil, "")
	}

	s.observe(&frame)
	s.lastFrame = &frame
	m.keepThumbnail(s, &frame)
	m.updateJournalSnapshot(s, "recording", "", s.thumbPath)
}

// keepThumbnail takes a thumbnail now and then while a chapter is played. By the time a run is known to
// be over the game is fading to black, so the picture has to come from before that.
func (m *Machine) keepThumbnail(s *session, frame *game.Frame) {
	now := m.clock.Nanos()
	if frame.State != game.StateInRun || s.thumbDueNanos == 0 {
		// The chapter opens with a fade as well, so it is given a moment first.
		s.thumbDueNanos = now + thumbSettleNanos
		return
	}
	if now < s.thumbDueNanos {
		return
	}
	s.thumbDueNanos = now + thumbEveryNanos
	m.takeThumbnail(s)
}

// takeThumbnail never fails the recording: without a new picture the last one stays.
func (m *Machine) takeThumbnail(s *session) {
	defer func() {
		if failure := recover(); failure != nil {
			m.log.Warn("fsm: thumbnail capture failed unexpectedly", "panic", failure)
		}
	}()
	path, err := m.thumbs.CaptureCurrentScene(s.surrogateID)
	if err != nil {
		m.log.Warn("fsm: thumbnail capture failed", "session", s.surrogateID, "err", err)
		return
	}
	s.thumbPath = path
}

func (m *Machine) tag(s *session, frame *game.Frame) {
	for _, marker := range m.diff(frame, s.tagger, s.recordConfirmedNanos, liveDurationClamp) {
		m.addMarker(s, marker, frame.WallClockMillis)
	}
}

func (m *Machine) finalizeRecording() {
	s := m.session
	if s == nil {
		m.setState(StateIdle)
		return
	}
	m.setState(StateStopping)
	// However finalize fares, the next match has to be able to record: both OnFrame and the watchdog
	// gate on RECORDING, so a stuck STOPPING would silently end recording for the session.
	defer func() {
		m.session = nil
		m.setState(StateIdle)
	}()

	videoPath, thumbPath := m.captureAndStop(s)

	now := m.clock.WallMillis()
	// The duration comes from the monotonic clock, the same anchor the offsets use, or a backward NTP
	// step during the match would shrink it and drag late markers to the wrong place.
	elapsedNanos := max(0, m.clock.Nanos()-s.recordConfirmedNanos)
	durationS := int(elapsedNanos / 1_000_000_000)
	// Only the stored duration is floored. Flooring the clamp would pull a marker in the final partial
	// second back and seek early.
	durationClampS := float64(elapsedNanos) / 1e9
	fileSize := fileSizeOrNil(videoPath, m.log)
	m.updateJournalSnapshot(s, "stopping", videoPath, thumbPath)

	matchRowID, err := m.persistFinalized(s, videoPath, thumbPath, fileSize, durationS, durationClampS, now)
	if err != nil {
		// One transaction, so no partial row. The journal stays and the next boot recovers the match.
		m.log.Error("fsm: finalize failed after stopping the recording", "err", err)
		return
	}

	if videoPath == "" {
		m.retainOrphanedStop(matchRowID, thumbPath, durationS, now)
	}

	m.publisher.Publish("match.recorded", map[string]any{
		"id":          matchRowID,
		"durationS":   durationS,
		"markerCount": len(s.markers),
	})
	m.log.Info("fsm: recording finalized", "match_row", matchRowID, "markers", len(s.markers), "seconds", durationS)
}

// captureAndStop stops the recording, after taking a thumbnail if there is still none. It
// never loses the recording to a failure in either: a missing thumbnail or video path still leaves a
// row with its markers.
func (m *Machine) captureAndStop(s *session) (videoPath, thumbPath string) {
	defer func() {
		if failure := recover(); failure != nil {
			m.log.Warn("fsm: stop failed unexpectedly, persisting without the video", "panic", failure)
		}
	}()

	if s.thumbPath == "" {
		m.takeThumbnail(s)
	}
	thumbPath = s.thumbPath
	videoPath = m.stopRecordingWithRetry()
	return videoPath, thumbPath
}

func (m *Machine) persistFinalized(s *session, videoPath, thumbPath string, fileSize *int64, durationS int, durationClampS float64, now int64) (int64, error) {
	var matchRowID int64
	err := m.store.InTx(background, func(tx *store.Tx) error {
		// Every recording keeps its run id, even when the run already has a row: a run split by a heal
		// yields one row per part, and each gets the outcome.
		var err error
		matchRowID, err = tx.InsertMatch(background, m.newMatchRow(s, videoPath, thumbPath, fileSize, durationS, now))
		if err != nil {
			return err
		}
		for _, marker := range s.markers {
			// Live tagging used a generous bound, so clamp again to the now-known real duration.
			offset := min(marker.VideoOffsetS, durationClampS)
			if _, err := tx.InsertMarker(background, matchRowID, marker.Type, offset, marker.GameClock, marker.Label, marker.Source); err != nil {
				return err
			}
		}
		// A still-open span closes at finalize, so no row carries a null end.
		for _, span := range s.drainPauses(now) {
			if _, err := tx.InsertPause(background, matchRowID, span.start, span.end); err != nil {
				return err
			}
		}
		_, err = tx.DeleteSession(background, s.surrogateID)
		return err
	})
	if err != nil {
		return 0, err
	}
	return matchRowID, nil
}

// newMatchRow leaves the hero, result and difficulty null: the save the game writes afterwards has them.
func (m *Machine) newMatchRow(s *session, videoPath, thumbPath string, fileSize *int64, durationS int, now int64) store.NewMatch {
	started := s.recordStartedWallMs
	played := now // finalize time
	return store.NewMatch{
		RunID:               runID(s),
		RecordKind:          "match",
		EnrichmentState:     "pending",
		Level:               s.level,
		Chapter:             chapterOrNil(s.chapter),
		DurationS:           &durationS,
		PlayedAt:            &played,
		VideoPath:           videoPath,
		ThumbPath:           thumbPath,
		FileSizeBytes:       fileSize,
		CreatedAt:           now,
		RecordStartedWallMs: &started,
	}
}

func chapterOrNil(chapter int) *int {
	if chapter == 0 {
		return nil
	}
	return &chapter
}

func runID(s *session) *int64 {
	if s.runID == 0 {
		return nil
	}
	id := s.runID
	return &id
}

// RecordingFileClosed stores the final size of the recording at path, once OBS has closed the file.
// Finalize reads the size as soon as OBS answers the stop, and OBS writes on for about half a second
// after that: what it still had buffered, then the file's index. So the size finalize stored is a
// little short, by megabytes on a long match.
//
// It must not run on the OBS socket's reader: it waits for the lock. Finalize holds that from before
// it asks OBS to stop until the row is in, so by the time this has the lock the row for a file that
// finalize just stopped is there to correct. A file that isn't a row's video changes nothing: OBS
// ended that output on its own, and finalize will read the closed file's size itself.
func (m *Machine) RecordingFileClosed(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, err := os.Stat(path)
	if err != nil {
		m.log.Debug("fsm: could not stat the recording OBS closed", "path", path, "err", err)
		return
	}
	updated, err := m.store.SetVideoFileSize(background, path, info.Size())
	if err != nil {
		m.log.Warn("fsm: could not store the final size of the recording OBS closed", "path", path, "err", err)
		return
	}
	if updated > 0 {
		m.log.Info("fsm: stored the recording's final size", "path", path, "bytes", info.Size())
	}
}

func fileSizeOrNil(path string, log *slog.Logger) *int64 {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		log.Warn("fsm: could not stat the finalized recording", "path", path, "err", err)
		return nil
	}
	size := info.Size()
	return &size
}

func (m *Machine) stopRecordingWithRetry() string {
	path, firstErr := m.recorder.StopRecording()
	if firstErr == nil {
		m.warnIfStillRecording()
		return path
	}
	m.log.Warn("fsm: StopRecord failed", "err", firstErr)

	if !m.recorder.IsRecording() {
		// OBS ended the output before our stop reached it. The file it closed is still this
		// recording's, so attach it rather than detach the video from its markers.
		stopped := m.recorder.LastStoppedOutputPath()
		if stopped == "" {
			m.log.Warn("fsm: OBS no longer reports recording after a failed stop and gave no path; persisting without a video")
			return ""
		}
		m.log.Warn("fsm: OBS no longer reports recording after a failed stop; keeping the file it closed", "path", stopped)
		return stopped
	}

	m.log.Warn("fsm: OBS still reports recording after a failed stop; retrying once")
	path, err := m.recorder.StopRecording()
	if err != nil {
		m.log.Warn("fsm: StopRecord retry failed; persisting without a video", "err", err, "first_err", firstErr)
		m.warnIfStillRecording()
		return ""
	}
	m.warnIfStillRecording()
	return path
}

func (m *Machine) warnIfStillRecording() {
	if m.recorder.IsRecording() {
		m.log.Warn("fsm: OBS still reports recording after the finalize stop attempt")
	}
}

// retainOrphanedStop keeps ownership of a stop-failed output after finalize persisted its row without
// a video. The file OBS keeps writing is ours but unattached, and resetting to idle without this would
// be unbounded disk fill with nothing to notice it.
func (m *Machine) retainOrphanedStop(matchRowID int64, thumbPath string, durationS int, now int64) {
	if !m.recorder.IsRecording() {
		return
	}
	m.orphaned.Store(&orphanedStop{
		matchRowID:           matchRowID,
		thumbPath:            thumbPath,
		abandonedAtWallMs:    now,
		lastKnownDurationMs:  int64(durationS) * 1_000,
		lastObservationNanos: m.clock.Nanos(),
	})
	m.log.Warn("fsm: StopRecord gave up but OBS still reports the output active; retaining it for bounded stop retries", "match_row", matchRowID)
}

// orphanedStop is what the machine keeps after a stop gave up: the row to attach a late file to, and
// the baseline that decides whether an active output is still ours.
type orphanedStop struct {
	matchRowID           int64
	thumbPath            string
	abandonedAtWallMs    int64
	lastKnownDurationMs  int64
	lastObservationNanos int64
	attempts             int
}

// RetryOrphanedStop is one bounded retry. Each tick re-checks the active output is still plausibly
// ours: its reported duration must be at or beyond the last observation and must have grown by about
// the monotonic time elapsed. A shorter one is a fresh output, perhaps hand-started in the OBS
// window, which an automatic stop must never touch.
func (m *Machine) RetryOrphanedStop() {
	m.mu.Lock()
	defer m.mu.Unlock()

	o := m.orphaned.Load()
	if o == nil {
		return
	}
	if m.State() != StateIdle {
		// A new match owns the output now.
		m.orphaned.Store(nil)
		return
	}
	o.attempts++
	status := m.recorder.ProbeRecordStatus()
	if status == nil || (status.Active && status.DurationMs == nil) {
		// Can't attribute the output this tick, so stop nothing and let the next tick look again.
		m.log.Warn("fsm: orphaned-stop retry could not read OBS's record status, skipping",
			"attempt", o.attempts, "of", orphanStopMaxAttempts, "match_row", o.matchRowID)
		m.giveUpIfExhausted(o)
		return
	}
	if !status.Active {
		m.log.Info("fsm: the orphaned output is no longer active, ending the stop retries", "match_row", o.matchRowID)
		m.orphaned.Store(nil)
		return
	}
	duration := *status.DurationMs
	if duration < o.lastKnownDurationMs {
		m.log.Warn("fsm: the active OBS output isn't the one finalize abandoned, ending the stop retries",
			"duration_ms", duration, "baseline_ms", o.lastKnownDurationMs, "match_row", o.matchRowID)
		m.orphaned.Store(nil)
		return
	}
	nowNanos := m.clock.Nanos()
	elapsedMs := (nowNanos - o.lastObservationNanos) / 1_000_000
	floorMs := o.lastKnownDurationMs + elapsedMs - orphanStopFloorSlackMS
	if duration < floorMs {
		m.log.Warn("fsm: the active OBS output is below the elapsed-time floor and isn't the one finalize abandoned, ending the stop retries",
			"duration_ms", duration, "floor_ms", floorMs, "match_row", o.matchRowID)
		m.orphaned.Store(nil)
		return
	}
	o.lastKnownDurationMs = duration
	o.lastObservationNanos = nowNanos

	path, err := m.recorder.StopRecording()
	if err != nil {
		m.log.Warn("fsm: orphaned-stop retry failed", "attempt", o.attempts, "of", orphanStopMaxAttempts, "match_row", o.matchRowID, "err", err)
		m.giveUpIfExhausted(o)
		return
	}
	m.orphaned.Store(nil)
	if path == "" {
		m.log.Warn("fsm: late stop succeeded but reported no path; the boot orphan scan adopts the file", "match_row", o.matchRowID)
		return
	}
	m.attachRecoveredVideo(o, path)
}

func (m *Machine) giveUpIfExhausted(o *orphanedStop) {
	if o.attempts < orphanStopMaxAttempts {
		return
	}
	// The truthful recording flag stays, so the user's stop button remains the way out.
	m.log.Error("fsm: giving up on the orphaned OBS output; OBS is still writing, stop it from the app or the OBS window",
		"match_row", o.matchRowID, "attempts", o.attempts, "abandoned_at_ms", o.abandonedAtWallMs)
	m.orphaned.Store(nil)
}

// attachRecoveredVideo is best-effort: on any failure the file stays on disk and the boot scan is the
// fallback.
func (m *Machine) attachRecoveredVideo(o *orphanedStop, path string) {
	updated, err := m.store.UpdateVideoPath(background, o.matchRowID, path, o.thumbPath)
	if err != nil {
		m.log.Warn("fsm: could not attach the late-stopped video; the boot orphan scan adopts the file", "path", path, "match_row", o.matchRowID, "err", err)
		return
	}
	if updated == 0 {
		m.log.Warn("fsm: the late-stopped video's match row is gone; the boot orphan scan adopts the file", "path", path, "match_row", o.matchRowID)
		return
	}
	m.log.Info("fsm: late stop recovered the video", "path", path, "match_row", o.matchRowID)
}

func (m *Machine) openJournal(s *session, frame *game.Frame) {
	now := m.clock.WallMillis()
	wall := frame.WallClockMillis
	err := m.store.OpenSession(background, store.Session{
		SessionID:             s.surrogateID,
		SurrogateID:           s.surrogateID,
		State:                 "recording",
		RunID:                 runID(s),
		Level:                 s.level,
		Chapter:               chapterOrNil(s.chapter),
		RecordConfirmedWallMs: s.recordConfirmedWallMs,
		RecordStartedWallMs:   s.recordStartedWallMs,
		LastFrameWallMs:       &wall,
		LastGameState:         string(frame.State),
		OpenedAt:              now,
		UpdatedAt:             now,
	})
	if err != nil {
		m.log.Warn("fsm: could not open the recording journal", "session", s.surrogateID, "err", err)
	}
}

func (m *Machine) updateJournalSnapshot(s *session, state, videoPath, thumbPath string) {
	var lastWall *int64
	var lastState string
	if last := s.lastFrame; last != nil {
		wall := last.WallClockMillis
		lastWall = &wall
		lastState = string(last.State)
	}
	_, err := m.store.UpdateSnapshot(background, s.surrogateID, store.Snapshot{
		State:           state,
		RunID:           runID(s),
		Level:           s.level,
		Chapter:         chapterOrNil(s.chapter),
		LastFrameWallMs: lastWall,
		LastGameState:   lastState,
		VideoPath:       videoPath,
		ThumbPath:       thumbPath,
		UpdatedAt:       m.clock.WallMillis(),
	})
	if err != nil {
		m.log.Warn("fsm: could not update the recording journal", "session", s.surrogateID, "err", err)
	}
}

func (m *Machine) appendJournalEvent(s *session, kind string, wallMs int64, gameClock *int, payloadJSON string) {
	_, err := m.store.AppendEvent(background, s.surrogateID, store.Event{
		Type:        kind,
		WallMs:      wallMs,
		GameClock:   gameClock,
		PayloadJSON: payloadJSON,
		CreatedAt:   m.clock.WallMillis(),
	})
	if err != nil {
		m.log.Warn("fsm: could not append to the recording journal", "kind", kind, "session", s.surrogateID, "err", err)
	}
}

// journaledMarker is the frozen JSON shape of a journaled marker, shared by the writer here and the
// reader in crash recovery. Renaming a key would silently drop every marker recovered from a
// crash-era journal.
type journaledMarker struct {
	Type         string  `json:"type"`
	VideoOffsetS float64 `json:"videoOffsetS"`
	GameClock    *int    `json:"gameClock"`
	Label        *string `json:"label"`
	Source       string  `json:"source"`
}

func (m *Machine) markerPayload(marker PendingMarker) string {
	wire := journaledMarker{
		Type:         marker.Type,
		VideoOffsetS: marker.VideoOffsetS,
		GameClock:    marker.GameClock,
		Source:       marker.Source,
	}
	if marker.Label != "" {
		label := marker.Label
		wire.Label = &label
	}
	payload, err := json.Marshal(wire)
	if err != nil {
		m.log.Warn("fsm: could not encode a marker for the journal", "kind", marker.Type, "err", err)
		return ""
	}
	return string(payload)
}

func (m *Machine) logEveryN(counter *int, message string) {
	*counter++
	if *counter%logEvery == 1 {
		m.log.Warn(message, "attempts", *counter)
	}
}

// newSurrogateID returns a random RFC 4122 version 4 UUID.
func newSurrogateID() string {
	var b [16]byte
	rand.Read(b[:]) // never fails: crypto/rand aborts the program rather than return an error
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
