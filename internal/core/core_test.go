package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/raorbit/ravenswatch-recorder/internal/bridge"
	"github.com/raorbit/ravenswatch-recorder/internal/retention"
	"github.com/raorbit/ravenswatch-recorder/internal/store"
)

var background = context.Background()

const testBridgeToken = "test-token"

// fakeGame is an install folder in a temp folder, whose log and save the test writes the way the game
// does, and a process that runs when the test says so.
type fakeGame struct {
	t       *testing.T
	dir     string
	running atomic.Bool
	log     string
}

func newFakeGame(t *testing.T, dir string) *fakeGame {
	t.Helper()
	g := &fakeGame{t: t, dir: filepath.Join(dir, "Ravenswatch"), log: "logs_2026-12-27_23h-33m-30s.txt"}
	for _, folder := range []string{"_Logs", "_Save"} {
		if err := os.MkdirAll(filepath.Join(g.dir, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

const (
	lobby     = "Lobby | Host: true | Enter | StateHeroSelection"
	loading   = "LevelGs::StateLoadingResource - Loading level Map_Dark_Hills_LiveOps_Update5.level.ot"
	playing   = "LevelGs::StateInGame"
	nextLevel = "LevelGs::StateSpawnUiTransition"
	loading2  = "LevelGs::StateLoadingResource - Loading level Map_Storm_Island_LiveOps_Update5.level.ot"
	runOver   = "LevelGs::StateSpawnUiOut"
)

func (g *fakeGame) write(lines ...string) {
	g.t.Helper()
	file, err := os.OpenFile(filepath.Join(g.dir, "_Logs", g.log), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		g.t.Fatal(err)
	}
	defer file.Close()
	for _, line := range lines {
		if _, err := file.WriteString("00-01-00 INFO     | " + line + "\r\n"); err != nil {
			g.t.Fatal(err)
		}
	}
}

// save writes Geppetto's totals the way the game lays them out, played on Nightmare.
func (g *fakeGame) save(runs, wins, losses uint32) {
	g.t.Helper()
	mark := []byte{0x11, 0x11, 0xbb, 0xaa}
	id, _ := hex.DecodeString("20fc95f8c0bc284cb897a304d43756b3")
	data := binary.LittleEndian.AppendUint32(bytes.Clone(mark), 8)
	data = append(data, id...)
	for _, v := range []uint32{1, 0x41000000, runs, wins, losses} {
		data = binary.LittleEndian.AppendUint32(data, v)
	}
	data = append(data, mark...)
	for _, v := range []uint32{12, 3, 3, 6} {
		data = binary.LittleEndian.AppendUint32(data, v)
	}
	if err := os.WriteFile(filepath.Join(g.dir, "_Save", "Profile_1.ob"), data, 0o644); err != nil {
		g.t.Fatal(err)
	}
}

// eventually waits for something the recorder does on its own time.
func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startDryRun(t *testing.T, dir string) *Core {
	t.Helper()
	return startWithGame(t, dir, newFakeGame(t, dir))
}

func startWithGame(t *testing.T, dir string, g *fakeGame) *Core {
	t.Helper()
	settings, err := json.Marshal(map[string]string{"gameDir": g.dir, "markerHotkey": ""})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data", "settings.json"), settings, 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Start(Options{
		DataDir:         filepath.Join(dir, "data"),
		DatabasePath:    filepath.Join(dir, "data", "ravenswatch-recorder.sqlite"),
		DefaultVideoDir: filepath.Join(dir, "video"),
		DryRun:          true,
		GameRunning:     func() (bool, error) { return g.running.Load(), nil },
		BridgeToken:     testBridgeToken,
		Version:         "1.2.3",
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(c.Shutdown)
	return c
}

// The whole of it, over the files the game writes: a run is recorded from its first loading screen to
// its end, each chapter gets its marker, an open window hears of it, and the save written afterwards
// says who was played and how it went.
func TestARunIsRecordedAndThenGetsItsOutcome(t *testing.T) {
	dir := t.TempDir()
	g := newFakeGame(t, dir)
	g.save(135, 12, 122)
	c := startWithGame(t, dir, g)
	if c.live != nil {
		t.Fatal("a dry run must never build the OBS side")
	}
	state := func() string { return bridgeGet[bridge.StatusSnapshot](t, c, "/status").FSM.State }
	if got := bridgeGet[bridge.StatusSnapshot](t, c, "/status"); got.Game.Connected || got.FSM.State != "IDLE" {
		t.Fatalf("status before the game = %+v", got)
	}
	conn := dialBridge(t, c)
	type heroes struct {
		Heroes []struct{ Runs int } `json:"heroes"`
	}
	eventually(t, "the save is read", func() bool { return len(bridgeGet[heroes](t, c, "/game").Heroes) == 1 })

	g.running.Store(true)
	g.write(lobby)
	eventually(t, "the game is seen", func() bool { return c.Status().Game.Connected })
	if got := state(); got != "IDLE" {
		t.Fatalf("%s in the lobby", got)
	}
	g.write(loading)
	eventually(t, "the recording starts", func() bool { return state() == "RECORDING" })
	if unfinished, err := c.db.FindUnfinished(background); err != nil || len(unfinished) != 1 {
		t.Fatalf("journal = %d rows, err = %v", len(unfinished), err)
	}
	g.write(playing, "Seed : 1329338093", nextLevel, loading2, playing, "Seed : 1329338093", runOver, lobby)
	// The game saves while the recording goes on for the scoreboard, and the next run then ends it.
	g.save(136, 13, 122)
	eventually(t, "the save is read again", func() bool { return bridgeGet[heroes](t, c, "/game").Heroes[0].Runs == 136 })
	if got := state(); got != "RECORDING" {
		t.Fatalf("%s right after the run", got)
	}
	g.write(loading)
	eventually(t, "the recording ends", func() bool { return len(bridgeGet[[]any](t, c, "/matches")) == 1 })

	type row struct {
		ID         int64
		RunID      int64
		HeroName   *string
		Result     *string
		Difficulty *int
		LevelName  string
		Chapter    int
	}
	rows := bridgeGet[[]row](t, c, "/matches")
	if len(rows) != 1 || rows[0].RunID != 1329338093 || rows[0].Chapter != 2 || rows[0].LevelName != "Storm Island" {
		t.Fatalf("rows = %+v", rows)
	}
	markers := bridgeGet[[]struct{ Type, Label string }](t, c, "/matches/"+strconv.FormatInt(rows[0].ID, 10)+"/markers")
	if len(markers) != 2 || markers[0].Label != "Dark Hills" || markers[1].Label != "Storm Island" {
		t.Fatalf("markers = %+v", markers)
	}
	eventually(t, "the next run is recorded", func() bool { return state() == "RECORDING" })
	if unfinished, err := c.db.FindUnfinished(background); err != nil || len(unfinished) != 1 {
		t.Fatalf("journal = %d rows, err = %v", len(unfinished), err)
	}

	eventually(t, "the outcome is read", func() bool { return bridgeGet[[]row](t, c, "/matches")[0].Result != nil })
	got := bridgeGet[[]row](t, c, "/matches")[0]
	if *got.Result != "win" || got.HeroName == nil || *got.HeroName != "Geppetto" || got.Difficulty == nil || *got.Difficulty != 3 {
		t.Fatalf("row = %+v", got)
	}

	// The library has no poll: without these frames an open window would not show either.
	for _, want := range []string{"match.recorded", "match.enriched"} {
		for {
			kind, _, err := readFrame(t, conn)
			if err != nil {
				t.Fatalf("no %s frame arrived: %v", want, err)
			}
			if kind == want {
				break
			}
		}
	}
}

func TestTheGameClosingMidRunKeepsTheRecording(t *testing.T) {
	dir := t.TempDir()
	g := newFakeGame(t, dir)
	c := startWithGame(t, dir, g)
	g.running.Store(true)
	g.write(lobby, loading, playing, "Seed : 7")
	eventually(t, "the recording starts", func() bool { return c.Status().FSM.State == "RECORDING" })
	g.running.Store(false)
	eventually(t, "the recording ends", func() bool { return c.Status().FSM.State == "IDLE" })
	if rows, err := c.db.FindAllMatches(background); err != nil || len(rows) != 1 || *rows[0].RunID != 7 {
		t.Fatalf("rows = %+v, err = %v", rows, err)
	}
}

func TestStartMakesTheVideoFolderOBSWillWriteInto(t *testing.T) {
	dir := t.TempDir()

	startDryRun(t, dir)

	if info, err := os.Stat(filepath.Join(dir, "video")); err != nil || !info.IsDir() {
		t.Fatalf("info = %v, err = %v", info, err)
	}
}

func TestAJournalLeftByACrashIsSettledBeforeStartReturns(t *testing.T) {
	dir := t.TempDir()
	db, err := store.OpenMigrated(background, filepath.Join(dir, "data", "ravenswatch-recorder.sqlite"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	matchID := int64(1234)
	if err := db.OpenSession(background, store.Session{
		SessionID: "left-behind", SurrogateID: "s", State: "recording", RunID: &matchID,
		RecordConfirmedWallMs: 1_000, RecordStartedWallMs: 1_000, OpenedAt: 1_000, UpdatedAt: 61_000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	c := startDryRun(t, dir)

	unfinished, err := c.db.FindUnfinished(background)
	if err != nil || len(unfinished) != 0 {
		t.Fatalf("journal = %d rows, err = %v", len(unfinished), err)
	}
	matches, err := c.db.FindAllMatches(background)
	if err != nil || len(matches) != 1 {
		t.Fatalf("matches = %d, err = %v", len(matches), err)
	}
	if matches[0].DurationS == nil || *matches[0].DurationS != 60 {
		t.Fatalf("duration = %v", matches[0].DurationS)
	}
}

func TestShutdownIsPromptWithNothingRecording(t *testing.T) {
	dir := t.TempDir()
	c, err := Start(Options{
		DataDir:         filepath.Join(dir, "data"),
		DatabasePath:    filepath.Join(dir, "data", "ravenswatch-recorder.sqlite"),
		DefaultVideoDir: filepath.Join(dir, "video"),
		DryRun:          true,
		BridgeToken:     testBridgeToken,
		Version:         "1.2.3",
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	c.Shutdown()

	if elapsed := time.Since(started); elapsed >= shutdownGrace {
		t.Fatalf("shutdown took %v", elapsed)
	}
}

func TestStartRefusesToRunWithoutABridgeToken(t *testing.T) {
	dir := t.TempDir()
	c, err := Start(Options{
		DataDir:         filepath.Join(dir, "data"),
		DatabasePath:    filepath.Join(dir, "data", "ravenswatch-recorder.sqlite"),
		DefaultVideoDir: filepath.Join(dir, "video"),
		DryRun:          true,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err == nil {
		c.Shutdown()
		t.Fatal("Start with no bridge token succeeded; the window's API must not run open")
	}
	// The database has to be closed again, or the temp folder can't be removed.
	if err := os.Remove(filepath.Join(dir, "data", "ravenswatch-recorder.sqlite")); err != nil {
		t.Fatalf("the database was left open: %v", err)
	}
}

// bridgeGet reads a route of the window's API the way the window does.
func bridgeGet[T any](t *testing.T, c *Core, path string) T {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set(bridge.TokenHeader, testBridgeToken)
	recorder := httptest.NewRecorder()
	c.BridgeHandler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET %s = %d (%s)", path, recorder.Code, recorder.Body.String())
	}
	var body T
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET %s: %v (%s)", path, err, recorder.Body.String())
	}
	return body
}

func dialBridge(t *testing.T, c *Core) *websocket.Conn {
	t.Helper()
	server := httptest.NewServer(c.BridgeHandler())
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(background, 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws?token="+testBridgeToken, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

// readFrame returns the next frame's type and payload.
func readFrame(t *testing.T, conn *websocket.Conn) (string, map[string]any, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(background, 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		return "", nil, err
	}
	var frame struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("frame: %v (%s)", err, data)
	}
	return frame.Type, frame.Payload, nil
}

// A dry run has no video to cut, so the refusal is the proof: it comes from the clip service, with
// its reason, rather than from a route with nothing behind it.
func TestTheWindowsClipRequestReachesTheClipService(t *testing.T) {
	c := startDryRun(t, t.TempDir())
	id, err := c.db.InsertMatch(background, store.NewMatch{CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/matches/"+strconv.FormatInt(id, 10)+"/clips",
		strings.NewReader(`{"startOffsetS": 5, "endOffsetS": 15}`))
	request.Header.Set(bridge.TokenHeader, testBridgeToken)
	recorder := httptest.NewRecorder()
	c.BridgeHandler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "no recorded video") {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestShutdownDisconnectsAnOpenWindow(t *testing.T) {
	dir := t.TempDir()
	c, err := Start(Options{
		DataDir:         filepath.Join(dir, "data"),
		DatabasePath:    filepath.Join(dir, "data", "ravenswatch-recorder.sqlite"),
		DefaultVideoDir: filepath.Join(dir, "video"),
		DryRun:          true,
		BridgeToken:     testBridgeToken,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	conn := dialBridge(t, c)
	if _, _, err := readFrame(t, conn); err != nil {
		t.Fatal(err)
	}

	c.Shutdown()

	if _, _, err := readFrame(t, conn); err == nil {
		t.Fatal("the window's socket was still open after Shutdown")
	}
}

// A dry run watches matches another app is recording, and may be shown that app's library. Sweeping or
// archiving there would delete or move recordings that aren't this app's to manage.
func TestADryRunNeverRunsRetention(t *testing.T) {
	c := startDryRun(t, t.TempDir())

	if c.sweeper != nil {
		t.Fatal("a dry run built the retention sweeper")
	}
	if got := c.Status().Storage.LowDisk; got != nil {
		t.Fatalf("low disk = %+v from a recorder with no free-space check", got)
	}
}

func TestALowDiskObservationKeepsItsFieldsInTheStatus(t *testing.T) {
	if got := lowDiskStatus(nil); got != nil {
		t.Fatalf("a healthy drive became %+v", got)
	}

	got := lowDiskStatus(&retention.LowDisk{FreeBytes: 1 << 30, ThresholdBytes: 5 << 30, Message: "Low disk space", ObservedAtMs: 7})

	want := bridge.LowDisk{FreeBytes: 1 << 30, ThresholdBytes: 5 << 30, Message: "Low disk space", ObservedAtMs: 7}
	if got == nil || *got != want {
		t.Fatalf("status = %+v, want %+v", got, want)
	}
}

// The settings pages open in a dry run too, where there is no OBS to ask.
func TestADryRunAnswersTheSettingsPagesWithNothingFromOBS(t *testing.T) {
	c := startDryRun(t, t.TempDir())

	preview := bridgeGet[map[string]any](t, c, "/obs/preview")
	if value, present := preview["dataUri"]; !present || value != nil {
		t.Fatalf("preview = %v, want an explicit null frame", preview)
	}
	if inputs := bridgeGet[[]any](t, c, "/audio/inputs?kind=input"); len(inputs) != 0 {
		t.Fatalf("inputs = %v, want none", inputs)
	}
}
