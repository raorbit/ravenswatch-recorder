package game

import (
	"bytes"
	"encoding/binary"
	"testing"
)

type heroSave struct {
	id                 string
	runs, wins, losses uint32
}

func words(values ...uint32) []byte {
	var out []byte
	for _, v := range values {
		out = binary.LittleEndian.AppendUint32(out, v)
	}
	return out
}

func id(first byte) string { return string(bytes.Repeat([]byte{first}, 16)) }

// save lays records out the way the game does, with bytes between them that are nobody's.
func save(first, second, slot uint32, heroes ...heroSave) []byte {
	out := []byte("\x10\x00\x00\x00oCtDGameProfile")
	for _, h := range heroes {
		out = append(out, saveMark...)
		out = append(out, words(19, 0, 0)...)
		out = append(out, saveMark...)
		out = append(out, words(heroRecordKind)...)
		out = append(out, h.id...)
		out = append(out, words(1, 0x41000000, h.runs, h.wins, h.losses, 3)...)
		out = append(out, 1, 0x14)
	}
	out = append(out, saveMark...)
	out = append(out, words(lastRunRecordKind, first, second, slot, 1)...)
	return append(out, 0, 0x22, 0x22, 0xbb, 0xaa)
}

func parse(t *testing.T, data []byte) Profile {
	t.Helper()
	profile, err := ParseProfile(data)
	if err != nil {
		t.Fatal(err)
	}
	return profile
}

func TestTheOutcomeIsReadFromTheCountsBeforeAndAfter(t *testing.T) {
	a, b := id(0xa1), id(0xb2)
	before := parse(t, save(3, 3, 6, heroSave{a, 10, 1, 9}, heroSave{b, 5, 0, 5}))
	for name, c := range map[string]struct {
		after  []byte
		ok     bool
		result string
	}{
		"a win":                   {save(3, 3, 2, heroSave{a, 11, 2, 9}, heroSave{b, 5, 0, 5}), true, "win"},
		"a loss":                  {save(3, 3, 2, heroSave{a, 11, 1, 10}, heroSave{b, 5, 0, 5}), true, "loss"},
		"neither":                 {save(3, 3, 2, heroSave{a, 11, 1, 9}, heroSave{b, 5, 0, 5}), true, ""},
		"nothing played":          {save(3, 3, 2, heroSave{a, 10, 1, 9}, heroSave{b, 5, 0, 5}), false, ""},
		"two runs of one hero":    {save(3, 3, 2, heroSave{a, 12, 2, 10}, heroSave{b, 5, 0, 5}), false, ""},
		"runs of two heroes":      {save(3, 3, 2, heroSave{a, 11, 1, 10}, heroSave{b, 6, 0, 6}), false, ""},
		"counts that went back":   {save(3, 3, 2, heroSave{a, 9, 1, 8}, heroSave{b, 5, 0, 5}), false, ""},
		"a hero's very first run": {save(3, 3, 2, heroSave{a, 10, 1, 9}, heroSave{b, 5, 0, 5}, heroSave{id(0xc3), 1, 0, 1}), true, "loss"},
	} {
		got, ok := OutcomeBetween(before, parse(t, c.after))
		if ok != c.ok || got.Result != c.result {
			t.Errorf("%s: %+v, %v", name, got, ok)
		}
		if ok && (got.Difficulty == nil || *got.Difficulty != 3 || got.HeroSlot == nil || *got.HeroSlot != 2) {
			t.Errorf("%s: difficulty %v, slot %v, want 3 and 2", name, got.Difficulty, got.HeroSlot)
		}
	}
}

func TestADifficultyThatCantBeTrustedIsLeftOut(t *testing.T) {
	if p := parse(t, save(2, 3, 6, heroSave{id(1), 1, 0, 1})); p.Difficulty != nil || p.HeroSlot == nil {
		t.Errorf("two numbers that disagree gave difficulty %v, slot %v", p.Difficulty, p.HeroSlot)
	}
	if p := parse(t, save(3, 3, 9000, heroSave{id(1), 1, 0, 1})); p.Difficulty != nil || p.HeroSlot != nil {
		t.Errorf("a slot out of range gave difficulty %v, slot %v", p.Difficulty, p.HeroSlot)
	}
}

func TestASaveOfAnotherShapeIsAnErrorNotAPanic(t *testing.T) {
	whole := save(3, 3, 6, heroSave{id(1), 10, 1, 9})
	for _, data := range [][]byte{nil, []byte("nonsense"), saveMark, append(bytes.Clone(saveMark), 8, 0, 0, 0, 1)} {
		if _, err := ParseProfile(data); err == nil {
			t.Errorf("%x parsed", data)
		}
	}
	for n := range whole { // cut short anywhere
		_, _ = ParseProfile(whole[:n])
	}
	// Totals that can't be: more wins and losses than runs.
	if _, err := ParseProfile(save(3, 3, 6, heroSave{id(1), 3, 2, 9})); err == nil {
		t.Error("impossible totals parsed")
	}
}
