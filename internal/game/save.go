package game

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
)

// The save is the engine's own binary format, undocumented. What is read of it was worked out by
// comparing copies from before and after known runs, so it is read by the shape of the two records
// that matter rather than by position, which differs between profiles, and anything that doesn't
// have that shape is left alone. A save this can't read costs a run its hero and result, never its
// recording.

// saveMark opens every record in the save.
var saveMark = []byte{0x11, 0x11, 0xbb, 0xaa}

const (
	heroRecordKind    = 8
	lastRunRecordKind = 12

	// maxRuns, maxHeroLevel, maxDifficulty and maxHeroSlot are sanity bounds: a number past them means the bytes
	// aren't what they look like.
	maxRuns       = 1_000_000
	maxHeroLevel  = 1000
	maxDifficulty = 10
	maxHeroSlot   = 63
)

// Counters are a hero's totals. Runs can exceed wins and losses together: a few runs count as neither.
type Counters struct {
	Runs   int
	Wins   int
	Losses int
}

// Profile is what is read of a save.
type Profile struct {
	// Heroes are the totals by hero id, the 16 bytes the save identifies a hero by, in hex.
	Heroes map[string]Counters
	// Difficulty and HeroSlot are those of the last run. Nil when the save doesn't say, or says it in
	// a way that can't be trusted.
	Difficulty *int
	HeroSlot   *int
}

// ParseProfile reads a save. It fails only when no hero is found in it.
func ParseProfile(data []byte) (Profile, error) {
	profile := Profile{Heroes: map[string]Counters{}}
	lastRuns := 0
	for at := 0; ; {
		next := bytes.Index(data[at:], saveMark)
		if next < 0 {
			break
		}
		at += next + len(saveMark)
		record := data[at:]
		if len(record) < 4 {
			break
		}
		switch binary.LittleEndian.Uint32(record) {
		case heroRecordKind:
			if id, counters, ok := heroRecord(record[4:]); ok {
				profile.Heroes[id] = counters
			}
		case lastRunRecordKind:
			if difficulty, slot, ok := lastRunRecord(record[4:]); ok {
				lastRuns++
				profile.Difficulty, profile.HeroSlot = difficulty, slot
			}
		}
	}
	if lastRuns > 1 {
		profile.Difficulty, profile.HeroSlot = nil, nil // no telling which is the one
	}
	if len(profile.Heroes) == 0 {
		return Profile{}, fmt.Errorf("game: no hero found in a save of %d bytes", len(data))
	}
	return profile, nil
}

// heroRecord reads a hero's record: a 16-byte id, a flag, the hero's level as a
// float whose fraction is the progress to the next (8 is the highest seen), then the totals.
func heroRecord(b []byte) (string, Counters, bool) {
	if len(b) < 36 {
		return "", Counters{}, false
	}
	flag := binary.LittleEndian.Uint32(b[16:])
	level := math.Float32frombits(binary.LittleEndian.Uint32(b[20:]))
	if flag > 1 || !(level >= 0 && level <= maxHeroLevel) { // written so that NaN fails too
		return "", Counters{}, false
	}
	runs := binary.LittleEndian.Uint32(b[24:])
	wins := binary.LittleEndian.Uint32(b[28:])
	losses := binary.LittleEndian.Uint32(b[32:])
	if runs > maxRuns || uint64(wins)+uint64(losses) > uint64(runs) {
		return "", Counters{}, false
	}
	return hex.EncodeToString(b[:16]), Counters{Runs: int(runs), Wins: int(wins), Losses: int(losses)}, true
}

// lastRunRecord reads what the lobby was last set to: two numbers and the hero's slot. Only runs on
// Nightmare have been seen, where both numbers are 3, so which of the two is the difficulty isn't
// known, and it is taken only when they agree.
func lastRunRecord(b []byte) (difficulty, slot *int, ok bool) {
	if len(b) < 12 {
		return nil, nil, false
	}
	first := binary.LittleEndian.Uint32(b)
	second := binary.LittleEndian.Uint32(b[4:])
	hero := binary.LittleEndian.Uint32(b[8:])
	if first > maxDifficulty || second > maxDifficulty || hero > maxHeroSlot {
		return nil, nil, false
	}
	if first == second {
		value := int(first)
		difficulty = &value
	}
	value := int(hero)
	return difficulty, &value, true
}

// Outcome is how a run went, as told by the save written after it.
type Outcome struct {
	Hero string
	// HeroSlot is the hero's place on the selection screen, the only name an unnamed hero has.
	HeroSlot *int
	// Result is "win", "loss", or blank for a run the game counted as neither.
	Result     string
	Difficulty *int
}

// OutcomeBetween reads one run's outcome out of the saves before and after it. It reports false unless
// exactly one hero has exactly one more run, so a save that covers several runs, or none, or a
// different profile, is never pinned on the wrong recording.
func OutcomeBetween(before, after Profile) (Outcome, bool) {
	var found *Outcome
	for id, now := range after.Heroes {
		was := before.Heroes[id] // a hero never played before starts from zero
		if now == was {
			continue
		}
		wins, losses := now.Wins-was.Wins, now.Losses-was.Losses
		if found != nil || now.Runs != was.Runs+1 || wins < 0 || losses < 0 || wins+losses > 1 {
			return Outcome{}, false
		}
		found = &Outcome{Hero: id, HeroSlot: after.HeroSlot, Difficulty: after.Difficulty}
		switch {
		case wins == 1:
			found.Result = "win"
		case losses == 1:
			found.Result = "loss"
		}
	}
	if found == nil {
		return Outcome{}, false
	}
	return *found, true
}
