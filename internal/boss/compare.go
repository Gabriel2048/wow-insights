package boss

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"wowinsight/internal/knowledge"
)

const (
	// fewPulls is how few pulls on a side make a comparison shaky, and
	// fewestPulls the fewest that give one at all.
	fewPulls, fewestPulls = 4, 2
	// sameUses is how far apart the two sides' uses of the cooldown in the
	// stretch may be before part of the difference is a use falling just
	// inside or outside it.
	sameUses = 0.15
	// useFrom and useTo say which uses are in a stretch: one pressed a second
	// before it starts is, and one in its last four seconds mostly is not.
	useFrom, useTo = time.Second, 4 * time.Second
	// beforeFrom is how many pulls on each side the stretch just before needs.
	beforeFrom = 3
	// differedLuck is how unlikely, in percent, a difference just before the
	// stretch must be to count.
	differedLuck = 20
	// oneNightFrom is how many pulls of a night make it count when they are
	// all on one side.
	oneNightFrom = 4
)

// Mark is a moment in one pull to count a stretch from, such as when the adds
// came out.
type Mark struct {
	Pull *Pull
	At   time.Duration
}

// Stretch says what Compare adds up: from From to To after each Mark, the
// damage to Targets, with Spell the cooldown both sides should have used
// equally often in it, and the big one when it is empty.
type Stretch struct {
	From, To time.Duration
	Targets  Targets
	Spell    string
}

// Unfair is something that makes a comparison less than fair.
type Unfair int

const (
	// FewPulls is fewer than four pulls on a side.
	FewPulls Unfair = iota
	// UnequalUses is the two sides using the cooldown unequally often in the
	// stretch, so that part of the difference is one use falling just inside
	// or outside it.
	UnequalUses
	// DifferedBefore is the two sides already differing just before it.
	DifferedBefore
	// OneNightOneSide is a night whose pulls are all on one side, so that
	// this may be one night against another.
	OneNightOneSide
)

// Compared is a difference in damage over a stretch between two groups of
// pulls, and what may make it unfair.
type Compared struct {
	// Enough is false when a side has fewer than two pulls that lived through
	// the stretch. Then nothing else holds a number.
	Enough bool
	A, B   Side
	// Diff is A's damage less B's, Percent the same against B, and Luck the
	// chance in percent that it is luck. Damage alone only compares a player
	// with themselves.
	Diff, Percent, Luck float64
	// OwnDiff is the same in seconds of each pull's own average damage up to
	// the end of the stretch, which is how two players are compared: gear and
	// group drop out of it. OwnPercent is that as a share of a middle pull of
	// B's, and OwnLuck its chance of being luck.
	OwnDiff, OwnPercent, OwnLuck float64
	// Before is the same length of time just before the stretch, when both
	// sides have enough pulls that reach back so far.
	Before *Before
	// ByNight counts each night of the player's on both sides.
	ByNight []NightCount
	// LeftOut is how many pulls did not live through the stretch.
	LeftOut int
	Unfair  []Unfair
}

// Side is one group of pulls over the stretch.
type Side struct {
	Pulls int
	// Damage is the average damage, and Own the same in seconds of each
	// pull's own average damage up to the end of the stretch.
	Damage, Own float64
	// Uses is how often the cooldown was used in it, on average.
	Uses float64
}

// Before is the stretch just before.
type Before struct{ Diff, Luck float64 }

// NightCount is how many pulls of one night are on each side.
type NightCount struct{ Night, A, B int }

// Compare adds up the damage over one stretch in two groups of pulls, and says
// whether the difference is real and what makes it unfair. A pull that did
// not live through the stretch says nothing and is left out.
func Compare(a, b []Mark, s Stretch, facts knowledge.Coaching) Compared {
	spell := cmp.Or(s.Spell, facts.Cooldown.Name)
	w := s.To - s.From
	type side struct{ dmg, own, before, uses, until []float64 }
	var out Compared
	nights := map[int]*NightCount{}
	read := func(marks []Mark, isA bool) side {
		var d side
		for _, m := range marks {
			p := m.Pull
			if w <= 0 || m.At+s.To > p.Until() {
				out.LeftOut++
				continue
			}
			damage := p.damageIn(m.At+s.From, m.At+s.To, s.Targets)
			d.dmg = append(d.dmg, damage)
			d.own = append(d.own, damage/p.average(m.At+s.To))
			d.until = append(d.until, p.Until().Seconds())
			if m.At+s.From-w >= 0 {
				d.before = append(d.before, p.damageIn(m.At+s.From-w, m.At+s.From, s.Targets))
			}
			n := 0
			for _, t := range p.pressed(spell) {
				if t >= m.At+s.From-useFrom && t < m.At+s.To-useTo {
					n++
				}
			}
			d.uses = append(d.uses, float64(n))
			if p.Own() {
				if nights[p.Night] == nil {
					nights[p.Night] = &NightCount{Night: p.Night}
				}
				if isA {
					nights[p.Night].A++
				} else {
					nights[p.Night].B++
				}
			}
		}
		return d
	}
	x, y := read(a, true), read(b, false)
	if len(x.dmg) < fewestPulls || len(y.dmg) < fewestPulls {
		return Compared{LeftOut: out.LeftOut}
	}
	out.Enough = true
	out.A = Side{Pulls: len(x.dmg), Damage: mean(x.dmg), Own: mean(x.own), Uses: mean(x.uses)}
	out.B = Side{Pulls: len(y.dmg), Damage: mean(y.dmg), Own: mean(y.own), Uses: mean(y.uses)}
	out.Diff = out.A.Damage - out.B.Damage
	out.Percent = 100 * out.Diff / max(1, out.B.Damage)
	out.Luck = luck(x.dmg, y.dmg)
	out.OwnDiff = out.A.Own - out.B.Own
	out.OwnPercent = 100 * out.OwnDiff / max(1, median(y.until))
	out.OwnLuck = luck(x.own, y.own)
	if len(x.dmg) < fewPulls || len(y.dmg) < fewPulls {
		out.Unfair = append(out.Unfair, FewPulls)
	}
	if math.Abs(out.A.Uses-out.B.Uses) > sameUses {
		out.Unfair = append(out.Unfair, UnequalUses)
	}
	if len(x.before) >= beforeFrom && len(y.before) >= beforeFrom {
		out.Before = &Before{Diff: mean(x.before) - mean(y.before), Luck: luck(x.before, y.before)}
		if math.Abs(out.Before.Diff) > math.Abs(out.Diff)/2 && out.Before.Luck < differedLuck {
			out.Unfair = append(out.Unfair, DifferedBefore)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(nights)) {
		out.ByNight = append(out.ByNight, *nights[n])
	}
	if len(out.ByNight) > 1 && slices.ContainsFunc(out.ByNight, func(c NightCount) bool {
		return (c.A == 0 || c.B == 0) && c.A+c.B >= oneNightFrom
	}) {
		out.Unfair = append(out.Unfair, OneNightOneSide)
	}
	return out
}

// matches reports whether a stage's name holds a part of a name.
func matches(name, part string) bool {
	return part != "" && strings.Contains(strings.ToLower(name), strings.ToLower(part))
}
