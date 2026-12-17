package boss

import (
	"cmp"
	"slices"
	"time"

	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
)

const (
	// cueWithin is how far back a cue may be. A player cannot count much
	// further from something they saw.
	cueWithin = 20 * time.Second
	// cueSlack lets a cast that starts just after the press be its cue: they
	// saw it coming and pressed with it.
	cueSlack = 1500 * time.Millisecond
	// cueShare is how many of the presses the cast must come before.
	cueShare = 0.75
	// cueAtMost is how often a boss may cast something for it to be a cue.
	// What it casts all the time tells nobody anything.
	cueAtMost = 8
	// cueRepeat joins casts of one ability into one event a player sees.
	cueRepeat = 6 * time.Second
	// A cast has an end worth watching for when its bar is long enough to be
	// seen, and short enough to be a cast bar.
	barFrom, barTo = 1500 * time.Millisecond, 12 * time.Second

	// targetShare is how many of them must hit the same thing for the plan to
	// name it.
	targetShare = 0.55

	// addsShare is how much of the damage must land on adds for them to be the
	// reason, and addsMore how much more than while waiting. The second keeps
	// out fights where there are always adds.
	addsShare, addsMore = 0.5, 0.15
	// graphBlur is how far the damage graph smears a burst: Warcraft Logs
	// smooths it, so the seconds before a press already show what came after
	// it. They are left out of the wait.
	graphBlur = 5 * time.Second
	// idleShare is how much of the wait they spend not casting when there is
	// nothing to hit.
	idleShare = 1.0 / 3
	// stageShare is how many of them must see the same stage start while they
	// wait.
	stageShare = 0.7
	// A target is new when it takes at least newFrom of their casts and took
	// less than oldUnder while they waited, for newShare of them.
	newFrom, oldUnder, newShare = 0.3, 0.1, 0.6
	// A target was away when awayShare of them went awayFor without hitting
	// it, and were back on it from backBefore ahead of the press to backAfter
	// into it. On the one hold this explains it was 10 of 12; on the other 15
	// never more than 5 of 12.
	awayFor, awayShare    = 4 * time.Second, 0.6
	backBefore, backAfter = 5 * time.Second, 3 * time.Second
	// awayWithin is how far back the last hit before that is looked for.
	awayWithin = 20 * time.Second

	// worthTwice is how much more one use must bring to count more than the
	// others. Measured, it found the two moments a boss takes extra damage and
	// nothing else.
	worthTwice = 2
	// tiedCloser is how much closer together the presses must be, counted from
	// the pull or a cue, for the first use not to go by the boss's health.
	// Half: on 13 bosses the best other clock was either under 0.35 of the
	// range counted from health, or over 0.6.
	tiedCloser = 0.5
	// aroundHealth is how far from the boss reaching that health the middle
	// one of them may press and still be said to wait for it. What better
	// players do goes before what a talent suggests. On 17 plans the middle
	// was within 9 seconds, or 27 and 42 seconds early.
	aroundHealth = 10 * time.Second
)

// Cue is a boss cast to watch for before pressing.
type Cue struct {
	Ability   string
	AbilityID int
	// Finishes says to watch for the end of the cast rather than its start.
	Finishes bool
	// After is how long after it they press, in whole seconds.
	After time.Duration
}

// findCue is the boss cast, its start or its end, that comes most steadily
// before these presses, and how wide the range of that is. Between two equally
// steady ones it is the nearer, which leaves a player less to count.
func findCue(presses []press) (*Cue, time.Duration) {
	type moment struct {
		ability  string
		finishes bool
	}
	before := map[moment][]time.Duration{}
	ids := map[string]int{}
	for _, u := range presses {
		for ability, casts := range bossEvents(u.pull.BossCasts) {
			ids[ability] = casts[0].AbilityID
			last := map[moment]time.Duration{}
			for _, c := range casts {
				if c.Offset <= u.at+cueSlack {
					last[moment{ability, false}] = c.Offset
				}
				if bar := c.CastTime(); bar >= barFrom && bar <= barTo && c.End <= u.at+cueSlack {
					last[moment{ability, true}] = c.End
				}
			}
			for m, at := range last {
				if u.at-at <= cueWithin {
					before[m] = append(before[m], u.at-at)
				}
			}
		}
	}
	type candidate struct {
		moment
		after, spread time.Duration
	}
	var found []candidate
	for m, after := range before {
		if float64(len(after)) < cueShare*float64(len(presses)) {
			continue
		}
		low, high := eightInTen(after)
		found = append(found, candidate{m, median(after), high - low})
	}
	if len(found) == 0 {
		return nil, 0
	}
	best := slices.MinFunc(found, func(a, b candidate) int {
		return cmp.Or(
			cmp.Compare(a.spread.Round(time.Second), b.spread.Round(time.Second)),
			cmp.Compare(a.after.Abs(), b.after.Abs()),
			cmp.Compare(a.ability, b.ability),
		)
	})
	return &Cue{
		Ability: best.ability, AbilityID: ids[best.ability], Finishes: best.finishes,
		After: max(0, best.after.Round(time.Second)),
	}, best.spread
}

// bossEvents groups a pull's boss casts by name, joining the ones a player
// sees as one and leaving out what the boss casts all the time.
func bossEvents(casts []warcraftlogs.BossCast) map[string][]warcraftlogs.BossCast {
	events := map[string][]warcraftlogs.BossCast{}
	last := map[string]time.Duration{}
	for _, c := range casts {
		at, seen := last[c.Name]
		last[c.Name] = c.Offset
		if !seen || c.Offset-at > cueRepeat {
			events[c.Name] = append(events[c.Name], c)
		}
	}
	for name, v := range events {
		if len(v) > cueAtMost {
			delete(events, name)
		}
	}
	return events
}

// waitForHealth makes the first use wait for the boss's health, when the facts
// say it does and better players don't show otherwise.
//
// The health is right even in a raid that is slower than theirs, where every
// time is wrong. But what they do goes first, and on some bosses they plainly
// go by something else: with the first adds, or long before the boss is low
// enough.
func waitForHealth(p *Place, presses []press, steady time.Duration, below float64) {
	if below == 0 {
		return
	}
	var drops, after []time.Duration
	for _, u := range presses {
		if at, ok := u.pull.dropsUnder(below); ok {
			drops, after = append(drops, at), append(after, u.at-at)
		}
	}
	if len(drops) > 0 {
		if median(after).Abs() > aroundHealth {
			return
		}
		low, high := eightInTen(after)
		other := p.High - p.Low
		if p.Cue != nil {
			other = min(other, steady)
		}
		if other.Seconds() < tiedCloser*(high-low).Seconds() {
			return
		}
	}
	p.BelowHealth, p.HealthAt = below, median(drops)
}

// target is what most of them hit while the cooldown runs, and empty when they
// split.
func target(presses []press, facts knowledge.Coaching) string {
	count := map[string]int{}
	n := 0
	for _, u := range presses {
		if name := mostHit(u.pull.Casts, facts.ShowsTarget, u.at, u.at+facts.Cooldown.Lasts, nil); name != "" {
			count[name]++
			n++
		}
	}
	names := commonest(count)
	if n == 0 || float64(count[names[0]]) < targetShare*float64(n) {
		return ""
	}
	return names[0]
}

// worth is their damage during this use against the middle of their other
// uses. The first of a pull is left out of those, because Bloodlust and the
// potion go with it.
func worth(presses []press, lasts time.Duration) float64 {
	var ratios []float64
	during := func(p *pull, at time.Duration) (float64, bool) {
		_, all := p.damage(at, at+lasts)
		return all, at+lasts <= p.Duration && all > 0
	}
	for _, u := range presses {
		here, ok := during(u.pull, u.at)
		if u.nth == 0 || !ok {
			continue
		}
		var others []float64
		for n, at := range u.pull.uses {
			if there, ok := during(u.pull, at); ok && n > 0 && n != u.nth {
				others = append(others, there)
			}
		}
		if len(others) > 0 {
			ratios = append(ratios, here/median(others))
		}
	}
	return median(ratios)
}

// Because is what explains a hold.
type Because int

// The reasons, in the order they are tried. Unknown is the honest answer when
// none fits, and the page must say it rather than guess.
const (
	Unknown Because = iota
	Adds
	NothingToHit
	NewStage
	NewTarget
	TargetAway
)

// Reason is why better players leave the cooldown ready.
type Reason struct {
	Because Because
	// Name is the stage or the target, where there is one.
	Name string
	// During and Waiting are the shares of their damage on adds, for Adds.
	// Waiting is the share of the wait without a cast, for NothingToHit, and
	// the share of them who could not hit the target, for TargetAway.
	During, Waiting float64
}

// whyHeld is the first reason that fits.
func whyHeld(presses []press, target string, wait time.Duration, facts knowledge.Coaching) Reason {
	var during, waiting, idle []float64
	stages, targets := map[string]int{}, map[string]int{}
	for _, u := range presses {
		ready, end := max(0, u.at-wait), u.at+facts.Cooldown.Lasts
		if adds, all := u.pull.damage(u.at, end); all > 0 {
			during = append(during, adds/all)
		}
		if adds, all := u.pull.damage(ready, u.at-graphBlur); all > 0 {
			waiting = append(waiting, adds/all)
		}
		if u.pull.GCD.Modelled {
			idle = append(idle, u.pull.notCasting(ready, u.at).Seconds()/wait.Seconds())
		}
		if len(u.pull.Stages) > 0 {
			if s := u.pull.Stages[u.pull.stageAt(u.at)]; s.Start > ready {
				stages[stageName(s.ShortName(), u.pull.visit(u.pull.stageAt(u.at)))]++
			}
		}
		old := shares(hits(u.pull.Casts, facts.ShowsTarget, ready, u.at, nil))
		for name, share := range shares(hits(u.pull.Casts, facts.ShowsTarget, u.at, end, nil)) {
			if share >= newFrom && old[name] < oldUnder {
				targets[name]++
			}
		}
	}
	most := func(count map[string]int, share float64) string {
		if names := commonest(count); len(names) > 0 && float64(count[names[0]]) >= share*float64(len(presses)) {
			return names[0]
		}
		return ""
	}
	if d, w := median(during), median(waiting); d >= addsShare && d-w >= addsMore {
		return Reason{Because: Adds, During: d, Waiting: w}
	}
	if i := median(idle); i >= idleShare {
		return Reason{Because: NothingToHit, Waiting: i}
	}
	if name := most(stages, stageShare); name != "" {
		return Reason{Because: NewStage, Name: name}
	}
	if name := most(targets, newShare); name != "" {
		return Reason{Because: NewTarget, Name: name}
	}
	if share := targetAway(presses, target, facts); share >= awayShare {
		return Reason{Because: TargetAway, Name: target, Waiting: share}
	}
	return Reason{}
}

// targetAway is the share of them who stopped hitting the target and were back
// on it when they pressed. They may well have kept casting, on something else,
// which is why NothingToHit does not see it: a boss that dives under while its
// adds stay.
func targetAway(presses []press, target string, facts knowledge.Coaching) float64 {
	if target == "" {
		return 0
	}
	away := 0
	for _, u := range presses {
		var on []time.Duration
		for _, c := range u.pull.Casts {
			if !c.Cancelled && c.Target == target && c.End > u.at-awayWithin && c.End <= u.at+backAfter &&
				slices.ContainsFunc(facts.ShowsTarget, func(a knowledge.Ability) bool { return a.ID == c.AbilityID }) {
				on = append(on, c.End)
			}
		}
		slices.Sort(on)
		for i := 1; i < len(on); i++ {
			if on[i] >= u.at-backBefore && on[i]-on[i-1] >= awayFor {
				away++
				break
			}
		}
	}
	return float64(away) / float64(len(presses))
}

func shares(count map[string]int) map[string]float64 {
	all := 0
	for _, n := range count {
		all += n
	}
	out := map[string]float64{}
	for name, n := range count {
		out[name] = float64(n) / float64(all)
	}
	return out
}
