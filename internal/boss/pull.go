package boss

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
)

// pull is a BossPull with what every rule asks of it worked out once.
type pull struct {
	warcraftlogs.BossPull
	// uses are when the cooldown was pressed.
	uses []time.Duration
	// start is the boss the player opened on, which is the job they had. Empty
	// when they opened on no boss at all.
	start string
}

func readPull(b warcraftlogs.BossPull, facts knowledge.Coaching) pull {
	p := pull{BossPull: b}
	for _, c := range b.Casts {
		if c.AbilityID == facts.Cooldown.ID && !c.Cancelled {
			p.uses = append(p.uses, c.End)
		}
	}
	slices.Sort(p.uses)
	p.start = mostHit(b.Casts, facts.ShowsTarget, 0, openingWindow, func(c warcraftlogs.Cast) bool { return c.TargetIsBoss })
	return p
}

// stageAt is the stage a moment belongs to, as an index into Stages.
func (p *pull) stageAt(at time.Duration) int {
	in := 0
	for i, s := range p.Stages {
		if s.Start <= at+stageSlack {
			in = i
		}
	}
	return in
}

// visit is how many times the fight had been in that stage by then.
func (p *pull) visit(stage int) int {
	n := 0
	for _, s := range p.Stages[:stage+1] {
		if s.ShortName() == p.Stages[stage].ShortName() {
			n++
		}
	}
	return n
}

// damage is what the player did per second between two moments, to adds and in
// all.
func (p *pull) damage(from, to time.Duration) (adds, all float64) {
	for _, t := range p.Damage {
		if t.DPS == nil {
			continue
		}
		var sum float64
		n := 0
		for _, point := range t.DPS.Points {
			if point.Offset >= from && point.Offset < to {
				sum += point.DPS
				n++
			}
		}
		if n == 0 {
			continue
		}
		all += sum / float64(n)
		if !t.IsBoss {
			adds += sum / float64(n)
		}
	}
	return adds, all
}

// notCasting is how much of a stretch the player spent doing nothing.
func (p *pull) notCasting(from, to time.Duration) time.Duration {
	var sum time.Duration
	for _, pause := range p.Pauses {
		sum += max(0, min(pause.End, to)-max(pause.Start, from))
	}
	return sum
}

// dropsUnder is when the boss the player opened on was first seen under a
// percentage of its health.
func (p *pull) dropsUnder(percent float64) (time.Duration, bool) {
	for _, h := range p.Health {
		if h.Percent < percent && (p.start == "" || h.Target == p.start) {
			return h.Offset, true
		}
	}
	return 0, false
}

// hits counts the casts of some spells that landed in a stretch, by target.
func hits(casts []warcraftlogs.Cast, spells []knowledge.Ability, from, to time.Duration, keep func(warcraftlogs.Cast) bool) map[string]int {
	count := map[string]int{}
	for _, c := range casts {
		if c.Cancelled || c.Target == "" || c.End < from || c.End >= to {
			continue
		}
		if slices.ContainsFunc(spells, func(a knowledge.Ability) bool { return a.ID == c.AbilityID }) && (keep == nil || keep(c)) {
			count[c.Target]++
		}
	}
	return count
}

// mostHit is the target most of them landed on, and empty when none did.
func mostHit(casts []warcraftlogs.Cast, spells []knowledge.Ability, from, to time.Duration, keep func(warcraftlogs.Cast) bool) string {
	names := commonest(hits(casts, spells, from, to, keep))
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// commonest is the names in a count, the most frequent first and ties by name,
// so that the same kills always give the same plan.
func commonest(count map[string]int) []string {
	return slices.SortedFunc(maps.Keys(count), func(a, b string) int {
		return cmp.Or(cmp.Compare(count[b], count[a]), cmp.Compare(a, b))
	})
}

func times(presses []press, of func(press) time.Duration) []time.Duration {
	out := make([]time.Duration, 0, len(presses))
	for _, u := range presses {
		out = append(out, of(u))
	}
	return out
}

// median is the middle value, or halfway between the middle two.
func median[T ~int64 | ~float64](v []T) T {
	if len(v) == 0 {
		return 0
	}
	v = slices.Sorted(slices.Values(v))
	mid := len(v) / 2
	if len(v)%2 == 1 {
		return v[mid]
	}
	return (v[mid-1] + v[mid]) / 2
}

// eightInTen is the range left after a tenth is cut from each end.
func eightInTen(v []time.Duration) (low, high time.Duration) {
	v = slices.Sorted(slices.Values(v))
	cut := len(v) / 10
	return v[cut], v[len(v)-1-cut]
}
