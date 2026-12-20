package boss

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"wowinsight/internal/warcraftlogs"
)

const (
	// lineUpWithin is how far from a press a boss cast or a health may be and
	// still be what the player counts from.
	lineUpWithin = 45 * time.Second
	// stageWithin is how long into a stage a press may be and still count
	// from it.
	stageWithin = 60 * time.Second
	// lineUpShare is how many of the pulls must have a candidate for it to be
	// one: a cue the player sees in some pulls only is not what they go by.
	lineUpShare = 0.8
	// healthStep is the step between the healths tried, in percent.
	healthStep = 5
	// lineUpsAtMost is how many of the tightest are given.
	lineUpsAtMost = 6
)

// Counted is what a press may be counted from.
type Counted int

const (
	// FromPull is the pull itself.
	FromPull Counted = iota
	// FromBack is the spell coming back from its previous press.
	FromBack
	// FromHealth is a boss first going under a health.
	FromHealth
	// FromBossCast is the start of a boss's cast, or its end.
	FromBossCast
	// FromStage is the start of a stage.
	FromStage
)

// LinesUp is what the same press follows in every pull, the tightest first.
type LinesUp struct {
	// Pulls is how many of them had that press at all.
	Pulls int
	// Cues are the candidates at least eight in ten of those pulls have.
	Cues []LineUp
}

// LineUp is one thing a press may be counted from, and how tightly it is.
type LineUp struct {
	Counted Counted
	// Ability and Nth name a boss cast: its Nth time in the pull, from 1.
	// Ends says the press counts from the end of the cast.
	Ability string
	Nth     int
	Ends    bool
	// Target and Below name a boss going under a health, in percent.
	Target string
	Below  float64
	// Stage and Visit name a stage: Visit is 2 when the fight comes back to it.
	Stage string
	Visit int
	// After is the middle time from it to the press, negative when the press
	// comes first, and Within is the range that holds eight in ten of them.
	After, Within time.Duration
	// Pulls is how many pulls have it.
	Pulls int
}

// key names a candidate across pulls.
type key struct {
	counted Counted
	ability string
	nth     int
	ends    bool
	target  string
	below   float64
	stage   string
	visit   int
}

// LinesUpWith finds what the nth press of a spell follows in every pull: the
// pull, the spell coming back, a boss cast's start or end, a stage, or a boss
// going under a health. The candidates are those of findCue, bestClock and
// dropsUnder, tried for one press of any spell. The tightest comes first; two
// that are as tight both fit, and nothing here can tell which the player goes
// by. nth counts from 1. cooldown is how long the spell takes to come back,
// and zero leaves that candidate out.
func LinesUpWith(pulls []Pull, spell string, nth int, cooldown time.Duration) LinesUp {
	var per []map[key]time.Duration
	for i := range pulls {
		if found := candidates(&pulls[i], spell, nth, cooldown); found != nil {
			per = append(per, found)
		}
	}
	out := LinesUp{Pulls: len(per)}
	seen := map[key][]time.Duration{}
	for _, found := range per {
		for k, after := range found {
			seen[k] = append(seen[k], after)
		}
	}
	for _, k := range slices.SortedFunc(maps.Keys(seen), compareKeys) {
		after := seen[k]
		if float64(len(after)) < lineUpShare*float64(len(per)) {
			continue
		}
		low, high := eightInTen(after)
		out.Cues = append(out.Cues, LineUp{
			Counted: k.counted, Ability: k.ability, Nth: k.nth, Ends: k.ends,
			Target: k.target, Below: k.below, Stage: k.stage, Visit: k.visit,
			After: median(after), Within: high - low, Pulls: len(after),
		})
	}
	slices.SortStableFunc(out.Cues, func(a, b LineUp) int {
		return cmp.Or(
			cmp.Compare(a.Within.Round(100*time.Millisecond), b.Within.Round(100*time.Millisecond)),
			cmp.Compare(a.After.Abs(), b.After.Abs()),
		)
	})
	out.Cues = out.Cues[:min(len(out.Cues), lineUpsAtMost)]
	return out
}

// candidates is everything the nth press of one pull may be counted from, and
// how long after it the press came. Nil when the pull has no such press.
func candidates(p *Pull, spell string, nth int, cooldown time.Duration) map[key]time.Duration {
	uses := p.pressed(spell)
	if nth < 1 || len(uses) < nth {
		return nil
	}
	at := uses[nth-1]
	out := map[key]time.Duration{{counted: FromPull}: at}
	if nth > 1 && cooldown > 0 {
		out[key{counted: FromBack}] = at - (uses[nth-2] + cooldown)
	}
	var bosses []string
	for _, h := range p.Health {
		if !slices.Contains(bosses, h.Target) {
			bosses = append(bosses, h.Target)
		}
	}
	for _, boss := range bosses {
		for below := 100.0 - healthStep; below > 0; below -= healthStep {
			for _, h := range p.Health {
				if h.Target == boss && h.Percent < below {
					if (at - h.Offset).Abs() < lineUpWithin {
						out[key{counted: FromHealth, target: boss, below: below}] = at - h.Offset
					}
					break
				}
			}
		}
	}
	for ability, casts := range bossEvents(p.BossCasts) {
		for n, c := range casts {
			if (at - c.Offset).Abs() < lineUpWithin {
				out[key{counted: FromBossCast, ability: ability, nth: n + 1}] = at - c.Offset
			}
			if c.CastTime() >= barFrom && (at-c.End).Abs() < lineUpWithin {
				out[key{counted: FromBossCast, ability: ability, nth: n + 1, ends: true}] = at - c.End
			}
		}
	}
	for i, s := range p.Stages {
		if after := at - s.Start; after >= -stageSlack && after < stageWithin {
			out[key{counted: FromStage, stage: s.ShortName(), visit: stageVisit(p.Stages, i)}] = after
		}
	}
	return out
}

// stageVisit is how many times the fight had been in that stage by then.
func stageVisit(stages []warcraftlogs.Phase, i int) int {
	n := 0
	for _, s := range stages[:i+1] {
		if s.ShortName() == stages[i].ShortName() {
			n++
		}
	}
	return n
}

func compareKeys(a, b key) int {
	return cmp.Or(
		cmp.Compare(a.counted, b.counted), cmp.Compare(a.ability, b.ability), cmp.Compare(a.nth, b.nth),
		boolCompare(a.ends, b.ends), cmp.Compare(a.target, b.target), cmp.Compare(a.below, b.below),
		cmp.Compare(a.stage, b.stage), cmp.Compare(a.visit, b.visit),
	)
}

func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}
