// Package boss measures pulls of a boss (#100). It does no I/O and draws
// nothing.
//
// The sums of measure.go and the files beside it compare a player's pulls with
// better players': side by side, how long a cooldown sat ready, what a press
// lines up with, what another plan would have given, what quiet time costs,
// and whether a difference is real. They give numbers and no sentences.
//
// The plan of this file works out how a boss is played from better players'
// kills of it: when they press the big cooldown, what they hit, what they watch
// for and why. Its reasons and sentences go with #124.
//
// **It knows no boss.** Every name in a plan came out of the kills it was made
// from, and what a log cannot say about a spec comes from knowledge.Coaching.
// A rule that only makes sense for one fight does not belong here.
//
// It is quiet when it is unsure. A wrong sentence costs a player more than a
// missing one, so every rule has a way of saying "better players don't agree"
// or "we don't know". The thresholds and what each was measured on are in
// docs/decisions/2026-12-16-compare-with-better-players.md.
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
	// openingWindow is how long what a player hits says which boss they were
	// given. Later on a fight moves everybody around.
	openingWindow = 30 * time.Second
	// jobShare is how many of the kills must start on a boss for that to be a
	// job. One player in twelve starting elsewhere is an exception, and an
	// 8-in-10 range already leaves exceptions out.
	jobShare = 0.2

	// placeShare is how many of them must press somewhere for it to be a place
	// in the plan.
	placeShare = 0.6
	// agreeWithin is the widest range that still tells a player when to press.
	// Past 20 seconds the middle of them is not a time anybody could use.
	agreeWithin = 20 * time.Second

	// stagedShare is how many kills must have stages before counting from them
	// is considered.
	stagedShare = 0.8
	// tighterByAFifth is how much tighter counting from the stage must be.
	// The pull is one clock a player can follow, so a tie goes to it.
	tighterByAFifth = 0.8
	// stageSlack lets a press just before a stage count as in it: the log
	// starts a stage a moment after the raid sees it.
	stageSlack = time.Second

	// heldFrom is how long the cooldown sits ready before that is a decision.
	// Less is reaction time and finishing a cast.
	heldFrom = 8 * time.Second
)

// Plan is how better players play a boss.
type Plan struct {
	// Jobs has one entry, unless the kills split between bosses at the start.
	// Then it has one for each, the commonest first, because which boss a
	// player is given decides their timing.
	Jobs []Job
}

// Job is the plan for players who start on the same boss.
type Job struct {
	// Start is the boss they start on, and empty when there is only one job.
	Start string
	// Cooldown is the name of the one the plan is about.
	Cooldown string
	// Kills is how many kills the plan is made from.
	Kills int
	// FromStage says the times count from the start of each stage rather than
	// from the pull.
	FromStage bool
	// Places are when to press the cooldown, in order. Empty when there are
	// too few kills to say: see Ready.
	Places []Place
	// Rule is the plan in one line.
	Rule Line
	// Counted says what the times count from.
	Counted string
	// Notes are the reasons behind the rule and its exceptions.
	Notes []Line
	// With is what goes with the cooldown.
	With With
	// Fight is a typical kill, to draw the plan against.
	Fight Fight
}

// Ready reports whether there is a plan at all.
func (j Job) Ready() bool { return len(j.Places) > 0 }

// Line is a short claim and the sentence that explains it.
type Line struct{ Head, Text string }

// Spot says which use of the cooldown this is, so that two pulls can be lined
// up. Counted from the pull, Stage is empty and Nth counts every use.
type Spot struct {
	Stage string
	// Visit is 1 the first time the fight is in that stage, 2 when it comes
	// back to it.
	Visit int
	Nth   int
}

// Place is one use of the cooldown in the plan.
type Place struct {
	Spot
	// Label names it: "2nd", or the stage with a number where it needs one.
	Label string
	// Aim is the middle one of them, and Low to High holds 8 in 10. All count
	// from the pull, or from the stage.
	Aim, Low, High time.Duration
	// From is when those usually start counting: the pull, or the moment the
	// stage begins in a typical kill.
	From time.Duration
	// Kills is how many of them press here.
	Kills int

	// First marks the first use of the pull, which has no Wait.
	First bool
	// BelowHealth is the boss health, in percent, to wait for instead of a
	// time; zero for a place that goes by its Aim. HealthAt is when better
	// players' raids got there.
	BelowHealth float64
	HealthAt    time.Duration

	// Wait is how long it sat ready before they pressed it, in whole seconds.
	Wait time.Duration
	// Why is the reason they hold it, for a place that is Held.
	Why Reason

	// Target is what they hit with it, and empty when it can be either.
	Target string
	// Cue is the boss cast to watch for, and nil when none is steady enough or
	// when better players don't agree.
	Cue *Cue
	// Worth is their damage here against their other uses: 2 is twice as much.
	// Zero when it could not be compared.
	Worth float64

	// Potions is how many of them drink a damage potion with this use, and
	// PotionAt when the middle one does, from the press.
	Potions  int
	PotionAt time.Duration
	// potionEach is every one of them, for the picture.
	potionEach []time.Duration
}

// Agreed reports whether better players press this one close enough together
// to say when. Where they don't, the place must never be judged.
func (p Place) Agreed() bool { return p.High-p.Low <= agreeWithin }

// Held reports whether they leave it ready on purpose.
func (p Place) Held() bool { return p.Agreed() && p.Wait >= heldFrom }

// CountsMore reports whether they get far more out of this use than the others.
func (p Place) CountsMore() bool { return p.Worth >= worthTwice }

// TakesPotion reports whether the potion belongs with this use: as many of them
// drink it here as must press somewhere for it to be a place at all.
func (p Place) TakesPotion() bool {
	return p.Potions > 0 && float64(p.Potions) >= placeShare*float64(p.Kills)
}

// BuildPlan works out the plan from better players' kills. A spec nobody has
// written facts for has no plan, which the plan says.
func BuildPlan(kills []warcraftlogs.Kill, facts knowledge.Coaching) Plan {
	if !facts.Authored() {
		return Plan{Jobs: []Job{{Kills: len(kills), Rule: noFacts}}}
	}
	pulls := make([]pull, 0, len(kills))
	for _, k := range kills {
		pulls = append(pulls, readPull(k.BossPull, facts))
	}
	// Measured over every kill: the cooldown does not depend on the job.
	cooldown := cooldownOf(pulls, facts.Cooldown.Lasts)
	starts := jobs(pulls)
	if len(starts) < 2 {
		return Plan{Jobs: []Job{buildJob("", pulls, cooldown, facts)}}
	}
	var plan Plan
	for _, start := range starts {
		same := slices.DeleteFunc(slices.Clone(pulls), func(p pull) bool { return p.start != start })
		plan.Jobs = append(plan.Jobs, buildJob(start, same, cooldown, facts))
	}
	return plan
}

// jobs are the bosses enough of them start on, the commonest first.
func jobs(pulls []pull) []string {
	starts := map[string]int{}
	for _, p := range pulls {
		if p.start != "" {
			starts[p.start]++
		}
	}
	names := commonest(starts)
	return slices.DeleteFunc(names, func(name string) bool {
		return float64(starts[name]) < jobShare*float64(len(pulls))
	})
}

func buildJob(start string, pulls []pull, cooldown time.Duration, facts knowledge.Coaching) Job {
	job := Job{Start: start, Cooldown: facts.Cooldown.Name, Kills: len(pulls), Rule: noPlan(start, len(pulls))}
	if len(pulls) < warcraftlogs.MinKills {
		return job
	}
	var places map[Spot][]press
	places, job.FromStage = bestClock(pulls)
	if len(places) == 0 {
		return job
	}
	for spot, presses := range places {
		job.Places = append(job.Places, buildPlace(spot, presses, job.FromStage, cooldown, facts))
	}
	began := func(p Place) time.Duration {
		return median(times(places[p.Spot], func(u press) time.Duration { return u.at }))
	}
	slices.SortFunc(job.Places, func(a, b Place) int {
		return cmp.Or(cmp.Compare(began(a), began(b)), cmp.Compare(a.Stage, b.Stage), cmp.Compare(a.Nth, b.Nth))
	})
	label(job.Places)
	job.Rule = rule(job.Places)
	job.Counted = counted(job)
	job.Notes = notes(job.Places, facts)
	job.With = goesWith(pulls, job.Places, cooldown, facts)
	job.Fight = typicalFight(pulls, job.Places, job.FromStage)
	for i, p := range job.Places {
		job.Places[i].From = job.Fight.startOf(p.Spot)
	}
	return job
}

// press is one use of the cooldown in one kill.
type press struct {
	pull *pull
	// at is when, from the pull, and from the same from what the plan counts.
	at, from time.Duration
	// nth counts uses in the pull from 0, and previous is the one before.
	nth      int
	previous time.Duration
}

// bestClock groups the presses by place, counted from whichever of the pull
// and the stage brings better players closer together.
//
// Stages that end with the boss's health last longer in some raids than in
// others, and there a time from the pull misleads. Elsewhere the pull wins.
func bestClock(pulls []pull) (places map[Spot][]press, fromStage bool) {
	places = groupPresses(pulls, false)
	staged := 0
	for _, p := range pulls {
		if len(p.Stages) > 1 {
			staged++
		}
	}
	if float64(staged) < stagedShare*float64(len(pulls)) {
		return places, false
	}
	byStage := groupPresses(pulls, true)
	if len(byStage) > 0 && (len(places) == 0 || spread(byStage) < tighterByAFifth*spread(places)) {
		return byStage, true
	}
	return places, false
}

// groupPresses lines the pulls up and keeps the places enough of them share.
func groupPresses(pulls []pull, fromStage bool) map[Spot][]press {
	places := map[Spot][]press{}
	for i := range pulls {
		p := &pulls[i]
		seen := map[Spot]int{}
		for n, at := range p.uses {
			u := press{pull: p, at: at, from: at, nth: n}
			if n > 0 {
				u.previous = p.uses[n-1]
			}
			var spot Spot
			if fromStage && len(p.Stages) > 0 {
				stage := p.stageAt(at)
				spot.Stage, spot.Visit = p.Stages[stage].ShortName(), p.visit(stage)
				u.from = max(0, at-p.Stages[stage].Start)
			}
			seen[spot]++
			spot.Nth = seen[spot]
			places[spot] = append(places[spot], u)
		}
	}
	maps.DeleteFunc(places, func(_ Spot, v []press) bool {
		return float64(len(v)) < placeShare*float64(len(pulls))
	})
	return places
}

// spread is how far apart they press, in seconds, averaged over the places.
func spread(places map[Spot][]press) float64 {
	var sum time.Duration
	for _, v := range places {
		low, high := eightInTen(times(v, func(u press) time.Duration { return u.from }))
		sum += high - low
	}
	return sum.Seconds() / float64(len(places))
}

func buildPlace(spot Spot, presses []press, fromStage bool, cooldown time.Duration, facts knowledge.Coaching) Place {
	from := times(presses, func(u press) time.Duration { return u.from })
	p := Place{Spot: spot, Aim: median(from), Kills: len(presses)}
	p.Low, p.High = eightInTen(from)
	p.First = !slices.ContainsFunc(presses, func(u press) bool { return u.nth > 0 })
	p.Target = target(presses, facts)
	var steady time.Duration
	p.Cue, steady = findCue(presses)
	p.Worth = worth(presses, facts.Cooldown.Lasts)
	p.potionEach = potionsBeside(presses, facts.Potions)
	p.Potions, p.PotionAt = len(p.potionEach), median(p.potionEach)
	if p.First {
		waitForHealth(&p, presses, steady, facts.First.BelowHealth)
		return p
	}
	p.Wait = waited(presses, fromStage, cooldown)
	if p.Held() {
		p.Why = whyHeld(presses, p.Target, p.Wait, facts)
	}
	if !p.Agreed() {
		// Nothing may stand in for advice where there is none to give.
		p.Cue = nil
	}
	return p
}

// waited is how long the cooldown sat ready for the middle player.
//
// Counted from the stage it is the middle of each kill's own wait, because
// raids move at different speeds. Counted from the pull it is the middle press
// minus the middle moment it came back, so it agrees with the two times a page
// shows.
func waited(presses []press, fromStage bool, cooldown time.Duration) time.Duration {
	var at, back, own []time.Duration
	for _, u := range presses {
		if u.nth == 0 {
			continue
		}
		ready := u.previous + cooldown
		at, back, own = append(at, u.at), append(back, ready), append(own, u.at-ready)
	}
	if fromStage {
		return max(0, median(own).Round(time.Second))
	}
	return max(0, median(at).Round(time.Second)-median(back).Round(time.Second))
}

// Cooldowns in the game are whole steps of five seconds, and the log can put
// two presses a moment closer together than that.
const (
	cooldownStep = 5 * time.Second
	logJitter    = time.Second
)

// cooldownOf measures how long the cooldown is: the shortest time between two
// uses in any kill, rounded down to the step the game uses.
//
// The shortest gap is the cooldown plus however long the quickest player took,
// so rounding up would be wrong by a whole step. On a boss where everybody
// holds it every time there may be no quick one, and then this reads too long
// and the waits too short; on the one such boss measured, a single press in 12
// kills was quick enough.
func cooldownOf(pulls []pull, lasts time.Duration) time.Duration {
	uses := make([][]time.Duration, 0, len(pulls))
	for _, p := range pulls {
		uses = append(uses, p.uses)
	}
	return comesBack(uses, lasts)
}

// comesBack is cooldownOf for the presses of anything, pull by pull. It is zero
// when nobody pressed it twice.
func comesBack(pulls [][]time.Duration, lasts time.Duration) time.Duration {
	var shortest time.Duration
	for _, uses := range pulls {
		for i := 1; i < len(uses); i++ {
			// It cannot be pressed again while it is still running, so a gap
			// that short is one press logged twice.
			if gap := uses[i] - uses[i-1]; gap > lasts && (shortest == 0 || gap < shortest) {
				shortest = gap
			}
		}
	}
	return (shortest + logJitter).Truncate(cooldownStep)
}
