package game

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/raorbit/ravenswatch-recorder/internal/clock"
)

const (
	pollEvery = 200 * time.Millisecond

	// repeatEvery is how often the current state is sent again while nothing changes. A start that OBS
	// wasn't ready for is retried on the next frame.
	repeatEvery = time.Second

	// processEvery spaces out the looks at the process table, and goneAfter is how many of them in a
	// row must miss the game before it counts as closed.
	processEvery = 2 * time.Second
	goneAfter    = 2

	// maxPartialLine bounds what is held of a line that never ends.
	maxPartialLine = 1 << 20
)

// SourceOptions wires a Source.
type SourceOptions struct {
	// Dir is the game's install folder, or blank while it isn't known. It is asked for on every look,
	// so a folder set in the window applies at once.
	Dir func() string
	// Running reports whether the game's process exists.
	Running   func() (bool, error)
	Heartbeat *Heartbeat
	OnFrame   func(Frame)
	Clock     clock.Source
	Logger    *slog.Logger
}

// Source follows the game's log and hands the recorder a Frame for each change and about one a second
// in between.
//
// The game starts a new log each time it launches. The newest one seen while the game wasn't running
// belongs to an earlier session, so it is never followed: its last lines could describe a run that
// ended with a crash weeks ago. A Source started with the game already running reads the log from the
// top, to learn where the run is, and only then sends where it has got to.
type Source struct {
	opts SourceOptions
	log  *slog.Logger

	running     bool
	missed      int
	lastProcess int64
	looked      bool

	stale   string // the newest log from before the game started
	path    string
	file    *os.File
	partial []byte
	tracker tracker

	lastSent int64
	warned   bool
}

// NewSource returns a Source. Run starts it.
func NewSource(opts SourceOptions) *Source {
	return &Source{opts: opts, log: opts.Logger, tracker: newTracker()}
}

// Run polls until ctx is cancelled.
func (s *Source) Run(ctx context.Context) {
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	defer s.closeLog()
	for {
		s.poll()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Source) poll() {
	now := s.opts.Clock.Nanos()
	if !s.looked || now-s.lastProcess >= int64(processEvery) {
		s.lookForTheGame()
		s.lastProcess = now
		s.looked = true
	}
	newest := s.newestLog()
	if !s.running && newest != s.stale {
		// A log that has just appeared is the game starting, and the look at the processes may be up to
		// processEvery old. Asked again now, or the new log would pass for an old session's.
		s.lookForTheGame()
	}
	if !s.running {
		s.stale = newest
		return
	}
	if newest != "" && newest != s.stale && newest != s.path {
		s.follow(newest)
	}
	if s.file == nil {
		return
	}
	s.opts.Heartbeat.Mark()
	s.read(true)
	if s.opts.Clock.Nanos()-s.lastSent >= int64(repeatEvery) {
		s.send()
	}
}

// lookForTheGame updates running. A look that fails changes nothing.
func (s *Source) lookForTheGame() {
	found, err := s.opts.Running()
	if err != nil {
		s.log.Debug("game: could not look for the game's process", "err", err)
		return
	}
	if found {
		s.missed = 0
		if !s.running {
			s.log.Info("game: Ravenswatch is running")
			s.running = true
		}
		return
	}
	if !s.running {
		return
	}
	if s.missed++; s.missed < goneAfter {
		return
	}
	s.log.Info("game: Ravenswatch has closed")
	s.running = false
	s.missed = 0
	if s.file != nil {
		s.read(true) // what it wrote as it closed
		s.endRun()
	}
	s.stale = s.path
	s.closeLog()
}

// endRun closes a run the log never ended, because the game crashed, was closed or started over.
func (s *Source) endRun() {
	if s.tracker.inRun() {
		s.tracker.state = StateRunOver
		s.send()
	}
}

// newestLog returns the newest log's path. The names carry the launch time, so they sort by age.
func (s *Source) newestLog() string {
	dir := strings.TrimSpace(s.opts.Dir())
	if dir == "" {
		return ""
	}
	logs := filepath.Join(dir, logDirName)
	entries, err := os.ReadDir(logs)
	if err != nil {
		if !s.warned {
			s.log.Warn("game: could not list the game's logs", "dir", logs, "err", err)
			s.warned = true
		}
		return ""
	}
	s.warned = false
	newest := ""
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "logs_") && strings.HasSuffix(name, ".txt") && name > newest {
			newest = name
		}
	}
	if newest == "" {
		return ""
	}
	return filepath.Join(logs, newest)
}

func (s *Source) follow(path string) {
	file, err := openShared(path)
	if err != nil {
		s.log.Debug("game: could not open the game's log yet", "path", path, "err", err)
		return
	}
	if s.file != nil {
		s.endRun()
	}
	s.closeLog()
	s.file, s.path = file, path
	s.log.Info("game: following the log", "file", filepath.Base(path))
	// What is already there is read for where the game is now, not replayed as if it just happened.
	s.read(false)
	s.send()
}

// read takes in what the game has written since the last read. With live set each change is sent as
// it is found, so a run that ended and another that started within one read are both seen.
func (s *Source) read(live bool) {
	content, err := io.ReadAll(s.file)
	if err != nil && !errors.Is(err, io.EOF) {
		s.log.Warn("game: could not read the game's log", "err", err)
	}
	if len(content) == 0 {
		return
	}
	data := append(s.partial, content...)
	for {
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			break
		}
		if s.tracker.line(string(bytes.TrimRight(data[:end], "\r"))) && live {
			s.send()
		}
		data = data[end+1:]
	}
	if len(data) > maxPartialLine {
		data = nil
	}
	s.partial = bytes.Clone(data)
}

func (s *Source) send() {
	s.lastSent = s.opts.Clock.Nanos()
	s.opts.OnFrame(s.tracker.frame(s.opts.Clock.WallMillis(), s.lastSent))
}

func (s *Source) closeLog() {
	if s.file != nil {
		s.file.Close()
	}
	s.file, s.path, s.partial = nil, "", nil
	s.tracker = newTracker()
}
