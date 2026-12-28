// Package appinfo is the app's identity: its name, the port it claims and where it keeps its files.
// They are its own, so it runs beside the Dota recorder it was made from.
package appinfo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	// ProductName is the name Windows shows for the app: the tray tooltip, the window title, the
	// toast sender and the Add/Remove Programs entry.
	ProductName = "Ravenswatch Recorder"

	// UniqueID keys the single-instance lock.
	UniqueID = "dev.ravenrec.recorder"

	// BridgePort serves the REST and WebSocket API to the window.
	// frontend/src/api/client.ts, wails-bridge.ts and the CSP in frontend/index.html name it too.
	BridgePort = 3244

	// OBSVersion is the bundled OBS. tools/fetch-obs downloads this one, and the first-run copy stamps
	// it, so bumping it re-copies OBS on the next launch.
	OBSVersion = "32.1.2"

	// BundledOBSEnv overrides where the read-only copy of OBS is found.
	BundledOBSEnv = "RAVENREC_OBS_SOURCE"

	// FFmpegEnv overrides which ffmpeg cuts clips.
	FFmpegEnv = "RAVENREC_FFMPEG_PATH"

	// ReleaseOwner and ReleaseRepo name the GitHub repository the app would update itself from. It is
	// private and has no releases yet, so no build does.
	ReleaseOwner = "raorbit"
	ReleaseRepo  = "ravenswatch-recorder"

	// uninstallerName is the file an installer would write beside the exe.
	uninstallerName = "uninstall.exe"

	dataDirName     = "ravenswatch-recorder"
	databaseName    = "ravenswatch-recorder.sqlite"
	videoFolderName = "RavenswatchRec"
)

// Version is stamped at link time (see the Taskfile). A plain go build reports "dev".
var Version = "dev"

// IsInstalledBuild reports whether this is a copy the installer put on the machine, as opposed to a
// build sitting in a source tree. Only an installed copy updates itself: from a build
// folder, an update would install over the real app. A release version alone doesn't tell them apart, because `task
// build` stamps one too, so the installer's own uninstaller beside the exe is the evidence.
func IsInstalledBuild() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return isInstalled(Version, filepath.Dir(exe))
}

// IsReleaseBuild reports whether this is a finished build rather than a development or debugging one.
// `task build` makes one, and there is no installer yet, so it is the one that starts at sign-in.
func IsReleaseBuild() bool { return isInstalledVersion(Version) }

func isInstalled(version, exeDir string) bool {
	if !isInstalledVersion(version) {
		return false
	}
	info, err := os.Stat(filepath.Join(exeDir, uninstallerName))
	return err == nil && info.Mode().IsRegular()
}

func isInstalledVersion(version string) bool {
	return version != "dev" && !strings.HasSuffix(version, "-dev") && !strings.HasSuffix(version, "-debug")
}

// DataDir returns %APPDATA%\ravenswatch-recorder.
func DataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate the user config dir: %w", err)
	}
	return filepath.Join(base, dataDirName), nil
}

// LogDir returns the directory holding the app's log file.
func LogDir() (string, error) {
	return underDataDir("log")
}

// UpdatesDir returns where a downloaded installer waits to be run. The uninstaller removes it.
func UpdatesDir() (string, error) {
	return underDataDir("updates")
}

// WebviewDataDir returns the WebView2 user data folder.
func WebviewDataDir() (string, error) {
	return underDataDir("webview2")
}

// DatabasePath returns the SQLite database file.
func DatabasePath() (string, error) {
	return underDataDir(databaseName)
}

// OBSDir returns the writable portable OBS, %LOCALAPPDATA%\ravenswatch-recorder\obs. It's
// large and can be regenerated, so it doesn't belong in the roaming profile.
func OBSDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate the local app data dir: %w", err)
	}
	return filepath.Join(base, dataDirName, "obs"), nil
}

// DefaultVideoDir returns where recordings go until the user picks somewhere else: RavenswatchRec
// under Videos. The known-folder lookup follows a Videos folder moved to another drive.
func DefaultVideoDir() (string, error) {
	videos, err := windows.KnownFolderPath(windows.FOLDERID_Videos, 0)
	if err == nil {
		return filepath.Join(videos, videoFolderName), nil
	}
	home, homeErr := os.UserHomeDir()
	if homeErr != nil {
		return "", fmt.Errorf("locate the videos folder: %w", err)
	}
	return filepath.Join(home, "Videos", videoFolderName), nil
}

// BundledOBSDir returns the read-only OBS to copy from, or blank if there is none: the override, then
// beside the executable as an install lays it out, then the fetched copy in a development tree.
func BundledOBSDir() string {
	if dir := os.Getenv(BundledOBSEnv); dir != "" {
		return dir
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "obs"), filepath.Join(dir, "..", "build", "obs", "obs-portable"))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "build", "obs", "obs-portable"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

// FFmpegPath returns the ffmpeg that cuts clips: the override if that file exists, then beside the
// executable as an install lays it out, then the fetched copy in a development tree. With none of
// those it is plain "ffmpeg", left for the PATH to resolve, so a clip fails with a clear error from
// the launch rather than here.
func FFmpegPath() string {
	var candidates []string
	if override := os.Getenv(FFmpegEnv); override != "" {
		candidates = append(candidates, override)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "ffmpeg", "ffmpeg.exe"),
			filepath.Join(dir, "..", "build", "ffmpeg", "ffmpeg.exe"))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "build", "ffmpeg", "ffmpeg.exe"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return "ffmpeg"
}

func underDataDir(name string) (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}
