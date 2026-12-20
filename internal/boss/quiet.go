package boss

import (
	"cmp"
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
// beyond what better players lose in the same part.
type Quieted struct {
	// Enough is false when either side has fewer than three pulls in which the
	// part was reached and pauses could be measured. Then nothing else holds
	// a number.
	Enough bool
	// Pulls counts those pulls on each side.
	Pulls Pair[int]
	// Share is the middle share of the part spent casting nothing, in
	// percent.
	Share Pair[float64]
	// Extra is the player's quiet time beyond better players' share, in
	// seconds a pull on average. It is below zero when the player casts
	// nothing less of the time than better players do.
	Extra time.Duration
	// PerPull is what that time costs in damage, and Percent the same as a
	// share of all the player's damage in the pulls counted.
	PerPull, Percent float64
}

// Quiet works out what time without casting costs in a part of the player's
// pulls, beyond what better players lose in the same part. A quiet second is
// taken to cost the player's average damage per second over that part of the
// same pull, quiet seconds included, which makes the cost a low estimate.
// Their damage over the time they were casting would credit to casting what
// keeps burning while they stand still: on one boss measured it gave four times
// as much. Time dead is not quiet time.
//
// A mechanic that stops everybody costs nothing here, since better players
// lose it too. One that stops only the player does cost: a job such as
// carrying something, or a mechanic only some players are given. Whether the
// time could have been spent casting is not a sum, and this does not say it.
func Quiet(mine, theirs []Pull, part Part) Quieted {
	type quiet struct {
		lived, quiet  time.Duration
		damage, whole float64
	}
	measure := func(pulls []Pull) []quiet {
		var out []quiet
		for i := range pulls {
			p := &pulls[i]
			if !p.GCD.Modelled {
				continue
			}
			var q quiet
			for _, s := range p.spans(part) {
				q.lived += s.To - s.From
				q.damage += p.damageIn(s.From, s.To, AllTargets)
				for _, pause := range p.Pauses {
					if pause.Reason != warcraftlogs.PauseDead {
						q.quiet += max(0, min(pause.End, s.To)-max(pause.Start, s.From))
					}
				}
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
	theirShare := share(b)
	out.Enough = true
	out.Share = Pair[float64]{100 * share(a), 100 * theirShare}
	var extra, cost, damage float64
	for _, q := range a {
		damage += q.whole
		more := q.quiet.Seconds() - theirShare*q.lived.Seconds()
		extra += more
		cost += more * q.damage / q.lived.Seconds()
	}
	out.Extra = time.Duration(extra / float64(len(a)) * float64(time.Second))
	out.PerPull = cost / float64(len(a))
	out.Percent = 100 * cost / max(1, damage)
	return out
}
