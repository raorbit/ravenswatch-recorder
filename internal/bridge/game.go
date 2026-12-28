package bridge

import (
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/raorbit/ravenswatch-recorder/internal/game"
	"github.com/raorbit/ravenswatch-recorder/internal/settings"
)

// maxHeroName bounds a hero's name, in characters.
const maxHeroName = 40

// Game is what the bridge asks about the game.
type Game interface {
	// Dir is the install folder in use, blank while the game hasn't been found.
	Dir() string
	// Heroes are the totals the save holds, by hero id.
	Heroes() map[string]game.Counters
}

func (s *Server) registerGameRoutes() {
	s.route("GET /game", s.getGame)
	s.route("PUT /heroes/{hero}", s.nameHero)
}

type heroJSON struct {
	ID     string  `json:"id"`
	Name   *string `json:"name"`
	Slot   *int    `json:"slot"`
	Runs   int     `json:"runs"`
	Wins   int     `json:"wins"`
	Losses int     `json:"losses"`
}

type gameJSON struct {
	Dir    *string    `json:"dir"`
	Heroes []heroJSON `json:"heroes"`
}

// getGame says which folder is followed and lists the heroes the save knows, the most played first.
func (s *Server) getGame(w http.ResponseWriter, r *http.Request) error {
	slots, err := s.store.HeroSlots(r.Context())
	if err != nil {
		return err
	}
	counters := s.game.Heroes()
	for hero := range slots { // one from a save that isn't there any more still has recordings
		if _, ok := counters[hero]; !ok {
			counters[hero] = game.Counters{}
		}
	}
	current := s.settings.Get()
	body := gameJSON{Dir: nullable(s.game.Dir()), Heroes: make([]heroJSON, 0, len(counters))}
	for id, c := range counters {
		hero := heroJSON{ID: id, Name: nullable(current.HeroName(id)), Runs: c.Runs, Wins: c.Wins, Losses: c.Losses}
		if slot, ok := slots[id]; ok {
			hero.Slot = &slot
		}
		body.Heroes = append(body.Heroes, hero)
	}
	sort.Slice(body.Heroes, func(i, j int) bool {
		a, b := body.Heroes[i], body.Heroes[j]
		if a.Runs != b.Runs {
			return a.Runs > b.Runs
		}
		return a.ID < b.ID
	})
	return writeJSON(w, http.StatusOK, body)
}

// nameHero names a hero, in every recording at once. A blank name takes the name away again.
func (s *Server) nameHero(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("hero")
	if !settings.IsHeroID(id) {
		return badRequest("not a hero id")
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		return err
	}
	name := strings.TrimSpace(body.Name)
	if utf8.RuneCountInString(name) > maxHeroName {
		return badRequest("a hero's name can be at most %d characters", maxHeroName)
	}
	if err := s.settings.Try(func(current *settings.Settings) error { current.SetHeroName(id, name); return nil }); err != nil {
		return err
	}
	// The rows carry the name, so every open list has to be read again.
	s.hub.Publish("match.enriched", map[string]any{"hero": id})
	return s.getGame(w, r)
}
