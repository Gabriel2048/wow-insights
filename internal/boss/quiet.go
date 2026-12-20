package boss

import (
	"cmp"
	"slices"
	"time"

	"wowinsight/internal/warcraftlogs"
)

// enoughQuiet is the fewest pulls on each side, with pauses measured, that
// say what quiet time costs.
const enoughQuiet = 3

// Part is a part of a pull: a stage, by part of its name, every stage the log marks IsIntermission,
// a boss cast as Avoid names one, or a stretch from the pull. The zero value
// is the whole pull.
type Part struct {
	Stage          string
	IsIntermission bool
	Ability        string
	Lasts          time.Duration
	// From and To count from the pull when nothing else is named, and To zero
	// is the end of the pull.
	From, To time.Duration
}

// spans are where a part is in one pull, up to when it was lost.
func (p *Pull) spans(part Part) []warcraftlogs.Span {
	until := p.Until()
	var out []warcraftlogs.Span
	add := func(from, to time.Duration) {
		if to = min(to, until); to > from {
			out = append(out, warcraftlogs.Span{From: from, To: to})
		}
	}
	if part.Stage == "" && !part.IsIntermission && part.Ability == "" {
		add(part.From, cmp.Or(part.To, until))
		return out
	}
	// Casts of an ability can overlap, and a stretch counted twice would be
	// quiet twice.
	var last time.Duration
	for _, s := range p.avoided([]Avoid{{Ability: part.Ability, Lasts: part.Lasts, Stage: part.Stage, IsIntermission: part.IsIntermission}}) {
		add(max(s.From, last), s.To)
		last = max(last, s.To)
	}
	return out
}

// Quieted is what time spent casting nothing costs in a part of the pulls,
// beyond what better players lose in the same stretch.
type Quieted struct {
	// Enough is false when either side has fewer than three pulls in which the
	// part was reached and pauses could be measured, or when more than a
	// quarter of the player's quiet time falls where fewer than three of
	// better players' pulls line up. Then nothing else holds a number.
	Enough bool
	// Pulls counts those pulls on each side.
	Pulls Pair[int]
	// Share is the middle share of the part spent casting nothing, in
	// percent.
	Share Pair[float64]
	// Extra is the player's quiet time beyond what better players spend quiet
	// in the same stretches, in seconds a pull on average. It is below zero
	// when the player casts nothing less of the time than better players do.
	Extra time.Duration
	// Costing is Extra weighed by what better players deal in those
	// stretches, in their own average: a second where they deal their
	// average counts whole, one where they deal nothing counts nothing.
	Costing time.Duration
	// Unpriced is the player's quiet time, a pull on average, in stretches
	// too few of better players' pulls line up with. It is in neither Extra
	// nor the cost.
	Unpriced time.Duration
	// PerPull is what Costing costs in damage, at each pull's own average,
	// and Percent the same as a share of all the player's damage in the pulls
	// counted.
	PerPull, Percent float64
}

// quietStep is how finely quiet time is lined up and priced.
const quietStep = time.Second

// unpricedAtMost is the share of the player's quiet time that may fall where
// too few of better players' pulls line up before there is no number.
const unpricedAtMost = 0.25

// Quiet works out what time without casting costs in a part of the player's
// pulls, beyond what better players lose in the same stretch. Each second the
// player spent quiet is lined up with the same moment in better players'
// kills, counted from the latest stage or boss cast before it that enough of
// them share (alignedAt), and costs what they deal at that moment in seconds
// of their own average, applied to the player's own average. Where better
// players deal next to nothing, such as while every boss takes far less
// damage, standing still costs next to nothing; where they deal as usual it
// costs a second of the player's damage. Time dead is not quiet time.
//
// A mechanic that stops everybody costs nothing here, since better players
// are quiet in the same stretch or deal nothing in it. One that stops only the
// player does cost: a job such as carrying something, or a mechanic only some
// players are given. Whether the time could have been spent casting is not a
// sum, and this does not say it.
func Quiet(mine, theirs []Pull, part Part) Quieted {
	type quiet struct {
		p            *Pull
		lived, quiet time.Duration
		spans        []warcraftlogs.Span
		whole        float64
	}
	measure := func(pulls []Pull) []quiet {
		var out []quiet
		for i := range pulls {
			p := &pulls[i]
			if !p.GCD.Modelled {
				continue
			}
			q := quiet{p: p, spans: p.spans(part)}
			for _, s := range q.spans {
				q.lived += s.To - s.From
				q.quiet += p.quietIn(s.From, s.To)
			}
			q.whole = p.damageIn(0, p.Until(), AllTargets)
			if q.lived > 0 {
				out = append(out, q)
			}
		}
		return out
	}
	share := func(qs []quiet) float64 {
		var v []float64
		for _, q := range qs {
			v = append(v, q.quiet.Seconds()/q.lived.Seconds())
		}
		return median(v)
	}
	a, b := measure(mine), measure(theirs)
	out := Quieted{Pulls: Pair[int]{len(a), len(b)}}
	if len(a) < enoughQuiet || len(b) < enoughQuiet {
		return out
	}
	// Better players' pulls are lined up with from wherever they reach, not
	// only from inside the part: a part that is a boss cast ends where the
	// cast does, and its next seconds are still the same moment.
	var kills []*aligned
	for i := range theirs {
		if theirs[i].GCD.Modelled && theirs[i].Until() > 0 {
			kills = append(kills, alignable(&theirs[i]))
		}
	}
	var extra, costing, unpriced, quietAll, cost, damage float64
	for _, q := range a {
		p := q.p
		marks := p.landmarks()
		avg := q.whole / max(time.Second, p.Until()).Seconds()
		damage += q.whole
		for _, s := range q.spans {
			for t := s.From; t < s.To; t += quietStep {
				step := min(quietStep, s.To-t)
				mineQuiet := p.quietIn(t, t+step).Seconds()
				quietAll += mineQuiet
				at := alignedAt(p, marks, t, step, kills)
				if len(at) < enoughQuiet {
					unpriced += mineQuiet
					continue
				}
				var dealt, theirQuiet float64
				for _, m := range at {
					dealt += m.k.p.damageIn(m.read, m.read+step, AllTargets) / step.Seconds() / m.k.avg
					theirQuiet += m.k.p.quietIn(m.x, m.x+step).Seconds()
				}
				dealt /= float64(len(at))
				more := mineQuiet - theirQuiet/float64(len(at))
				extra += more
				costing += more * dealt
				cost += more * dealt * avg
			}
		}
	}
	if unpriced > unpricedAtMost*quietAll {
		return out
	}
	n := float64(len(a))
	secs := func(v float64) time.Duration { return time.Duration(v / n * float64(time.Second)) }
	out.Enough = true
	out.Share = Pair[float64]{100 * share(a), 100 * share(b)}
	out.Extra, out.Costing, out.Unpriced = secs(extra), secs(costing), secs(unpriced)
	out.PerPull = cost / n
	out.Percent = 100 * cost / max(1, damage)
	return out
}

// quietIn is how long the player cast nothing between two moments, while
// alive.
func (p *Pull) quietIn(from, to time.Duration) time.Duration {
	var sum time.Duration
	for _, pause := range p.Pauses {
		if pause.Reason != warcraftlogs.PauseDead {
			sum += max(0, min(pause.End, to)-max(pause.Start, from))
		}
	}
	return sum
}

// landmark is a moment that is the same moment of the fight in every pull,
// however fast the raid was: the pull, the start of a stage by its name and
// visit, or the start of a boss cast by its name and the how-manyth time.
type landmark struct {
	key
	at time.Duration
}

// landmarks are a pull's, the latest first, by the same keys LinesUpWith
// counts a press from.
func (p *Pull) landmarks() []landmark {
	out := []landmark{{key: key{counted: FromPull}}}
	for i, s := range p.Stages {
		out = append(out, landmark{key{counted: FromStage, stage: s.ShortName(), visit: stageVisit(p.Stages, i)}, s.Start})
	}
	for ability, casts := range bossEvents(p.BossCasts) {
		for n, c := range casts {
			out = append(out, landmark{key{counted: FromBossCast, ability: ability, nth: n + 1}, c.Offset})
		}
	}
	slices.SortFunc(out, func(x, y landmark) int { return cmp.Or(cmp.Compare(y.at, x.at), compareKeys(x.key, y.key)) })
	return out
}

// stageOf is the stage a moment is in, by its name and visit, and empty for a
// pull with no stages.
func (p *Pull) stageOf(at time.Duration) (string, int) {
	for i := len(p.Stages) - 1; i >= 0; i-- {
		if p.Stages[i].Start <= at {
			return p.Stages[i].ShortName(), stageVisit(p.Stages, i)
		}
	}
	return "", 0
}

// aligned is a better player's pull, ready to be lined up with.
type aligned struct {
	p     *Pull
	marks map[key]time.Duration
	avg   float64
}

func alignable(p *Pull) *aligned {
	k := &aligned{p: p, marks: map[key]time.Duration{}}
	for _, m := range p.landmarks() {
		k.marks[m.key] = m.at
	}
	k.avg = max(1, p.damageIn(0, p.Until(), AllTargets)/p.Until().Seconds())
	return k
}

// moment is a moment in a better player's pull, and where its damage is read.
type moment struct {
	k       *aligned
	x, read time.Duration
}

// alignedAt is the moment in better players' pulls that a step of the
// player's lines up with: as long after the same landmark, the latest before
// it that at least three of them share and reach that far from, in the same
// stage, and where the damage graph can be read (readFrom). Raids reach a
// stage or a boss cast at different times, so the clock alone would price the
// wrong seconds. Empty when too few line up.
func alignedAt(p *Pull, marks []landmark, t, step time.Duration, kills []*aligned) []moment {
	stage, visit := p.stageOf(t)
	for _, m := range marks {
		if m.at > t {
			continue
		}
		var out []moment
		for _, k := range kills {
			at, ok := k.marks[m.key]
			x := at + t - m.at
			if !ok || x < 0 || x+step > k.p.Until() {
				continue
			}
			if s, v := k.p.stageOf(x); s != stage || v != visit {
				continue
			}
			read, ok := k.p.readFrom(x, step)
			if !ok {
				continue
			}
			out = append(out, moment{k, x, read})
		}
		if len(out) >= enoughQuiet {
			return out
		}
	}
	return nil
}

// graphTrails is how long the damage graph goes on showing what was dealt
// before. In one of the player's pulls it fell to nothing ten seconds into a
// stage that stopped all damage, and took longer than that to climb
// back after it.
const graphTrails = 10 * time.Second

// readFrom is where the damage graph shows what was dealt at a moment of a
// stage: the moment itself, or, in a stage's first seconds, the first moment
// the graph shows that stage alone. Read earlier, a short stretch where
// nothing can be dealt would look like the one before it. False when the
// stage ends before the graph shows it alone. A pull without stages is read
// where it is.
func (p *Pull) readFrom(x, step time.Duration) (time.Duration, bool) {
	for i := len(p.Stages) - 1; i >= 0; i-- {
		if s := p.Stages[i]; s.Start <= x {
			if i == 0 {
				break
			}
			read := max(x, s.Start+graphTrails)
			return read, read+step <= min(s.End, p.Until())
		}
	}
	return x, true
}
