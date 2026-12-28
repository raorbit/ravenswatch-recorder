package bridge

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/raorbit/ravenswatch-recorder/internal/game"
	"github.com/raorbit/ravenswatch-recorder/internal/store"
)

const (
	geppettoID = "20fc95f8c0bc284cb897a304d43756b3"
	otherHero  = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
)

func TestTheHeroesAreListedMostPlayedFirstAndCanBeNamed(t *testing.T) {
	f := newFixture(t)
	f.game.dir = `D:\Games\Ravenswatch`
	f.game.heroes = map[string]game.Counters{otherHero: {Runs: 5, Losses: 5}, geppettoID: {Runs: 9, Wins: 1, Losses: 8}}
	id := f.insertMatch(store.NewMatch{Hero: otherHero, HeroSlot: ptr(2)})

	rec := f.get("/game")
	wantStatus(t, rec, http.StatusOK)
	got := decode[gameJSON](t, rec)
	if got.Dir == nil || *got.Dir != f.game.dir || len(got.Heroes) != 2 {
		t.Fatalf("game = %+v", got)
	}
	if first := got.Heroes[0]; first.ID != geppettoID || first.Name == nil || *first.Name != "Geppetto" || first.Wins != 1 || first.Slot != nil {
		t.Fatalf("first = %+v", first)
	}
	if second := got.Heroes[1]; second.Name != nil || second.Slot == nil || *second.Slot != 2 {
		t.Fatalf("second = %+v", second)
	}

	rec = f.do(http.MethodPut, "/heroes/"+otherHero, map[string]string{"name": "  Scarlet "})
	wantStatus(t, rec, http.StatusOK)
	if second := decode[gameJSON](t, rec).Heroes[1]; second.Name == nil || *second.Name != "Scarlet" {
		t.Fatalf("named = %+v", second)
	}
	// A recording made before the hero had a name has it now.
	row := decode[matchJSON](t, f.get("/matches/"+strconv.FormatInt(id, 10)))
	if row.HeroName == nil || *row.HeroName != "Scarlet" {
		t.Fatalf("row = %+v", row)
	}
}

func TestABadHeroNameIsRefused(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct{ id, name string }{{"nonsense", "x"}, {otherHero, strings.Repeat("x", maxHeroName+1)}} {
		wantStatus(t, f.do(http.MethodPut, "/heroes/"+c.id, map[string]string{"name": c.name}), http.StatusBadRequest)
	}
	if names := f.config.Get().HeroNames; len(names) != 0 {
		t.Fatalf("names = %v", names)
	}
}

func TestAGameFolderHoldingTheGameIsAccepted(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, game.Exe), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if view := f.saveSettings(settingsBody{"gameDir": dir}); view.GameDir != dir {
		t.Fatalf("game folder = %q", view.GameDir)
	}
	if view := f.saveSettings(settingsBody{"gameDir": ""}); view.GameDir != "" {
		t.Fatalf("game folder = %q, want Steam's again", view.GameDir)
	}
}
