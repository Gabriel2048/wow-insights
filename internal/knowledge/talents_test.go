package knowledge

import "testing"

// A talent the table does not have is left out, not guessed: an id from
// another season's tree, or any id for a spec nobody generated a table for.
func TestATalentNobodyKnowsIsLeftOut(t *testing.T) {
	fire, _ := Lookup(SpecID{Class: "Mage", Spec: "Fire"})
	if got, ok := fire.Talent(1); ok || got != (Talent{}) {
		t.Errorf("Talent(1) = %+v, %v, want nothing", got, ok)
	}
	if got, ok := (Knowledge{}).Talent(80140); ok || got != (Talent{}) {
		t.Errorf("the zero value named talent 80140 %+v; a spec nobody generated knows none", got)
	}
}

// Fire Mage's table is generated, so this only checks that it is there and
// reads the way the analysis will use it: Combustion is a talent, and its
// spell is the one the cast log has.
func TestFireMageKnowsItsTalents(t *testing.T) {
	fire, _ := Lookup(SpecID{Class: "Mage", Spec: "Fire"})
	if len(fire.Talents) < 100 {
		t.Fatalf("%d Fire Mage talents, want a whole tree (129 in Season 2)", len(fire.Talents))
	}
	found := false
	for id, tl := range fire.Talents {
		if id <= 0 || tl.Name == "" || tl.Spell < 0 {
			t.Errorf("Talents[%d] = %+v", id, tl)
		}
		if tl.Name == "Combustion" {
			found = tl.Spell == 190319
		}
	}
	if !found {
		t.Error("no Combustion talent with spell 190319, which every Fire Mage takes")
	}
}

// A season's regeneration renames talents and changes no analysis, so it must
// not change the version that kills are cached under.
func TestTalentsAreNotInTheVersion(t *testing.T) {
	fire, _ := Lookup(SpecID{Class: "Mage", Spec: "Fire"})
	was := fire.Version()
	fire.Talents = map[int]Talent{80140: {"Spellsteal", 30449}}
	if fire.Version() != was {
		t.Error("a new talent table changed the version; every cached kill would be read again for a rename")
	}
}
