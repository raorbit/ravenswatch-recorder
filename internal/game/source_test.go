package game

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/raorbit/ravenswatch-recorder/internal/clock"
)

type rig struct {
	t       *testing.T
	dir     string
	running bool
	nanos   int64
	frames  []Frame
	source  *Source
	beat    *Heartbeat
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, dir: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(r.dir, logDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	clk := clock.New(func() int64 { return r.nanos }, func() int64 { return r.nanos / 1e6 })
	r.beat = NewHeartbeat(clk)
	r.source = NewSource(SourceOptions{
		Dir:       func() string { return r.dir },
		Running:   func() (bool, error) { return r.running, nil },
		Heartbeat: r.beat,
		OnFrame:   func(f Frame) { r.frames = append(r.frames, f) },
		Clock:     clk,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(r.source.closeLog)
	return r
}

// write appends lines to a log, as the game does.
func (r *rig) write(name string, lines ...string) {
	r.t.Helper()
	file, err := os.OpenFile(filepath.Join(r.dir, logDirName, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		r.t.Fatal(err)
	}
	defer file.Close()
	for _, line := range lines {
		if _, err := file.WriteString("00-01-00 INFO     | " + line + "\r\n"); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *rig) poll(seconds int64) {
	r.nanos += seconds * 1e9
	r.source.poll()
}

// states are the states seen, repeats folded.
func (r *rig) states() []State {
	var out []State
	for _, f := range r.frames {
		if len(out) == 0 || out[len(out)-1] != f.State {
			out = append(out, f.State)
		}
	}
	return out
}

func (r *rig) want(states ...State) {
	r.t.Helper()
	got := r.states()
	if len(got) != len(states) {
		r.t.Fatalf("states %v, want %v", got, states)
	}
	for i := range got {
		if got[i] != states[i] {
			r.t.Fatalf("states %v, want %v", got, states)
		}
	}
}

const (
	lobbyLine   = "Lobby | Host: true | Enter | StateHeroSelection"
	loadingLine = "LevelGs::StateLoadingResource - Loading level Map_Dark_Hills_LiveOps_Update5.level.ot"
	inGameLine  = "LevelGs::StateInGame"
	overLine    = "LevelGs::StateSpawnUiOut"
	firstLog    = "logs_2026-12-27_23h-33m-30s.txt"
	secondLog   = "logs_2026-12-28_10h-00m-00s.txt"
)

func TestARunIsFollowedFromTheLobbyToItsEnd(t *testing.T) {
	r := newRig(t)
	r.poll(1)
	r.running = true
	r.write(firstLog, lobbyLine)
	r.poll(3)
	r.write(firstLog, loadingLine)
	r.poll(1)
	r.write(firstLog, inGameLine, "Seed : 42")
	r.poll(1)
	r.write(firstLog, overLine)
	r.poll(1)
	r.want(StateLobby, StateLoading, StateInRun, StateRunOver)
	last := r.frames[len(r.frames)-1]
	if last.RunID != 42 || last.Chapter != 1 || !r.beat.IsAlive() {
		t.Fatalf("last frame %+v, alive %v", last, r.beat.IsAlive())
	}
}

// One read can hold the end of a run and the start of the next, after a start that kept the reader
// waiting. Both have to be seen, or two runs would share a recording.
func TestChangesReadTogetherAreSentOneByOne(t *testing.T) {
	r := newRig(t)
	r.running = true
	r.write(firstLog, loadingLine, inGameLine)
	r.poll(3)
	r.write(firstLog, overLine, lobbyLine, loadingLine)
	r.poll(1)
	r.want(StateInRun, StateRunOver, StateLobby, StateLoading)
}

func TestTheStateIsRepeatedSoARefusedStartIsRetried(t *testing.T) {
	r := newRig(t)
	r.running = true
	r.write(firstLog, loadingLine)
	for range 5 {
		r.poll(1)
	}
	if len(r.frames) < 5 {
		t.Fatalf("%d frames in 5 seconds", len(r.frames))
	}
}

// The newest log before the game starts is an old session's. It may end in the middle of a run, if
// the game crashed, and must not start a recording.
func TestAnOldLogIsNeverFollowed(t *testing.T) {
	r := newRig(t)
	r.write(firstLog, loadingLine, inGameLine)
	r.poll(1)
	r.running = true
	r.poll(3)
	r.poll(3)
	if len(r.frames) != 0 {
		t.Fatalf("frames from the old log: %+v", r.frames)
	}
	r.write(secondLog, lobbyLine)
	r.poll(1)
	r.want(StateLobby)
}

// The game makes its log within moments of starting, sooner than the next routine look at the
// processes. It must not pass for an old session's.
func TestALogThatAppearsBeforeTheGameIsNoticedIsStillFollowed(t *testing.T) {
	r := newRig(t)
	r.write(firstLog, loadingLine, inGameLine)
	r.poll(3)
	r.running = true
	r.write(secondLog, lobbyLine)
	r.poll(1)
	r.want(StateLobby)
}

// An app started with the game already in a run goes straight to where the run is.
func TestAnAppStartedMidRunCatchesUp(t *testing.T) {
	r := newRig(t)
	r.running = true
	r.write(firstLog, lobbyLine, loadingLine, inGameLine, "Seed : 1", overLine, lobbyLine, loadingLine, inGameLine, "Seed : 2")
	r.poll(1)
	r.want(StateInRun)
	if got := r.frames[0]; got.RunID != 2 || got.Chapter != 1 {
		t.Fatalf("caught up to %+v", got)
	}
}

func TestTheGameClosingMidRunEndsTheRun(t *testing.T) {
	r := newRig(t)
	r.running = true
	r.write(firstLog, loadingLine, inGameLine)
	r.poll(3)
	r.running = false
	r.poll(3)
	r.want(StateInRun) // one look that misses the game could be a hiccup
	r.poll(3)
	r.want(StateInRun, StateClosed)
	sent := len(r.frames)
	r.poll(30)
	if len(r.frames) != sent || r.beat.IsAlive() {
		t.Fatal("still following a game that has closed")
	}
	// The same log must not be picked up again when the game starts and hasn't made its new one yet.
	r.running = true
	r.poll(3)
	if len(r.frames) != sent {
		t.Fatal("the closed session's log was followed again")
	}
}

// The recording goes on past the end of a run, so it has to hear of the game closing then as well.
func TestTheGameClosingAfterARunIsSaidToo(t *testing.T) {
	r := newRig(t)
	r.running = true
	r.write(firstLog, loadingLine, inGameLine, overLine)
	r.poll(3)
	r.running = false
	r.poll(3)
	r.poll(3)
	r.want(StateRunOver, StateClosed)
}

func TestALineWrittenInTwoPartsIsReadWhole(t *testing.T) {
	r := newRig(t)
	r.running = true
	r.write(firstLog, lobbyLine)
	r.poll(3)
	path := filepath.Join(r.dir, logDirName, firstLog)
	for _, part := range []string{"00-01-00 INFO     | LevelGs::StateLoadingRes", "ource - Loading level Map_Avalon_X.level.ot\r\n"} {
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		file.WriteString(part)
		file.Close()
		r.poll(1)
	}
	r.want(StateLobby, StateLoading)
	if last := r.frames[len(r.frames)-1]; last.Level != "Map_Avalon_X" {
		t.Fatalf("level %q", last.Level)
	}
}

// The game must stay free to do what it likes with its log while the recorder has it open.
func TestAnOpenFileCanStillBeWrittenRenamedAndDeleted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.txt")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := openShared(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := os.WriteFile(path, []byte("new"), 0o644); err != nil {
		t.Errorf("write: %v", err)
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Errorf("rename: %v", err)
	}
	if err := os.Remove(path + ".old"); err != nil {
		t.Errorf("delete: %v", err)
	}
}
