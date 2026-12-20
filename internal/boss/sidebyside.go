package boss

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
)

const (
	// DefaultLowHealth is what counts as a boss nearly dead, in percent, when
	// the caller has no reason to choose: where execute talents begin.
	DefaultLowHealth = 30
	// beforeUse counts the casts just before the big cooldown as part of it:
	// what a player lines up for it goes off as it is pressed.
	beforeUse = 4 * time.Second
	// sideRowsFrom is the least a spell must be cast on one side for a row:
	// less is noise.
	sideRowsFrom = 0.2
	// sideRowsAtMost keeps the tables to the spells that make up most of play.
	sideRowsAtMost = 18
	// lowCastsFrom is how many casts at a boss that low a pull must have for
	// its shares to count.
	lowCastsFrom = 5
)

// Sides is how two groups of pulls differ in every part of play: what is
// cast in the big cooldown, outside it and at a boss that is nearly dead, time
// spent casting nothing, casts given up, and damage. Every value is the middle
// of the pulls on that side. It shows where the two differ, not why.
type Sides struct {
	// Cooldown is the big cooldown, and LowHealth what counts as nearly dead.
	Cooldown  string
	LowHealth float64
	// InEachUse is how often each spell is cast in one use of the big
	// cooldown and the four seconds before it. A pull with no use is left out.
	InEachUse []SpellRow
	// PerMinuteOutside is each spell's casts per minute outside it.
	PerMinuteOutside []SpellRow
	// AtLowHealth is the share of casts, in percent, that each spell makes up
	// of those at a boss under LowHealth, outside the big cooldown. Only pulls
	// with at least five such casts count, and PullsAtLowHealth is how many.
	AtLowHealth      []SpellRow
	PullsAtLowHealth Pair[int]
	// CastingNothing is the percent of the pull spent casting nothing, over
	// the pulls where that could be measured, which PullsMeasured counts.
	CastingNothing Pair[float64]
	PullsMeasured  Pair[int]
	// GivenUp is casts begun and abandoned, per minute.
	GivenUp Pair[float64]
	// DPS is damage per second, to everything and to bosses.
	DPS, DPSToBosses Pair[float64]
}

// SpellRow is one spell on both sides.
type SpellRow struct {
	Spell string
	A, B  float64
}

// Pair is one value on both sides.
type Pair[T int | float64] struct{ A, B T }

// part names one table of Sides.
type part int

const (
	inUse part = iota
	outside
	atLow
	parts
)

// played is one pull as SideBySide counts it.
type played struct {
	per      [parts]map[string]float64
	uses     int
	atLow    int
	modelled bool
	idle     float64
	givenUp  float64
	dps      float64
	toBosses float64
}

// SideBySide puts two groups of pulls side by side, a and b: usually the
// player's and better players'. lowHealth is what counts as nearly dead, in
// percent; zero is DefaultLowHealth.
func SideBySide(a, b []Pull, lowHealth float64, facts knowledge.Coaching) Sides {
	if lowHealth == 0 {
		lowHealth = DefaultLowHealth
	}
	measure := func(pulls []Pull) []played {
		var out []played
		for i := range pulls {
			if pulls[i].Until() > 0 {
				out = append(out, playedIn(&pulls[i], lowHealth, facts))
			}
		}
		return out
	}
	x, y := measure(a), measure(b)
	s := Sides{Cooldown: facts.Cooldown.Name, LowHealth: lowHealth}
	s.InEachUse = rows(x, y, inUse, func(p played) bool { return p.uses > 0 })
	s.PerMinuteOutside = rows(x, y, outside, func(played) bool { return true })
	s.AtLowHealth = rows(x, y, atLow, func(p played) bool { return p.atLow >= lowCastsFrom })
	s.PullsAtLowHealth = Pair[int]{count(x, func(p played) bool { return p.atLow >= lowCastsFrom }), count(y, func(p played) bool { return p.atLow >= lowCastsFrom })}
	modelled := func(p played) bool { return p.modelled }
	s.PullsMeasured = Pair[int]{count(x, modelled), count(y, modelled)}
	s.CastingNothing = middle(x, y, modelled, func(p played) float64 { return p.idle })
	all := func(played) bool { return true }
	s.GivenUp = middle(x, y, all, func(p played) float64 { return p.givenUp })
	s.DPS = middle(x, y, all, func(p played) float64 { return p.dps })
	s.DPSToBosses = middle(x, y, all, func(p played) float64 { return p.toBosses })
	return s
}

func playedIn(p *Pull, lowHealth float64, facts knowledge.Coaching) played {
	until := p.Until()
	lasts := facts.Cooldown.Lasts
	uses := p.pressed(facts.Cooldown.Name)
	inside := func(t time.Duration) bool {
		return slices.ContainsFunc(uses, func(u time.Duration) bool { return t >= u-beforeUse && t < u+lasts })
	}
	out := played{uses: len(uses), modelled: p.GCD.Modelled}
	var count [parts]map[string]float64
	for i := range parts {
		count[i], out.per[i] = map[string]float64{}, map[string]float64{}
	}
	var in time.Duration
	for _, u := range uses {
		in += min(lasts, until-u)
	}
	outsideFor := (until - in).Minutes()
	low := lowAt(p, lowHealth)
	for _, c := range p.Casts {
		if c.End > until || c.End < 0 {
			continue
		}
		if c.Cancelled {
			out.givenUp++
			continue
		}
		where := outside
		if inside(c.End) {
			where = inUse
		}
		count[where][c.Name]++
		if where == outside && c.TargetIsBoss && low(c.Target, c.End) {
			count[atLow][c.Name]++
			out.atLow++
		}
	}
	for _, pause := range p.Pauses {
		if pause.Reason == warcraftlogs.PauseDead {
			continue
		}
		out.idle += max(0, min(pause.End, until)-pause.Start).Seconds()
	}
	for spell, n := range count[inUse] {
		out.per[inUse][spell] = n / float64(max(1, out.uses))
	}
	for spell, n := range count[outside] {
		if outsideFor > 0 {
			out.per[outside][spell] = n / outsideFor
		}
	}
	for spell, n := range count[atLow] {
		out.per[atLow][spell] = 100 * n / float64(out.atLow)
	}
	secs := until.Seconds()
	out.idle = 100 * out.idle / secs
	out.givenUp = 60 * out.givenUp / secs
	out.dps = p.damageIn(0, until, AllTargets) / secs
	out.toBosses = p.damageIn(0, until, BossTargets) / secs
	return out
}

// lowAt reports whether a boss was last seen under some health at a moment.
// Health is read from the spec's own hits, so the last reading up to a second
// after the moment is the nearest there is.
func lowAt(p *Pull, below float64) func(target string, at time.Duration) bool {
	return func(target string, at time.Duration) bool {
		seen := false
		var percent float64
		for _, h := range p.Health {
			if h.Target != target {
				continue
			}
			if h.Offset > at+time.Second {
				break
			}
			seen, percent = true, h.Percent
		}
		return seen && percent < below
	}
}

// rows is one table: every spell cast often enough on either side, the most
// cast first.
func rows(a, b []played, in part, counts func(played) bool) []SpellRow {
	names := map[string]bool{}
	for _, p := range slices.Concat(a, b) {
		for n := range p.per[in] {
			names[n] = true
		}
	}
	mid := func(ps []played, spell string) float64 {
		var v []float64
		for _, p := range ps {
			if counts(p) {
				v = append(v, p.per[in][spell])
			}
		}
		return median(v)
	}
	var out []SpellRow
	for _, n := range slices.Sorted(maps.Keys(names)) {
		if x, y := mid(a, n), mid(b, n); x >= sideRowsFrom || y >= sideRowsFrom {
			out = append(out, SpellRow{Spell: n, A: x, B: y})
		}
	}
	slices.SortStableFunc(out, func(x, y SpellRow) int { return cmp.Compare(max(y.A, y.B), max(x.A, x.B)) })
	return out[:min(len(out), sideRowsAtMost)]
}

func count(ps []played, keep func(played) bool) int {
	n := 0
	for _, p := range ps {
		if keep(p) {
			n++
		}
	}
	return n
}

func middle(a, b []played, keep func(played) bool, of func(played) float64) Pair[float64] {
	get := func(ps []played) float64 {
		var v []float64
		for _, p := range ps {
			if keep(p) {
				v = append(v, of(p))
			}
		}
		return median(v)
	}
	return Pair[float64]{get(a), get(b)}
}
