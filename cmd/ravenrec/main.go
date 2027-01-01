// Command ravenrec is the app: one process holding the recorder core, the tray and, while it is open,
// the window.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/raorbit/ravenswatch-recorder/build"
	"github.com/raorbit/ravenswatch-recorder/frontend"
	"github.com/raorbit/ravenswatch-recorder/internal/appinfo"
	"github.com/raorbit/ravenswatch-recorder/internal/bridge"
	"github.com/raorbit/ravenswatch-recorder/internal/core"
	"github.com/raorbit/ravenswatch-recorder/internal/game"
	"github.com/raorbit/ravenswatch-recorder/internal/logging"
	"github.com/raorbit/ravenswatch-recorder/internal/shell"
	"github.com/raorbit/ravenswatch-recorder/internal/update"
)

func main() {
	os.Exit(run())
}

func run() int {
	logDir, err := appinfo.LogDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ravenrec:", err)
		showStartupFailure(err, "", "")
		return 1
	}
	logger, wailsLogger, logFile := logging.New(logDir)
	defer logFile.Close()

	if err := serve(logger, wailsLogger, logDir); err != nil {
		var updating *updatingInstead
		if errors.As(err, &updating) {
			logger.Info("ravenrec: exiting for the update", "version", updating.version)
			return 0
		}
		logger.Error("ravenrec: exiting", "err", err)
		// Only a newer version can put right a start that fails, and only this start can fetch it.
		installing, newer := rescueByUpdating(logger)
		if installing {
			return 1
		}
		// On a hidden launch too: that is the one nobody would otherwise notice.
		showStartupFailure(err, logDir, newer)
		return 1
	}
	return 0
}

// keepCrashTrace sends what the runtime prints as the process dies, from a panic nothing recovered or
// a fatal error in any goroutine, to a file beside the log, and says so when the last run left one.
// A crash ends the recording with the app, and the release build has no stderr to print it to. It
// reports whether the last run crashed.
func keepCrashTrace(logger *slog.Logger, logDir string) (lastRunCrashed bool) {
	file, lastCrash, err := logging.OpenCrashFile(logDir)
	if lastCrash != "" {
		logger.Warn("ravenrec: the last run crashed, and the runtime's account of it is kept", "file", lastCrash)
	}
	if err != nil {
		logger.Warn("ravenrec: a crash in this run won't leave a trace", "err", err)
		return lastCrash != ""
	}
	// SetCrashOutput keeps a duplicate of the handle, so this one can go.
	defer file.Close()
	if err := debug.SetCrashOutput(file, debug.CrashOptions{}); err != nil {
		logger.Warn("ravenrec: a crash in this run won't leave a trace", "err", err)
	}
	return lastCrash != ""
}

func serve(logger, wailsLogger *slog.Logger, logDir string) error {
	logger.Info("ravenrec: starting", "version", appinfo.Version, "pid", os.Getpid())
	if keepCrashTrace(logger, logDir) && autoUpdateOn() {
		// A version that crashes at every start never reaches its updater's first check, two minutes
		// in. So after a crash the newer version is looked for first, and installed if there is one.
		// With auto-update off nothing would come of finding one, so GitHub isn't asked.
		if installing, version := rescueByUpdating(logger); installing {
			return &updatingInstead{version: version}
		}
	}

	webviewData, err := appinfo.WebviewDataDir()
	if err != nil {
		return err
	}
	token, err := bridge.NewToken()
	if err != nil {
		return fmt.Errorf("mint the bridge token: %w", err)
	}
	options, err := recorderOptions(logger)
	if err != nil {
		return err
	}
	options.BridgeToken = token
	// The preferences the shell owns live beside the settings, in a file of their own.
	prefs := update.NewPrefs(options.DataDir)

	servers := &loopbackServers{log: logger}
	var recorder *core.Core
	status := func() (shell.StatusReading, bool) {
		if recorder == nil {
			return shell.StatusReading{}, false
		}
		return statusReading(recorder.Status()), true
	}
	updates, stopUpdates := context.WithCancel(context.Background())
	defer stopUpdates()
	// Once, whichever way the app goes: its own quit, or a failure after the recorder has started,
	// which would otherwise leave OBS and the recorder's loops running until the process exits.
	shutdown := sync.OnceFunc(func() {
		stopUpdates()
		// The listeners first, so no frame reaches a recorder that's closing.
		servers.shutdown()
		if recorder != nil {
			recorder.Shutdown()
		}
	})
	app := shell.New(shell.Config{
		Hidden:         slices.Contains(os.Args[1:], shell.HiddenFlag),
		DryRun:         options.DryRun,
		BridgeToken:    token,
		Assets:         frontend.Assets(),
		Icon:           build.Icon,
		WebviewDataDir: webviewData,
		Logger:         logger,
		WailsLogger:    wailsLogger,
		OnShutdown:     shutdown,
		Status:         status,
		Prefs:          prefs,
		// Wails ends the process right after a failure it can't go on from, with no shutdown of its
		// own. The shell has run the one above by then.
		OnFatal: func(err error) { showFatalFailure(err, logDir) },
	})
	// Only now: shell.New exits a second launch, which must never get as far as the database, crash
	// recovery or this port.
	//
	// The port comes before the recorder, so a launch that can't have it stops before it has opened the
	// database. A request that arrives before the recorder is up waits for it.
	bridgeListener, err := servers.listen("bridge", appinfo.BridgePort)
	if err != nil {
		return err
	}
	// After an unattended update the new version comes back the way the old one was: in the tray.
	if update.ConsumeRelaunchHiddenMarker(options.DataDir, time.Now()) {
		app.StartHidden()
	}
	recorder, err = core.Start(options)
	if err != nil {
		servers.shutdown()
		return err
	}
	defer shutdown()
	servers.serve("bridge", bridgeListener, recorder.BridgeHandler())
	startUpdater(updates, logger, app, prefs, options.DataDir, status)
	return app.Run()
}

// statusReading picks out what the shell reads of the recorder: the background toasts and the gates
// in front of an update.
func statusReading(status bridge.StatusSnapshot) shell.StatusReading {
	reading := shell.StatusReading{Recording: status.OBS.Recording, FSMState: status.FSM.State, OBSWanted: status.OBS.Wanted}
	reading.PendingDeletes = len(status.Deletes.MatchIDs) + len(status.Deletes.ClipIDs)
	if low := status.Storage.LowDisk; low != nil {
		reading.LowDisk = &shell.LowDiskReading{FreeBytes: low.FreeBytes, ObservedAtMs: low.ObservedAtMs}
	}
	return reading
}

func recorderOptions(logger *slog.Logger) (core.Options, error) {
	dataDir, err := appinfo.DataDir()
	if err != nil {
		return core.Options{}, err
	}
	database, err := appinfo.DatabasePath()
	if err != nil {
		return core.Options{}, err
	}
	videoDir, err := appinfo.DefaultVideoDir()
	if err != nil {
		return core.Options{}, err
	}
	obsDir, err := appinfo.OBSDir()
	if err != nil {
		return core.Options{}, err
	}
	return core.Options{
		DataDir:         dataDir,
		DatabasePath:    database,
		DefaultVideoDir: videoDir,
		OBSRoot:         obsDir,
		OBSSource:       appinfo.BundledOBSDir(),
		OBSVersion:      appinfo.OBSVersion,
		FFmpegPath:      appinfo.FFmpegPath(),
		SteamRegistry:   game.WindowsRegistry{},
		ProgramFilesX86: os.Getenv("ProgramFiles(x86)"),
		DryRun:          slices.Contains(os.Args[1:], shell.DryRunFlag),
		BridgeOrigins:   bridge.DefaultOrigins,
		Version:         appinfo.Version,
		Logger:          logger,
	}, nil
}

// loopbackServers runs the app's HTTP servers. Binding to 127.0.0.1 keeps them off the LAN and away
// from the Windows Firewall prompt.
type loopbackServers struct {
	log     *slog.Logger
	servers []*http.Server
	// held are the ports opened and not yet served.
	held []net.Listener
}

// listen opens a loopback port without answering on it yet, so the app can hold its ports before it
// touches its data. serve answers on it, and shutdown lets go of one that was never served.
func (l *loopbackServers) listen(name string, port int) (net.Listener, error) {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, &listenError{name: name, port: port, err: err}
	}
	l.held = append(l.held, listener)
	return listener, nil
}

// serve answers on a port listen opened.
func (l *loopbackServers) serve(name string, listener net.Listener, handler http.Handler) {
	l.held = slices.DeleteFunc(l.held, func(held net.Listener) bool { return held == listener })
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ErrorLog:          slog.NewLogLogger(l.log.Handler(), slog.LevelWarn),
	}
	l.servers = append(l.servers, server)
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			l.log.Error("ravenrec: server stopped", "server", name, "err", err)
		}
	}()
	l.log.Info("ravenrec: listening", "server", name, "address", listener.Addr().String())
}

func (l *loopbackServers) shutdown() {
	for _, listener := range l.held {
		if err := listener.Close(); err != nil {
			l.log.Warn("ravenrec: closing a port that was never served", "err", err)
		}
	}
	l.held = nil
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, server := range l.servers {
		if err := server.Shutdown(ctx); err != nil {
			l.log.Warn("ravenrec: server shutdown", "err", err)
		}
	}
}
