package fsm

import "github.com/raorbit/ravenswatch-recorder/internal/game"

// session is the recording in flight, owned by the Machine under its lock.
//
// recordConfirmedNanos is the monotonic anchor every marker offset is measured from.
// recordConfirmedWallMs is the matching wall-clock stamp for storage and display. surrogateID keys
// the recording before the run's seed is known.
//
// The latest run id, level and chapter are kept here so finalize can still write them when the last
// frame, from the lobby, has none.
type session struct {
	surrogateID           string
	recordConfirmedWallMs int64
	recordConfirmedNanos  int64
	recordStartedWallMs   int64
	// obsEpoch is the last OBS connection the output was seen active on, from the confirmed start on, so
	// supervision can tell an output that died with its OBS from one that OBS stopped while running.
	obsEpoch uint64

	lastFrame *game.Frame
	tagger    *taggerState
	markers   []PendingMarker
	pauses    []pauseSpan

	runID   int64
	level   string
	chapter int

	// thumbPath is the latest thumbnail taken mid-run, and thumbDueNanos when to take the next.
	thumbPath     string
	thumbDueNanos int64

	// runOver is set once the run has ended, and stopDueNanos is then when to stop recording.
	runOver      bool
	stopDueNanos int64

	outputBytesSeen   bool
	outputBytes       int64
	outputGrewAtNanos int64
}

func newSession() *session {
	return &session{tagger: newTaggerState()}
}

// pauseSpan is a buffered pause in wall-clock milliseconds. end is nil only while the pause is open.
type pauseSpan struct {
	start int64
	end   *int64
}

// observeOutputBytes records OBS's latest written-bytes count and returns how long it has gone
// without growing, or 0 if it just grew or this is the first reading.
func (s *session) observeOutputBytes(bytes, nowNanos int64) int64 {
	if !s.outputBytesSeen || bytes > s.outputBytes {
		s.outputBytesSeen = true
		s.outputBytes = bytes
		s.outputGrewAtNanos = nowNanos
		return 0
	}
	return (nowNanos - s.outputGrewAtNanos) / 1_000_000
}

func (s *session) hasOpenPause() bool {
	return len(s.pauses) > 0 && s.pauses[len(s.pauses)-1].end == nil
}

// openPause starts a span on a false-to-true paused edge. A stutter in the flag can't nest spans.
func (s *session) openPause(startWall int64) {
	if s.hasOpenPause() {
		return
	}
	s.pauses = append(s.pauses, pauseSpan{start: startWall})
}

// closePause ends the open span. The clamp means a backward wall-clock step between the two edges
// collapses the span to zero width rather than storing an end before its start.
func (s *session) closePause(endWall int64) {
	if !s.hasOpenPause() {
		return
	}
	open := &s.pauses[len(s.pauses)-1]
	end := max(open.start, endWall)
	open.end = &end
}

// drainPauses returns the spans for persistence, closing a span still open at finalize.
func (s *session) drainPauses(finalizeWall int64) []pauseSpan {
	if s.hasOpenPause() {
		s.closePause(finalizeWall)
	}
	return s.pauses
}

// observe keeps the run's facts from a frame. A frame without one leaves the last good value alone.
func (s *session) observe(frame *game.Frame) {
	if frame.RunID != 0 {
		s.runID = frame.RunID
	}
	if frame.Level != "" {
		s.level = frame.Level
	}
	if frame.Chapter != 0 {
		s.chapter = frame.Chapter
	}
}
