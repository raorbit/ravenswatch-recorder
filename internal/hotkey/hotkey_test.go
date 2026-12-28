package hotkey

import "testing"

func TestParse(t *testing.T) {
	for text, want := range map[string]Key{
		"":             {},
		" ":            {},
		"F8":           {0, 0x77},
		"f1":           {0, 0x70},
		"F24":          {0, 0x87},
		"Ctrl+Shift+M": {modControl | modShift, 'M'},
		"alt + 5":      {modAlt, '5'},
		"Shift+F9":     {modShift, 0x78},
	} {
		if got, err := Parse(text); err != nil || got != want {
			t.Errorf("Parse(%q) = %+v, %v, want %+v", text, got, err, want)
		}
	}
	for _, text := range []string{"F12", "F0", "F25", "F99999999999999", "M", "Shift+M", "Hyper+F8", "Ctrl+", "Ctrl+Space", "+", "F8+F9"} {
		if got, err := Parse(text); err == nil {
			t.Errorf("Parse(%q) = %+v, want an error", text, got)
		}
	}
}
