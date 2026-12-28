// Package hotkey listens for one global key while something is being recorded, so a moment can be
// marked from inside the game.
package hotkey

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	modAlt      = 0x1
	modControl  = 0x2
	modShift    = 0x4
	modNoRepeat = 0x4000

	wmHotkey = 0x0312
	pmRemove = 0x1

	hotkeyID  = 1
	pollEvery = 50 * time.Millisecond
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	registerHotKey   = user32.NewProc("RegisterHotKey")
	unregisterHotKey = user32.NewProc("UnregisterHotKey")
	peekMessage      = user32.NewProc("PeekMessageW")
)

// Key is a parsed key with its modifiers. The zero Key is no key.
type Key struct {
	modifiers uint32
	code      uint32
}

// Parse reads a key written like "F8" or "Ctrl+Shift+M". Blank is no key. A letter or digit needs Ctrl
// or Alt, or it would be taken from the game while playing.
func Parse(text string) (Key, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Key{}, nil
	}
	parts := strings.Split(text, "+")
	var key Key
	for _, part := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "ctrl":
			key.modifiers |= modControl
		case "alt":
			key.modifiers |= modAlt
		case "shift":
			key.modifiers |= modShift
		default:
			return Key{}, fmt.Errorf("unknown modifier %q", part)
		}
	}
	name := strings.ToUpper(strings.TrimSpace(parts[len(parts)-1]))
	var number int
	switch {
	case len(name) == 1 && (name[0] >= 'A' && name[0] <= 'Z' || name[0] >= '0' && name[0] <= '9'):
		if key.modifiers&(modControl|modAlt) == 0 {
			return Key{}, fmt.Errorf("%s needs Ctrl or Alt with it", name)
		}
		key.code = uint32(name[0])
	case len(name) > 1 && name[0] == 'F' && scanFunctionKey(name[1:], &number):
		key.code = uint32(0x70 + number - 1)
	default:
		return Key{}, fmt.Errorf("unknown key %q", name)
	}
	return key, nil
}

// scanFunctionKey reads 1 to 24. F12 is refused: Windows keeps it for debuggers.
func scanFunctionKey(text string, number *int) bool {
	n := 0
	for _, r := range text {
		if r < '0' || r > '9' || n > 24 {
			return false
		}
		n = n*10 + int(r-'0')
	}
	*number = n
	return n >= 1 && n <= 24 && n != 12
}

// Options wires Run.
type Options struct {
	// Key is the key in its written form, asked for as it goes, so a change applies at once.
	Key func() string
	// Active reports whether the key is wanted now. It is only taken from other programs while it is.
	Active  func() bool
	OnPress func()
	Logger  *slog.Logger
}

type message struct {
	window  uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	x, y    int32
	private uint32
}

// Run listens until ctx is cancelled. Windows ties a hotkey to the thread that registered it, so the
// whole loop stays on one.
func Run(ctx context.Context, opts Options) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var held Key
	refused := ""
	release := func() {
		if held != (Key{}) {
			unregisterHotKey.Call(0, hotkeyID)
			held = Key{}
		}
	}
	defer release()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		text := opts.Key()
		var want Key
		if opts.Active() {
			want, _ = Parse(text) // a bad one was refused when it was saved, and reads as none
		} else {
			refused = ""
		}
		if want != held && !(want != (Key{}) && refused == text) {
			release()
			if want != (Key{}) {
				if ok, _, err := registerHotKey.Call(0, hotkeyID, uintptr(want.modifiers|modNoRepeat), uintptr(want.code)); ok == 0 {
					// Said once per recording: another program has the key.
					opts.Logger.Warn("hotkey: could not take the marker key", "key", text, "err", err)
					refused = text
				} else {
					held, refused = want, ""
				}
			}
		}
		var msg message
		for {
			got, _, _ := peekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmRemove)
			if got == 0 {
				break
			}
			if msg.message == wmHotkey && held != (Key{}) {
				opts.OnPress()
			}
		}
	}
}
