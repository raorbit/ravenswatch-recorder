package settings

import "strings"

// knownHeroes names the 13 heroes by their id in the save. Each id also appears in one of the game's own
// files, _Cooking\Nqhdzdidrzv\Aqurqv, one per hero, whose scrambled names give the hero away: Lqt is
// Red (Scarlet), Ewldqi is Juliet. A hero added later is for the user to name until it is added here.
var knownHeroes = map[string]string{
	"34111191a6e3dd4cb7eb708f6107bf4d": "Aladdin",
	"271d92e59d6e294189c66044c096a50d": "Beowulf",
	"133b454345041b4dbbe4aa2107d7b365": "Carmilla",
	"20fc95f8c0bc284cb897a304d43756b3": "Geppetto",
	"b357bdf7e25df142a9e75d78981c491c": "Juliet",
	"be4d1ee590a2874186349eaf0e2b89cb": "Kintaro",
	"81b032ae06c31449b68f6b7dd84d9466": "Melusine",
	"06bec3d288244542a27852fec4af77ae": "Merlin",
	"fb942d8689e691489e12d5be0464a439": "Pied Piper",
	"b826bc241a33fc4597ba6805b7b81d12": "Romeo",
	"b99512bd11c2294c8d34a71173166be4": "Scarlet",
	"5fbc7e822bba52409cbdaefe6c71dfb1": "Snow Queen",
	"529ae338128a3e4aa5e024eb14722148": "Sun Wukong",
}

// HeroName is a hero's name: the user's if they gave one, else the known one, else blank.
func (s *Settings) HeroName(id string) string {
	if name := s.HeroNames[id]; name != "" {
		return name
	}
	return knownHeroes[id]
}

// SetHeroName names a hero. A blank name, or the known one, forgets the user's.
func (s *Settings) SetHeroName(id, name string) {
	if name == "" || name == knownHeroes[id] {
		delete(s.HeroNames, id)
		return
	}
	if s.HeroNames == nil {
		s.HeroNames = map[string]string{}
	}
	s.HeroNames[id] = name
}

// IsHeroID reports whether id has the form of one: 32 lowercase hex digits.
func IsHeroID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}
