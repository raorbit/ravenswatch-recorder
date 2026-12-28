package build

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/raorbit/ravenswatch-recorder/internal/appinfo"
)

// The identity is written in more places than the Go constants: the exe's manifest and file
// properties, the window's page and its API client, and the issue template. None of them can import a
// constant, so this holds each to it.
func TestTheIdentityIsTheSameEverywhereItIsWritten(t *testing.T) {
	dataDir, err := appinfo.DataDir()
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Base(dataDir)
	bridge := strconv.Itoa(appinfo.BridgePort)

	for _, c := range []struct {
		file string
		want []string
	}{
		{"windows/info.json", []string{
			`"ProductName": "` + appinfo.ProductName + `"`,
			`"FileDescription": "` + appinfo.ProductName + `"`,
		}},
		{"windows/wails.exe.manifest", []string{`<assemblyIdentity type="win32" name="` + appinfo.UniqueID + `" `}},
		{"../frontend/index.html", []string{
			`<title>` + appinfo.ProductName + `</title>`,
			`connect-src 'self' http://127.0.0.1:` + bridge + ` ws://127.0.0.1:` + bridge + `;`,
			`img-src 'self' data: http://127.0.0.1:` + bridge + `;`,
			`media-src 'self' http://127.0.0.1:` + bridge + `;`,
		}},
		{"../frontend/src/api/client.ts", []string{
			`const DEFAULT_BRIDGE_BASE = 'http://127.0.0.1:` + bridge + `';`,
			`const DEFAULT_WS_URL = 'ws://127.0.0.1:` + bridge + `/ws';`,
		}},
		{"../frontend/src/api/wails-bridge.ts", []string{
			`const BRIDGE_BASE = 'http://127.0.0.1:` + bridge + `';`,
			`wsUrl: 'ws://127.0.0.1:` + bridge + `/ws',`,
		}},
		{"../.github/ISSUE_TEMPLATE/bug_report.yml", []string{`%APPDATA%\` + data + `\log\`}},
	} {
		text := readText(t, c.file)
		for _, want := range c.want {
			if !strings.Contains(text, want) {
				t.Errorf("%s has no %s", c.file, want)
			}
		}
	}

	// The window may only talk to the bridge, so every loopback address in its page and its client is
	// the bridge's.
	loopback := regexp.MustCompile(`127\.0\.0\.1:(\d+)`)
	for _, file := range []string{"../frontend/index.html", "../frontend/src/api/client.ts", "../frontend/src/api/wails-bridge.ts"} {
		for _, match := range loopback.FindAllStringSubmatch(readText(t, file), -1) {
			if match[1] != bridge {
				t.Errorf("%s names 127.0.0.1:%s, which isn't the bridge's port %s", file, match[1], bridge)
			}
		}
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}
