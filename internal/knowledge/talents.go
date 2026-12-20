package knowledge

//go:generate go run talents_gen.go

// Talent is one entry of a talent tree: what a log calls by its id.
type Talent struct {
	Name string
	// Spell is the spell the talent is, or grants: the id whose text says what
	// it does. Zero for the choice of a hero talent tree, which is a name and
	// nothing else.
	Spell int
}

// Talent names a talent by the id a log gives it. A log gives the ids of the
// entries a player chose and nothing else, so an id missing from the table —
// a tree from another season, or a spec nobody generated one for — is left
// out by the caller, never guessed: ok is false.
func (k Knowledge) Talent(id int) (Talent, bool) {
	t, ok := k.Talents[id]
	return t, ok
}
