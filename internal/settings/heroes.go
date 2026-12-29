package settings

import "strings"

// knownHeroes are the heroes whose id in the save has been matched to a name by playing them. The
// game's files don't give the names away, so the rest are for the user to name.
var knownHeroes = map[string]string{
	"34111191a6e3dd4cb7eb708f6107bf4d": "Aladdin",
	"271d92e59d6e294189c66044c096a50d": "Beowulf",
	"133b454345041b4dbbe4aa2107d7b365": "Carmilla",
	"20fc95f8c0bc284cb897a304d43756b3": "Geppetto",
	"be4d1ee590a2874186349eaf0e2b89cb": "Kintaro",
	"06bec3d288244542a27852fec4af77ae": "Merlin",
	"fb942d8689e691489e12d5be0464a439": "Pied Piper",
	"b826bc241a33fc4597ba6805b7b81d12": "Romeo",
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
