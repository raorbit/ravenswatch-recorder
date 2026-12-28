package fsm

import "github.com/raorbit/ravenswatch-recorder/internal/game"

// The kinds of timeline marker.
const (
	markerChapter = "chapter"
	markerManual  = "manual"
)

// PendingMarker is a timeline marker detected live and not yet persisted. The offset is already
// resolved against the record-confirmed anchor. GameClock is unused by Ravenswatch, whose log has no
// in-game clock.
type PendingMarker struct {
	Type         string
	VideoOffsetS float64
	GameClock    *int
	Label        string
	Source       string
}

// taggerState is what the tagger carries across frames of one recording.
type taggerState struct {
	// chapter is the last chapter marked. It is what keeps a chapter to one marker.
	chapter int
}

func newTaggerState() *taggerState { return &taggerState{} }

// offsetSeconds is where an event lands in the recorded file: the monotonic time between OBS
// confirming the start and the event, clamped to [0, durationS].
func offsetSeconds(eventNanos, recordConfirmedNanos int64, durationS float64) float64 {
	raw := float64(eventNanos-recordConfirmedNanos) / 1e9
	if raw < 0 {
		return 0
	}
	if raw > durationS {
		return durationS
	}
	return raw
}

// diff marks the moment a chapter starts to be played. A recording that begins partway through a
// chapter gets that chapter's marker where it begins, so every part of a run says where it is.
func diff(curr *game.Frame, state *taggerState, recordConfirmedNanos int64, durationS float64) []PendingMarker {
	if curr.State != game.StateInRun || curr.Chapter <= state.chapter {
		return nil
	}
	state.chapter = curr.Chapter
	return []PendingMarker{{
		Type:         markerChapter,
		VideoOffsetS: offsetSeconds(curr.MonotonicNanos, recordConfirmedNanos, durationS),
		Label:        game.LevelName(curr.Level),
		Source:       "log",
	}}
}
