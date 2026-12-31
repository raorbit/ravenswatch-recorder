// Package windows_test checks the parts of the installer that can be run without installing anything.
// The package workflow installs and uninstalls the real one on a clean machine.
package windows_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"github.com/raorbit/ravenswatch-recorder/internal/appinfo"
	"github.com/raorbit/ravenswatch-recorder/internal/settings"
	"github.com/raorbit/ravenswatch-recorder/internal/update"
)

// The installer can't import the Go constants it repeats, so this holds it to them.
func TestTheInstallerNamesWhatTheAppNames(t *testing.T) {
	body, err := os.ReadFile("installer.nsi")
	if err != nil {
		t.Fatal(err)
	}
	dataDir, err := appinfo.DataDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`!define PRODUCT_NAME "` + appinfo.ProductName + `"`,
		`!define OBS_WS_PORT ` + strconv.Itoa(settings.ManagedOBSPort),
		`!define DATA_DIR "` + filepath.Base(dataDir) + `"`,
		`OutFile "..\..\bin\` + update.InstallerName("${VERSION}") + `"`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("installer.nsi has no %s", want)
		}
	}
}

// compileProbe builds one of the probes in testdata, a real NSIS executable around a macro the
// installer uses.
func compileProbe(t *testing.T, name string, defines ...string) string {
	t.Helper()
	makensis, err := exec.LookPath("makensis")
	if err != nil {
		// Where NSIS installs itself. Its installer doesn't add that folder to PATH.
		makensis = filepath.Join(os.Getenv("ProgramFiles(x86)"), "NSIS", "makensis.exe")
		if _, err := os.Stat(makensis); err != nil {
			t.Skip("makensis not found; install NSIS to run the installer's probes")
		}
	}
	probe := filepath.Join(t.TempDir(), "probe.exe")
	args := append([]string{"-V2", "-DOUT=" + probe}, defines...)
	args = append(args, filepath.Join("testdata", name+"-probe.nsi"))
	if out, err := exec.Command(makensis, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile the probe: %v\n%s", err, out)
	}
	return probe
}

// runProbe runs a probe with args written out as they are, because NSIS takes /D= only unquoted, and
// returns what it decided.
func runProbe(t *testing.T, probe, args string) string {
	t.Helper()
	result := filepath.Join(filepath.Dir(probe), "result.txt")
	if err := os.Remove(result); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + probe + `" ` + args}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run the probe with %s: %v\n%s", args, err, out)
	}
	got, err := os.ReadFile(result)
	if err != nil {
		t.Fatalf("the probe wrote no result: %v", err)
	}
	return string(got)
}

func TestTheInstallerReadsTheUpdatersArguments(t *testing.T) {
	probe := compileProbe(t, "update-args")
	for _, c := range []struct{ name, args, want string }{
		{"the app's updater", "/S /UPDATE", "update=1 start=1"},
		{"a silent first install", "/S", "update=0 start=0"},
		{"a first install by hand", "", "update=0 start=0"},
		{"the update flag with the pages showing", "/UPDATE", "update=1 start=0"},
		{"an install folder that only looks like a flag", `/S /D=C:\apps\UPDATE`, "update=0 start=0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := runProbe(t, probe, c.args); got != c.want {
				t.Fatalf("with %q the installer decided %q, want %q", c.args, got, c.want)
			}
		})
	}
}

// An install clears the obs folder where it installs and an uninstall removes obs and ffmpeg there,
// so it must never accept a folder holding someone else's.
func TestTheInstallerInstallsOnlyIntoAFolderItMayClear(t *testing.T) {
	// A key of the test's own, never the app's, and one per process.
	key := fmt.Sprintf(`Software\ravenrec-install-dir-probe-%d`, os.Getpid())
	probe := compileProbe(t, "install-dir", "-DUNINSTALL_KEY="+key)
	dir := filepath.Dir(probe)
	deleteKey := func() {
		if err := registry.DeleteKey(registry.CURRENT_USER, key); err != nil && !errors.Is(err, registry.ErrNotExist) {
			t.Errorf(`delete HKCU\%s: %v`, key, err)
		}
	}
	t.Cleanup(deleteKey)

	const defaultFolder = "Ravenswatch Recorder"
	lostExe := []string{"uninstall.exe", `obs\bin\64bit\obs64.exe`, `ffmpeg\ffmpeg.exe`}
	for _, c := range []struct {
		name       string
		flags      string
		folder     string   // $INSTDIR, in dir; /D= names it unless it is the default or the registered one
		registered string   // the InstallLocation the uninstall key holds, in dir; "" leaves the key out
		files      []string // what the folder holds; nil leaves it missing
		want       string
	}{
		{"a first install into the default folder", "", defaultFolder, "", nil, "usable=1"},
		{"the updater, with leftovers in the default folder", "/S /UPDATE", defaultFolder, "", lostExe, "usable=1"},
		{"a folder that doesn't exist yet", "/S", "new folder", "", nil, "usable=1"},
		{"an empty folder", "/S", "empty", "", []string{}, "usable=1"},
		{"an earlier install somewhere else", "/S", `Apps\recorder`, "", append([]string{"ravenrec.exe"}, lostExe...), "usable=1"},
		{"the updater, into the registered folder that lost its exe", "/S /UPDATE", `Apps\Rec`, `Apps\Rec`, lostExe, "usable=1"},
		{"the registered folder in another letter case", "/S", `Apps\Rec`, `APPS\rec`, lostExe, "usable=1"},
		{"a folder like an install, with the key naming another", "/S", `Apps\Old`, `Apps\Rec`, lostExe, "usable=0"},
		{"a folder holding the user's own OBS", "/S", "Tools", "", []string{`obs\bin\64bit\obs64.exe`}, "usable=0"},
		{"a typed folder holding the user's own ffmpeg", "", "My Tools", "", []string{`ffmpeg\ffprobe.exe`}, "usable=0"},
		{"another program's install", "/S", "obs-studio", "", []string{"uninstall.exe", `bin\64bit\obs64.exe`}, "usable=0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			deleteKey()
			if c.registered != "" {
				opened, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
				if err != nil {
					t.Fatal(err)
				}
				err = opened.SetStringValue("InstallLocation", filepath.Join(dir, c.registered))
				opened.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			folder := filepath.Join(dir, c.folder)
			if err := os.RemoveAll(folder); err != nil {
				t.Fatal(err)
			}
			if c.files != nil {
				if err := os.MkdirAll(folder, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range c.files {
				path := filepath.Join(folder, file)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			args := c.flags
			if c.folder != defaultFolder && c.folder != c.registered {
				args += " /D=" + folder
			}
			if got := runProbe(t, probe, args); got != c.want {
				t.Fatalf("with %s the installer decided %q, want %q", args, got, c.want)
			}
		})
	}
}

// standInEnv makes a copy of this test binary wait to be found and ended instead of running the tests.
const standInEnv = "RAVENREC_PROBE_STAND_IN"

func TestTheInstallerFindsAndEndsTheAppThisUserRuns(t *testing.T) {
	const standInName = "ravenrec-probe-stand-in.exe"
	probe := compileProbe(t, "running-app", "-DPRODUCT_EXE="+standInName)
	if got := runProbe(t, probe, ""); got != "not found" {
		t.Fatalf("with no stand-in running the installer decided %q", got)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	standIn := filepath.Join(filepath.Dir(probe), standInName)
	if err := os.WriteFile(standIn, body, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(standIn, "-test.run=^TestRunningAppStandIn$")
	cmd.Env = append(os.Environ(), standInEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})

	if got, want := runProbe(t, probe, ""), "found, taskkill exited 0"; got != want {
		t.Fatalf("with the stand-in running the installer decided %q, want %q", got, want)
	}
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the stand-in still runs after taskkill /F")
	}
}

// TestRunningAppStandIn is the stand-in, when standInEnv is set.
func TestRunningAppStandIn(t *testing.T) {
	if os.Getenv(standInEnv) != "" {
		time.Sleep(time.Minute)
	}
}
