package boss

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
)

const (
	// DefaultDelay is how late after it is ready a plan presses, when the
	// caller has no reason to choose: a cast to finish, and reaction time.
	DefaultDelay = 1500 * time.Millisecond
	// replaySteps bounds how many presses one pull can be replayed with.
	replaySteps = 200
	// holdSlack lets a plan that holds for a cast take one that ended just
	// before it was ready.
	holdSlack = 500 * time.Millisecond

	// Pressing sooner is worth what a stretch with one use does more than one
	// without. The stretch is a use and a little after it, for what it sets
	// burning; a stretch is left out from the first 45 seconds, which hold
	// the opener, potions and Bloodlust; and a stretch touching something the
	// plan stays out of is left out on both sides.
	stretchMore    = 2 * time.Second
	stretchFrom    = 45 * time.Second
	stretchAvoided = 3 * time.Second
	// enoughWith and enoughWithout are the fewest stretches each side must
	// have for a number.
	enoughWith, enoughWithout = 4, 8

	// A smaller spell is worth what one use does by itself: its damage from
	// the press to the next one, at most ownFor, in uses outside the big
	// cooldown. A use from ownBefore before the big cooldown to its end is
	// part of the big cooldown.
	ownFor    = 12 * time.Second
	ownBefore = 6 * time.Second
	// fillerFrom is the shortest cast bar of a cast the smaller spell takes
	// the place of.
	fillerFrom = 500 * time.Millisecond
	// enoughOwn is the fewest uses that say what one does.
	enoughOwn = 4

	// Holding for a boss cast: a use from holdBefore before the cast ends to
	// holdAfter after it is on it, and what it does is counted from a little
	// before the cast ends over a use and holdBurns more, for what it sets
	// burning.
	holdBefore, holdAfter = 4 * time.Second, 8 * time.Second
	holdLead              = 2 * time.Second
	holdBurns             = 8 * time.Second
	// holdClear is how long after a use another stretch may begin.
	holdClear = 4 * time.Second
	// holdAfterOpener is how long after the opener a stretch with no use may
	// begin: the opener's burning is not counted as no use.
	holdAfterOpener = 6 * time.Second
	// holdMomentsAtMost bounds which such moments of a pull are counted.
	holdMomentsAtMost = 40
)

// Instead is another plan for one spell.
type Instead struct {
	// Spell is the one the plan is about, by its name in the log.
	Spell string
	// First is when the plan presses it first, when MovesFirst; otherwise
	// when the player did, or at the pull in a pull where they never did.
	MovesFirst bool
	First      time.Duration
	// Delay is how late after it is ready the plan presses it. DefaultDelay
	// is the usual choice; zero is no delay at all.
	Delay time.Duration
	// Lasts is how long one use lasts, and zero the big cooldown's.
	Lasts time.Duration
	// Avoid is what the plan does not press into.
	Avoid []Avoid
	// Room is how much must be free before such a stretch to still press,
	// and zero a whole use.
	Room time.Duration
	// HoldFor holds every use after the first until this boss cast ends. Its
	// worth is then weighed moment by moment.
	HoldFor string
	// Itself is what each of OwnUses did, in their order, for a spell that is
	// not the big cooldown: the player's damage by spell over each use's
	// stretch. Without it a smaller spell cannot be valued.
	Itself [][]warcraftlogs.SpellDamage
}

// Avoid is a stretch a plan stays out of: a boss cast, from its start for
// Lasts or as long as it really is when Lasts is zero, or a stage by part of
// its name, or every stage the log marks IsIntermission.
type Avoid struct {
	Ability        string
	Lasts          time.Duration
	Stage          string
	IsIntermission bool
}

// Valued says how a plan's worth was measured.
type Valued int

const (
	// ByStretches is the big cooldown pressed sooner: more uses that finish,
	// each worth a stretch with a use against one without.
	ByStretches Valued = iota
	// ByItself is a smaller spell pressed sooner: more uses, each worth what
	// the spell does by itself, less the cast it takes the place of.
	ByItself
	// ByMoments is holding for a boss cast: each use on such a moment against
	// the same moment in other pulls without one, the second only against
	// the second.
	ByMoments
)

// Replayed is what another plan would have given in the same pulls.
type Replayed struct {
	Cooldown, Delay time.Duration
	// Finished is how many uses ran to their end before the pull was lost,
	// the player's and the plan's.
	Finished, PlanFinished int
	Pulls                  []ReplayedPull
	Valued                 Valued
	// Enough is false when there was too little to measure what the plan is
	// worth. Then nothing below it holds a number.
	Enough bool
	// PerPull is what the plan adds in a pull, in damage, and Percent the
	// same as a share of all the player's damage in these pulls.
	PerPull, Percent float64
	// OneUse is what one more use adds, in damage, for ByStretches and
	// ByItself. With and Without are how many stretches it rests on, or for
	// ByItself With is how many uses.
	OneUse        float64
	With, Without int
	// For ByMoments.
	Moments []MomentWorth
	// Elsewhere is what a use adds away from such a moment, in seconds of the
	// pull's own average damage.
	Elsewhere float64
	// Now and Plan count the uses after the first, on such a moment and
	// elsewhere.
	Now, Plan OnIt
	// StandIn says better players' kills stood in for a moment the player's
	// own pulls had too few of. The worth is then likely, not shown.
	StandIn bool
}

// ReplayedPull is one pull, the player's presses and the plan's.
type ReplayedPull struct {
	Pressed, Plan          []time.Duration
	Finished, PlanFinished int
}

// MomentWorth is what the kth such moment of a pull does with a use on it and
// without one, in seconds of the pull's own average damage up to then, and
// how much of it landed on adds.
type MomentWorth struct {
	Which                 int
	With, Without         float64
	AddsWith, AddsWithout float64
	YourWith, YourWithout int
}

// OnIt counts uses on such a moment and elsewhere.
type OnIt struct{ On, Elsewhere int }

// OwnUse is one use of a smaller spell outside the big cooldown, the stretch
// whose damage by spell says what it does by itself. Pull indexes the pulls
// given.
type OwnUse struct {
	Pull int
	Span warcraftlogs.Span
}

// OwnUses are the uses a smaller spell is valued by, in the order Replay wants
// their damage in Instead.Itself.
func OwnUses(pulls []Pull, spell string, facts knowledge.Coaching) []OwnUse {
	var out []OwnUse
	for i := range pulls {
		p := &pulls[i]
		big := p.pressed(facts.Cooldown.Name)
		uses := p.pressed(spell)
		for n, u := range uses {
			end := u + ownFor
			if n+1 < len(uses) {
				end = min(end, uses[n+1])
			}
			if end > p.Until() || slices.ContainsFunc(big, func(b time.Duration) bool { return u >= b-ownBefore && u < b+facts.Cooldown.Lasts }) {
				continue
			}
			out = append(out, OwnUse{Pull: i, Span: warcraftlogs.Span{From: u, To: end}})
		}
	}
	return out
}

// Replay goes through the player's pulls again with another plan, and says
// what it would have given. theirs are better players' kills, which stand in
// for a moment the player's own pulls have too few of; they matter only for
// HoldFor. cooldown is how long the spell takes to come back.
func Replay(mine, theirs []Pull, plan Instead, cooldown time.Duration, facts knowledge.Coaching) Replayed {
	big := strings.EqualFold(plan.Spell, facts.Cooldown.Name)
	lasts := cmp.Or(plan.Lasts, facts.Cooldown.Lasts)
	room := cmp.Or(plan.Room, lasts)
	r := Replayed{Cooldown: cooldown, Delay: plan.Delay}
	for i := range mine {
		p := &mine[i]
		e := p.Until()
		row := ReplayedPull{Pressed: p.pressed(plan.Spell)}
		for _, t := range row.Pressed {
			if t+lasts <= e {
				row.Finished++
			}
		}
		spans := p.avoided(plan.Avoid)
		moments := p.ends(plan.HoldFor)
		var t time.Duration
		switch {
		case plan.MovesFirst:
			t = plan.First
		case len(row.Pressed) > 0:
			t = row.Pressed[0]
		}
		for steps := 0; t <= e && steps < replaySteps; steps++ {
			if plan.HoldFor != "" && len(row.Plan) > 0 {
				i := slices.IndexFunc(moments, func(m time.Duration) bool { return m >= t-holdSlack })
				if i < 0 {
					break
				}
				t = max(t, moments[i])
			}
			if i := slices.IndexFunc(spans, func(s warcraftlogs.Span) bool { return s.To > t && s.From-t < room }); i >= 0 {
				t = spans[i].To + plan.Delay
				continue
			}
			row.Plan = append(row.Plan, t)
			if t+lasts <= e {
				row.PlanFinished++
			}
			t += cooldown + plan.Delay
		}
		r.Finished += row.Finished
		r.PlanFinished += row.PlanFinished
		r.Pulls = append(r.Pulls, row)
	}
	switch {
	case plan.HoldFor != "":
		r.Valued = ByMoments
		r.byMoments(mine, theirs, plan, lasts)
	case big:
		r.Valued = ByStretches
		r.byStretches(mine, plan, lasts)
	default:
		r.Valued = ByItself
		r.byItself(mine, plan, facts)
	}
	return r
}

// avoided are the stretches of a pull a plan stays out of, in order.
func (p *Pull) avoided(what []Avoid) []warcraftlogs.Span {
	var out []warcraftlogs.Span
	for _, a := range what {
		if a.Stage != "" || a.IsIntermission {
			for _, s := range p.Stages {
				if matches(s.Name, a.Stage) || (a.IsIntermission && s.IsIntermission) {
					out = append(out, warcraftlogs.Span{From: s.Start, To: s.End})
				}
			}
			continue
		}
		for _, b := range p.BossCasts {
			if strings.EqualFold(b.Name, a.Ability) {
				end := b.End
				if a.Lasts > 0 {
					end = b.Offset + a.Lasts
				}
				out = append(out, warcraftlogs.Span{From: b.Offset, To: end})
			}
		}
	}
	slices.SortFunc(out, func(a, b warcraftlogs.Span) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To)) })
	return out
}

// ends are when a boss cast ended, each time a player sees it: casts of it
// closer together than cueRepeat are one.
func (p *Pull) ends(ability string) []time.Duration {
	if ability == "" {
		return nil
	}
	var out []time.Duration
	var last time.Duration
	seen := false
	for _, b := range p.BossCasts {
		if !strings.EqualFold(b.Name, ability) {
			continue
		}
		if !seen || b.Offset-last > cueRepeat {
			out = append(out, b.End)
		}
		last, seen = b.Offset, true
	}
	slices.Sort(out)
	return out
}

func (r *Replayed) gain(mine []Pull, one float64) {
	more := float64(r.PlanFinished - r.Finished)
	var damage []float64
	for i := range mine {
		damage = append(damage, mine[i].damageIn(0, mine[i].Until(), AllTargets))
	}
	r.Enough = true
	r.OneUse = one
	r.PerPull = more * one / float64(len(mine))
	r.Percent = 100 * more * one / max(1, sum(damage))
}

func (r *Replayed) byStretches(mine []Pull, plan Instead, lasts time.Duration) {
	w := lasts + stretchMore
	var with, without []float64
	for i := range mine {
		p := &mine[i]
		e, pressed := p.Until(), r.Pulls[i].Pressed
		spans := p.avoided(plan.Avoid)
		blocked := func(a time.Duration) bool {
			return slices.ContainsFunc(spans, func(s warcraftlogs.Span) bool { return s.From < a+w && s.To+stretchAvoided > a })
		}
		for n, u := range pressed {
			if n > 0 && u+w <= e && !blocked(u) {
				with = append(with, p.damageIn(u, u+w, AllTargets))
			}
		}
		for a := stretchFrom; a+w <= e; a += w / 2 {
			if !blocked(a) && !slices.ContainsFunc(pressed, func(u time.Duration) bool { return u-w < a && a < u+w+stretchMore }) {
				without = append(without, p.damageIn(a, a+w, AllTargets))
			}
		}
	}
	r.With, r.Without = len(with), len(without)
	if len(mine) == 0 || len(with) < enoughWith || len(without) < enoughWithout {
		return
	}
	r.gain(mine, median(with)-median(without))
}

// byItself values a smaller spell by what each use did by itself, less the
// cast it takes the place of: the average hit of what the player casts with a
// cast bar in the same stretches.
func (r *Replayed) byItself(mine []Pull, plan Instead, facts knowledge.Coaching) {
	uses := OwnUses(mine, plan.Spell, facts)
	if len(plan.Itself) != len(uses) {
		return
	}
	var each []float64
	var fillerTotal float64
	fillerHits := 0
	for n, u := range uses {
		fillers := mine[u.Pull].fillers(plan.Spell)
		var own float64
		for _, s := range plan.Itself[n] {
			switch {
			case strings.HasPrefix(strings.ToLower(s.Spell), strings.ToLower(plan.Spell)):
				own += s.Total
			case fillers[strings.ToLower(s.Spell)] && s.Ticks == 0 && s.Hits > 0:
				fillerTotal += s.Total
				fillerHits += s.Hits
			}
		}
		if own > 0 {
			each = append(each, own)
		}
	}
	r.With = len(each)
	if len(mine) == 0 || len(each) < enoughOwn {
		return
	}
	var less float64
	if fillerHits > 0 {
		less = fillerTotal / float64(fillerHits)
	}
	r.gain(mine, mean(each)-less)
}

// fillers are the spells of a pull cast with a cast bar, other than one: what
// an instant takes the place of.
func (p *Pull) fillers(but string) map[string]bool {
	out := map[string]bool{}
	for _, c := range p.Casts {
		if c.End-c.Offset > fillerFrom && !strings.EqualFold(c.Name, but) {
			out[strings.ToLower(c.Name)] = true
		}
	}
	return out
}

// held is what holding for a cast measured in one set of pulls.
type held struct {
	with, without       map[int][]float64
	addsWith, addsNot   map[int][]float64
	offWith, offWithout []float64
}

// measureHeld weighs each such moment with a use on it and without, in
// seconds of each pull's own average damage up to then, so that a better
// player's kill can stand in where the player never did it.
func measureHeld(pulls []Pull, spell, ability string, lasts time.Duration) held {
	long := lasts + holdBurns
	h := held{with: map[int][]float64{}, without: map[int][]float64{}, addsWith: map[int][]float64{}, addsNot: map[int][]float64{}}
	for i := range pulls {
		p := &pulls[i]
		e, ms, uses := p.Until(), p.ends(ability), p.pressed(spell)
		if len(uses) == 0 || e < long {
			continue
		}
		window := func(a time.Duration, t Targets) float64 {
			return p.damageIn(a, a+long, t) / p.average(a+long)
		}
		for k, m := range ms {
			a := m - holdLead
			if a+long > e || m <= uses[0]+lasts || k+1 > holdMomentsAtMost {
				continue
			}
			switch {
			case slices.ContainsFunc(uses, func(u time.Duration) bool { return onMoment(u, ms) == k+1 }):
				h.with[k+1] = append(h.with[k+1], window(a, AllTargets))
				h.addsWith[k+1] = append(h.addsWith[k+1], window(a, AddTargets))
			case !slices.ContainsFunc(uses, func(u time.Duration) bool { return u > a-lasts && u < a+lasts }):
				h.without[k+1] = append(h.without[k+1], window(a, AllTargets))
				h.addsNot[k+1] = append(h.addsNot[k+1], window(a, AddTargets))
			}
		}
		clear := func(a time.Duration) bool {
			return !slices.ContainsFunc(ms, func(m time.Duration) bool { return m-holdLead < a+long && m-holdLead+long > a })
		}
		for n, u := range uses {
			if n > 0 && u-holdLead+long <= e && clear(u-holdLead) {
				h.offWith = append(h.offWith, window(u-holdLead, AllTargets))
			}
		}
		for a := uses[0] + lasts + holdAfterOpener; a+long <= e; a += long / 2 {
			if clear(a) && !slices.ContainsFunc(uses, func(u time.Duration) bool { return u > a-lasts-holdClear && u < a+long }) {
				h.offWithout = append(h.offWithout, window(a, AllTargets))
			}
		}
	}
	return h
}

// onMoment says which moment a use is on, counted from 1, and 0 for none.
func onMoment(u time.Duration, ms []time.Duration) int {
	return 1 + slices.IndexFunc(ms, func(m time.Duration) bool { return u >= m-holdBefore && u <= m+holdAfter })
}

func (r *Replayed) byMoments(mine, theirs []Pull, plan Instead, lasts time.Duration) {
	long := lasts + holdBurns
	a := measureHeld(mine, plan.Spell, plan.HoldFor, lasts)
	b := measureHeld(theirs, plan.Spell, plan.HoldFor, lasts)
	// pick is the player's own pulls where there are two, and better players'
	// kills standing in, half or whole, where there are fewer.
	pick := func(x, y []float64) (float64, bool) {
		switch {
		case len(x) >= 2 || (len(x) == 1 && len(y) == 0):
			return median(x), true
		case len(x) == 1:
			r.StandIn = true
			return (x[0] + median(y)) / 2, true
		case len(y) > 0:
			r.StandIn = true
			return median(y), true
		}
		return 0, false
	}
	adds := map[int]float64{}
	var known []float64
	for k := 1; k <= holdMomentsAtMost; k++ {
		with, okWith := pick(a.with[k], b.with[k])
		without, okWithout := pick(a.without[k], b.without[k])
		if !okWith || !okWithout {
			continue
		}
		adds[k] = with - without
		known = append(known, adds[k])
		m := MomentWorth{Which: k, With: with, Without: without, YourWith: len(a.with[k]), YourWithout: len(a.without[k])}
		m.AddsWith, _ = pick(a.addsWith[k], b.addsWith[k])
		m.AddsWithout, _ = pick(a.addsNot[k], b.addsNot[k])
		r.Moments = append(r.Moments, m)
	}
	offWith, okWith := pick(a.offWith, b.offWith)
	offWithout, okWithout := pick(a.offWithout, b.offWithout)
	if len(known) == 0 || !okWith || !okWithout || len(mine) == 0 {
		r.Moments, r.StandIn = nil, false
		return
	}
	r.Elsewhere = offWith - offWithout
	worth := func(u time.Duration, ms []time.Duration) (float64, bool) {
		k := onMoment(u, ms)
		if k == 0 {
			return r.Elsewhere, false
		}
		if v, ok := adds[k]; ok {
			return v, true
		}
		// A moment nobody here was without a use on: the others stand in.
		return mean(known), true
	}
	var gain, damage float64
	for i := range mine {
		p := &mine[i]
		e, ms := p.Until(), p.ends(plan.HoldFor)
		count := func(uses []time.Duration, n *OnIt) float64 {
			var total float64
			for k, u := range uses {
				if k == 0 || u+lasts > e {
					continue
				}
				v, on := worth(u, ms)
				if on {
					n.On++
				} else {
					n.Elsewhere++
				}
				total += v * p.average(u+long)
			}
			return total
		}
		gain += count(r.Pulls[i].Plan, &r.Plan) - count(r.Pulls[i].Pressed, &r.Now)
		damage += p.damageIn(0, e, AllTargets)
	}
	r.Enough = true
	r.PerPull = gain / float64(len(mine))
	r.Percent = 100 * gain / max(1, damage)
	if math.IsNaN(r.Percent) {
		r.Enough = false
	}
}
