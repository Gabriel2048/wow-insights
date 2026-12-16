package knowledge

import "time"

// Coaching is what a plan for a boss needs to know about a spec that no log
// can tell. Everything else — when better players press, what they hit, how
// long a cooldown is — is measured from their kills. Cooldown lengths in
// particular are absent on purpose: they change between seasons, and the
// shortest gap between two uses says what they are today.
//
// Every fact that turns into advice carries its reason, in a sentence a player
// can read, because the reason is what the product is for and nothing
// downstream may invent one. The zero value is a spec nobody has written facts
// for; Authored says so.
//
// **Check these at the start of every season, and after a patch that touches
// the spec:**
//
//   - Cooldown: is it still the one the spec is played around, and does it
//     still last as long?
//   - First: does the talent behind it still exist, with the same threshold?
//   - Ready: does it still belong with the cooldown, and in the same window?
//   - Save: is it still worth holding for the cooldown?
//   - Potions: these are replaced every expansion and sometimes mid-season. A
//     missing id reads as a player who drank nothing.
//   - WhileMoving, ShowsTarget, ShowsHealth: are the spells still in the
//     rotation? One that is no longer cast shows nothing, silently.
type Coaching struct {
	// Cooldown is the one the plan is about.
	Cooldown CoachedCooldown
	// First is what its first use waits for, if anything.
	First FirstUse
	// Ready are the abilities that should be used with it.
	Ready []ReadyWith
	// Save are the abilities whose charges are worth holding for it.
	Save []Saved
	// Potions are the damage potions, any one of which counts.
	Potions Potions
	// WhileMoving are the spells that can be cast while walking.
	WhileMoving []Ability
	// ShowsTarget are the spells whose target says what the player is
	// hitting: single-target ones, cast all the time.
	ShowsTarget []Ability
	// ShowsHealth is the spell whose hits are read for the boss's health. One
	// is enough, and asking for one keeps the answer small. It should be cast
	// often from the first seconds of a pull.
	ShowsHealth Ability
}

// Ability is one spell. The name documents the table, as it does in
// Knowledge.Cooldowns; a page prints the name the log reports.
type Ability struct {
	ID   int
	Name string
}

// CoachedCooldown is the cooldown a plan is about.
type CoachedCooldown struct {
	Ability
	// Lasts is how long it is up for.
	Lasts time.Duration
}

// FirstUse is what the first use of the cooldown waits for.
type FirstUse struct {
	// BelowHealth is the boss health, in percent, it waits to drop under.
	// Zero means it waits for nothing.
	BelowHealth float64
	Why         string
}

// ReadyWith is an ability that should go with the cooldown: used from Before
// ahead of it to After into it.
type ReadyWith struct {
	Ability
	Before, After time.Duration
	Why           string
}

// Saved is an ability worth holding for the cooldown.
type Saved struct {
	Ability
	Why string
}

// Potions are the damage potions, and where one belongs.
type Potions struct {
	Any []Ability
	Why string
}

// Authored reports whether anybody has written this spec's facts down.
func (c Coaching) Authored() bool { return c.Cooldown.ID != 0 }
