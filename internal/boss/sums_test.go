package boss

import (
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"wowinsight/internal/warcraftlogs"
)

// pullLength is how long every hand-written pull here lasts, in seconds.
const pullLength = 360

// sumPull is a six-minute pull with the big cooldown pressed at these seconds,
// a filler with a cast bar ending every two seconds at the boss, and 100
// damage a second to the boss. night is zero for a better player's kill.
func sumPull(night int, uses ...float64) Pull {
	p := Pull{Night: night}
	p.Killed, p.Duration, p.GCD.Modelled = true, sec(pullLength), true
	for _, at := range uses {
		p.Casts = append(p.Casts, warcraftlogs.Cast{Name: "Big Cooldown", Offset: sec(at), End: sec(at)})
	}
	for s := 2.0; s < pullLength; s += 2 {
		p.Casts = append(p.Casts, warcraftlogs.Cast{Name: "Filler", Offset: sec(s - 1.5), End: sec(s), Target: "Boss", TargetIsBoss: true})
	}
	p.Damage = []warcraftlogs.TargetDamage{
		{Target: "Boss", IsBoss: true, DPS: steady(100)},
		{Target: "Add", DPS: steady(0)},
	}
	return p
}

func steady(dps float64) *warcraftlogs.DPSGraph {
	g := &warcraftlogs.DPSGraph{Interval: time.Second}
	for s := range pullLength + 1 {
		g.Points = append(g.Points, warcraftlogs.DPSPoint{Offset: sec(float64(s)), DPS: dps})
	}
	return g
}

// more adds damage a second to one target, 0 for the boss and 1 for the add,
// over a stretch.
func more(p *Pull, target int, from, to, dps float64) {
	for s := int(from); s < int(to); s++ {
		p.Damage[target].DPS.Points[s].DPS += dps
	}
}

func about(got, want, within float64) bool { return math.Abs(got-want) <= within }

// A player who died at 3:20 pressed nothing afterwards, and a press the log
// puts after that is not theirs to answer for. How long the cooldown sat ready
// stops counting at the death too.
func TestNothingCountsAfterThePlayerDied(t *testing.T) {
	p := sumPull(1, 10, 70, 130, 250)
	p.Killed, p.DiedAt = false, sec(200)
	w, err := WaitsOf([]Pull{p}, "Big Cooldown", sec(60))
	if err != nil {
		t.Fatalf("waits: %v", err)
	}
	if got := len(w.Pulls[0].Uses); got != 3 {
		t.Errorf("got %d presses, want 3 (the one at 4:10 is after the death)", got)
	}
	if got := w.Pulls[0].UnusedAtEnd; got != sec(10) {
		t.Errorf("sat ready %v at the end, want 10s: from 3:10, when it came back, to the death at 3:20", got)
	}
	s := SideBySide([]Pull{p}, []Pull{sumPull(0, 10, 70, 130, 190, 250, 310)}, 0, facts())
	if !about(s.DPS.A, 100, 0.01) {
		t.Errorf("damage a second %.1f, want 100: the time after the death must not dilute it", s.DPS.A)
	}
}

// A wipe that was lost for the player at 2:30, because a quarter of the raid
// was dead, counts until then: a use that ran past it never finished, and the
// plan presses nothing after it.
func TestAWipeCountsUntilItWasLost(t *testing.T) {
	p := sumPull(1, 10, 100, 140)
	p.Killed, p.LostAt = false, sec(150)
	r := Replay([]Pull{p}, nil, Instead{Spell: "Big Cooldown"}, sec(60), facts())
	if r.Finished != 2 {
		t.Errorf("%d of the player's uses finished, want 2: the one at 2:20 ran past 2:30", r.Finished)
	}
	if want := []time.Duration{sec(10), sec(70), sec(130)}; !reflect.DeepEqual(r.Pulls[0].Plan, want) {
		t.Errorf("the plan presses at %v, want %v and nothing after the pull was lost", r.Pulls[0].Plan, want)
	}
	if r.PlanFinished != 3 {
		t.Errorf("%d of the plan's uses finished, want 3: the one at 2:10 ends at 2:24", r.PlanFinished)
	}
}

// Asked the same thing twice, every sum answers the same. The proof of
// concept's model gave 4% and 10% for one fix; ours must not do the like, so
// nothing is added up in the order of a map and the one shuffle is seeded.
func TestTheSamePullsGiveTheSameNumbers(t *testing.T) {
	t.Parallel()
	mine := func() []Pull {
		var out []Pull
		for i := range 6 {
			p := sumPull(1+i%2, 10, 100+float64(i), 190)
			more(&p, 0, 100, 114, float64(50*i))
			p.Pauses = []warcraftlogs.Pause{{Start: sec(40), End: sec(40 + float64(i))}}
			out = append(out, p)
		}
		return out
	}
	theirs := func() []Pull {
		var out []Pull
		for i := range 6 {
			out = append(out, sumPull(0, 10, 70+float64(i), 130, 190, 250, 310))
		}
		return out
	}
	marks := func(ps []Pull) []Mark {
		var out []Mark
		for i := range ps {
			out = append(out, Mark{Pull: &ps[i], At: sec(90)})
		}
		return out
	}
	run := func() []any {
		a, b := mine(), theirs()
		return []any{
			SideBySide(a, b, 0, facts()),
			Replay(a, b, Instead{Spell: "Big Cooldown", Delay: DefaultDelay}, sec(60), facts()),
			Compare(marks(a), marks(b), Stretch{To: sec(30)}, facts()),
			Quiet(a, b, Part{}),
			LinesUpWith(a, "Big Cooldown", 2, sec(60)),
		}
	}
	first, second := run(), run()
	for i := range first {
		if !reflect.DeepEqual(first[i], second[i]) {
			t.Errorf("sum %d gave\n%+v\nthen\n%+v", i, first[i], second[i])
		}
	}
}

// With two pulls there are too few uses to say what one is worth, and a
// number made up from them would be believed. Replay says so instead.
func TestReplaySaysWhenThereIsTooLittleToMeasure(t *testing.T) {
	pulls := []Pull{sumPull(1, 10, 100), sumPull(1, 10, 100)}
	r := Replay(pulls, nil, Instead{Spell: "Big Cooldown"}, sec(60), facts())
	if r.Enough || r.Percent != 0 || r.PerPull != 0 {
		t.Errorf("enough %v, %.2f%%, %.0f a pull: want no number from 2 uses after the opener", r.Enough, r.Percent, r.PerPull)
	}
	if r.PlanFinished <= r.Finished {
		t.Errorf("the plan finished %d against %d: the count itself is still given", r.PlanFinished, r.Finished)
	}
	small := Replay(pulls, nil, Instead{Spell: "Small"}, sec(30), facts())
	if small.Enough {
		t.Error("a smaller spell had a worth without what it did by itself")
	}
}

// One pull on a side is no comparison, and Compare says so rather than giving
// a difference and a chance that it is luck.
func TestCompareSaysWhenThereIsTooLittleToMeasure(t *testing.T) {
	a, b := []Pull{sumPull(1, 10)}, []Pull{sumPull(0, 10), sumPull(0, 10)}
	c := Compare([]Mark{{Pull: &a[0], At: sec(60)}}, []Mark{{Pull: &b[0], At: sec(60)}, {Pull: &b[1], At: sec(60)}}, Stretch{To: sec(20)}, facts())
	if c.Enough || c.Diff != 0 || c.Luck != 0 {
		t.Errorf("got %+v, want no number from one pull", c)
	}
	late := Compare([]Mark{{Pull: &a[0], At: sec(350)}}, nil, Stretch{To: sec(20)}, facts())
	if late.LeftOut != 1 {
		t.Errorf("left out %d, want 1: the pull ended before the stretch did", late.LeftOut)
	}
}

// A player who holds the cooldown 30 seconds each time ends a six-minute pull
// with four uses where pressing it when ready gives six. Each extra use is
// worth what a stretch with a use does more than one without, measured in
// their own pulls.
func TestPressingSoonerCountsTheUsesThatFinish(t *testing.T) {
	var pulls []Pull
	for range 5 {
		p := sumPull(1, 10, 100, 190, 280)
		for _, u := range []float64{10, 100, 190, 280} {
			more(&p, 0, u, u+14, 300)
		}
		pulls = append(pulls, p)
	}
	r := Replay(pulls, nil, Instead{Spell: "Big Cooldown"}, sec(60), facts())
	if r.Finished != 20 || r.PlanFinished != 30 {
		t.Errorf("finished %d and %d, want 20 and 30: six uses fit in each pull pressed when ready", r.Finished, r.PlanFinished)
	}
	if !r.Enough || r.Valued != ByStretches {
		t.Fatalf("enough %v, valued %d: want a worth by stretches", r.Enough, r.Valued)
	}
	if !about(r.OneUse, 300*14, 1) {
		t.Errorf("one use adds %.0f, want %d: 300 more a second for its 14 seconds", r.OneUse, 300*14)
	}
	if !about(r.PerPull, 2*300*14, 1) {
		t.Errorf("the plan adds %.0f a pull, want two uses' worth", r.PerPull)
	}
}

// A plan can stay out of a stretch the boss cannot be hurt in. The use that
// would have gone into it waits until it is over.
func TestAPlanStaysOutOfWhatItAvoids(t *testing.T) {
	p := sumPull(1, 10)
	p.Stages = []warcraftlogs.Phase{{Name: "Away", Start: sec(60), End: sec(100), IsIntermission: true}}
	r := Replay([]Pull{p}, nil, Instead{Spell: "Big Cooldown", Avoid: []Avoid{{IsIntermission: true}}}, sec(60), facts())
	if got := r.Pulls[0].Plan; len(got) < 2 || got[1] != sec(100) {
		t.Errorf("the plan presses at %v, want the second use at 1:40, as the stretch ends", got)
	}
}

// Holding for adds: each wave of adds grows, so the second wave is only ever
// compared with the second wave. A later, bigger wave standing in for an early
// one once made holding worth 8 to 17% where about 1% was right.
func TestHoldingComparesEachWaveOnlyWithTheSameWave(t *testing.T) {
	waves := func(p *Pull) {
		p.BossCasts = []warcraftlogs.BossCast{bossCast("Call Adds", 96, 100), bossCast("Call Adds", 216, 220)}
		// The second wave is much bigger, with a use on it or not.
		more(p, 1, 218, 240, 2000)
	}
	var mine []Pull
	for range 3 {
		on := sumPull(1, 10, 100)
		more(&on, 1, 98, 120, 500)
		waves(&on)
		mine = append(mine, on)
		off := sumPull(1, 10, 160)
		waves(&off)
		mine = append(mine, off)
	}
	r := Replay(mine, nil, Instead{Spell: "Big Cooldown", HoldFor: "Call Adds"}, sec(60), facts())
	if !r.Enough || r.Valued != ByMoments {
		t.Fatalf("enough %v, valued %d: want a worth moment by moment", r.Enough, r.Valued)
	}
	if len(r.Moments) != 1 || r.Moments[0].Which != 1 {
		t.Fatalf("got moments %+v, want only the first wave: nobody used it on the second", r.Moments)
	}
	if m := r.Moments[0]; !about(m.Without, 22, 0.5) {
		t.Errorf("the first wave without a use is %.1f seconds of their average, want 22: the second wave's damage leaked into it", m.Without)
	}
	if r.StandIn {
		t.Error("better players stood in, but the player's own pulls had enough of the first wave")
	}
}

// A smaller spell mostly goes off inside the big cooldown, so a stretch with
// it against one without would count that too. It is worth what it does by
// itself outside the big cooldown, less the cast it takes the place of.
func TestASmallerSpellIsWorthWhatItDoesItself(t *testing.T) {
	var pulls []Pull
	for range 2 {
		p := sumPull(1, 10, 70)
		for _, at := range []float64{40, 120, 200} {
			p.Casts = append(p.Casts, warcraftlogs.Cast{Name: "Small", Offset: sec(at), End: sec(at)})
		}
		// Pressed inside the big cooldown: not one of its own.
		p.Casts = append(p.Casts, warcraftlogs.Cast{Name: "Small", Offset: sec(72), End: sec(72)})
		pulls = append(pulls, p)
	}
	uses := OwnUses(pulls, "Small", facts())
	if len(uses) != 6 {
		t.Fatalf("got %d uses outside the big cooldown, want 6 (the one at 1:12 is inside it)", len(uses))
	}
	itself := make([][]warcraftlogs.SpellDamage, len(uses))
	for i := range itself {
		itself[i] = []warcraftlogs.SpellDamage{
			{Spell: "Small", Hits: 1, Total: 1000},
			{Spell: "Small Burn", Ticks: 4, Total: 500},
			{Spell: "Filler", Hits: 2, Total: 400},
		}
	}
	r := Replay(pulls, nil, Instead{Spell: "Small", Lasts: sec(1), Itself: itself}, sec(30), facts())
	if !r.Enough || r.Valued != ByItself {
		t.Fatalf("enough %v, valued %d: want a worth by what the spell does itself", r.Enough, r.Valued)
	}
	if !about(r.OneUse, 1300, 0.01) {
		t.Errorf("one use adds %.0f, want 1300: 1500 of its own less one filler hit of 200", r.OneUse)
	}
}

// Two players are compared in seconds of each one's own average damage up to
// that moment, so that gear and group drop out. A player with twice the gear
// who plays the stretch the same is no better at it; and what a kill does
// after the stretch, in the burn at the end, does not change how it is
// measured.
func TestTwoPlayersAreComparedInTheirOwnSeconds(t *testing.T) {
	var a, b []Pull
	for range 4 {
		strong := sumPull(1, 10)
		more(&strong, 0, 0, pullLength, 100)
		a = append(a, strong)
		weak := sumPull(0, 10)
		more(&weak, 0, 200, pullLength, 5000)
		b = append(b, weak)
	}
	marks := func(ps []Pull) []Mark {
		var out []Mark
		for i := range ps {
			out = append(out, Mark{Pull: &ps[i], At: sec(60)})
		}
		return out
	}
	c := Compare(marks(a), marks(b), Stretch{To: sec(20)}, facts())
	if !c.Enough {
		t.Fatal("four pulls a side are enough")
	}
	if !about(c.Diff, 2000, 1) {
		t.Errorf("a minus b is %.0f, want 2000 in damage alone", c.Diff)
	}
	if !about(c.OwnDiff, 0, 0.01) {
		t.Errorf("a minus b is %.2f seconds of their own average, want 0: both did 20 seconds of their usual", c.OwnDiff)
	}
}

// Two groups with as many uses in the stretch, and a night that is all on one
// side: the second is said to be unfair.
func TestCompareSaysWhatMakesItUnfair(t *testing.T) {
	var a, b []Pull
	for range 4 {
		a = append(a, sumPull(1, 10, 70))
		b = append(b, sumPull(2, 10))
	}
	marks := func(ps []Pull) []Mark {
		var out []Mark
		for i := range ps {
			out = append(out, Mark{Pull: &ps[i], At: sec(60)})
		}
		return out
	}
	c := Compare(marks(a), marks(b), Stretch{To: sec(30)}, facts())
	for _, want := range []Unfair{UnequalUses, OneNightOneSide} {
		found := false
		for _, u := range c.Unfair {
			found = found || u == want
		}
		if !found {
			t.Errorf("unfair %v, want %d among them", c.Unfair, want)
		}
	}
	if len(c.ByNight) != 2 || c.ByNight[0] != (NightCount{Night: 1, A: 4}) {
		t.Errorf("by night %+v, want night 1 all on a and night 2 all on b", c.ByNight)
	}
}

// A player's second press follows a stage starting, three seconds in, while
// the stage starts at a different time in every pull. Counted from the stage
// it is tight; counted from the pull it is not. A boss cast at the very start
// of the stage fits as well, and both are given: nothing here can tell which
// one the player goes by.
func TestLinesUpWithFindsWhatAPressFollows(t *testing.T) {
	var pulls []Pull
	for i := range 6 {
		start := 70 + 9*float64(i)
		p := sumPull(1, 10, start+3)
		p.Stages = []warcraftlogs.Phase{{Name: "First", Start: 0, End: sec(start)}, {Name: "Second", Start: sec(start), End: sec(pullLength)}}
		p.BossCasts = []warcraftlogs.BossCast{bossCast("Roar", start, start)}
		pulls = append(pulls, p)
	}
	got := LinesUpWith(pulls, "Big Cooldown", 2, 0)
	if got.Pulls != 6 || len(got.Cues) < 2 {
		t.Fatalf("got %+v, want two cues over six pulls", got)
	}
	for _, c := range got.Cues[:2] {
		if c.Within != 0 || c.After != sec(3) {
			t.Errorf("cue %+v, want three seconds after it in every pull", c)
		}
	}
	kinds := []Counted{got.Cues[0].Counted, got.Cues[1].Counted}
	slices.Sort(kinds)
	if !slices.Equal(kinds, []Counted{FromBossCast, FromStage}) {
		t.Errorf("the two tightest count from %v, want the boss cast and the stage", kinds)
	}
	for _, c := range got.Cues {
		if c.Counted == FromPull && c.Within < sec(30) {
			t.Errorf("counted from the pull within %v: the stage moves 45 seconds between pulls", c.Within)
		}
	}
}

// Side by side, the player casts three fillers in each use of the big
// cooldown where better players cast six, and spends more of the pull casting
// nothing. A pull whose pauses could not be measured is not taken to have
// none.
func TestSideBySideShowsWherePlayDiffers(t *testing.T) {
	inUses := func(p *Pull, uses []float64, n int) {
		for _, u := range uses {
			for k := range n {
				at := u + float64(k)*0.3 + 0.1
				p.Casts = append(p.Casts, warcraftlogs.Cast{Name: "Burst", Offset: sec(at), End: sec(at)})
			}
		}
	}
	var a, b []Pull
	for range 3 {
		p := sumPull(1, 10, 70)
		inUses(&p, []float64{10, 70}, 3)
		p.Pauses = []warcraftlogs.Pause{{Start: sec(100), End: sec(136)}, {Start: sec(300), End: sec(336), Reason: warcraftlogs.PauseDead}}
		a = append(a, p)
		k := sumPull(0, 10, 70)
		inUses(&k, []float64{10, 70}, 6)
		b = append(b, k)
	}
	unmeasured := sumPull(1, 10, 70)
	unmeasured.GCD.Modelled = false
	a = append(a, unmeasured)
	s := SideBySide(a, b, 0, facts())
	burst := slices.IndexFunc(s.InEachUse, func(r SpellRow) bool { return r.Spell == "Burst" })
	if burst < 0 || s.InEachUse[burst].A != 3 || s.InEachUse[burst].B != 6 {
		t.Errorf("in each use %+v, want Burst at 3 against 6", s.InEachUse)
	}
	if s.PullsMeasured.A != 3 || !about(s.CastingNothing.A, 10, 0.01) || s.CastingNothing.B != 0 {
		t.Errorf("casting nothing %+v over %+v pulls, want 10%% over 3 (time dead is not quiet, and the unmeasured pull is left out) against 0", s.CastingNothing, s.PullsMeasured)
	}
}

// The player stands still 30 seconds a pull where better players stand still
// 10, at 100 damage a second. What it costs is the 20 seconds beyond theirs.
func TestQuietCostsOnlyWhatBetterPlayersDoNotLose(t *testing.T) {
	var mine, theirs []Pull
	for range 3 {
		p := sumPull(1, 10)
		p.Pauses = []warcraftlogs.Pause{{Start: sec(100), End: sec(130)}, {Start: sec(200), End: sec(260), Reason: warcraftlogs.PauseDead}}
		mine = append(mine, p)
		k := sumPull(0, 10)
		k.Pauses = []warcraftlogs.Pause{{Start: sec(100), End: sec(110)}}
		theirs = append(theirs, k)
	}
	q := Quiet(mine, theirs, Part{})
	if !q.Enough {
		t.Fatal("three pulls a side are enough")
	}
	if q.Extra != sec(20) {
		t.Errorf("extra quiet time %v, want 20s a pull (time dead does not count)", q.Extra)
	}
	if !about(q.PerPull, 2000, 0.01) || !about(q.Percent, 100*2000/36000.0, 0.001) {
		t.Errorf("costs %.0f a pull, %.2f%%, want 2000 and %.2f%%", q.PerPull, q.Percent, 100*2000/36000.0)
	}
	if few := Quiet(mine[:2], theirs, Part{}); few.Enough || few.Percent != 0 {
		t.Errorf("got %+v from two pulls, want no number", few)
	}
}

// Quiet in a part of the pull counts only that part: a stretch the boss casts
// something for, counted once where two casts overlap.
func TestQuietCountsOnlyThePartAskedFor(t *testing.T) {
	storm := []warcraftlogs.BossCast{bossCast("Storm", 100, 101), bossCast("Storm", 110, 111)}
	var mine, theirs []Pull
	for range 3 {
		p := sumPull(1, 10)
		p.BossCasts = slices.Clone(storm)
		p.Pauses = []warcraftlogs.Pause{{Start: sec(105), End: sec(115)}, {Start: sec(200), End: sec(250)}}
		mine = append(mine, p)
		k := sumPull(0, 10)
		k.BossCasts = slices.Clone(storm)
		theirs = append(theirs, k)
	}
	if none := Quiet(mine, []Pull{sumPull(0, 10), sumPull(0, 10), sumPull(0, 10)}, Part{Ability: "Storm"}); none.Enough {
		t.Error("better players' kills had no storm, and still were compared with it")
	}
	q := Quiet(mine, theirs, Part{Ability: "Storm", Lasts: sec(20)})
	if q.Extra != sec(10) || !about(q.Share.A, 100*10/30.0, 0.01) {
		t.Errorf("got %v quiet, %.1f%% of the storm, want 10s of the 30 it lasted", q.Extra, q.Share.A)
	}
}

// phases are stages in this order, each until the next and the last until the
// end of a hand-written pull.
func phases(names []string, starts ...float64) []warcraftlogs.Phase {
	var out []warcraftlogs.Phase
	for i, at := range starts {
		end := sec(pullLength)
		if i+1 < len(starts) {
			end = sec(starts[i+1])
		}
		out = append(out, warcraftlogs.Phase{Name: names[i], Start: sec(at), End: end})
	}
	return out
}

// A boss stops taking damage for a while each pull, the way the memory game of
// a two-boss fight does. The player's raid reaches it at 2:30 and better
// players' at 1:40, so by the clock alone their 2:40 to 3:10 is full damage.
// Lined up from the start of the stage, the player's 30 quiet seconds in it
// fall where better players deal nothing, and cost nothing. That holds in the
// stage's first seconds too, where their damage graph still shows what they
// dealt before it. Ten quiet seconds
// in the next stage cost what better players deal there, in their own
// average: 100 a second against an average of 88, at the player's 100.
func TestQuietCostsWhatBetterPlayersDealThen(t *testing.T) {
	names := []string{"Burn: one", "Lull: two", "Burn: one"}
	var mine, theirs []Pull
	for range 3 {
		p := sumPull(1, 10)
		p.Stages = phases(names, 0, 150, 200)
		p.Pauses = []warcraftlogs.Pause{{Start: sec(150), End: sec(190)}, {Start: sec(250), End: sec(260)}}
		mine = append(mine, p)
		k := sumPull(0, 10)
		k.Stages = phases(names, 0, 100, 150)
		more(&k, 0, 108, 150, -100)
		theirs = append(theirs, k)
	}
	lull := Quiet(mine, theirs, Part{Stage: "Lull"})
	if !lull.Enough {
		t.Fatalf("got %+v, want a number: every pull reaches the stage", lull)
	}
	if lull.Extra != sec(40) || lull.Costing != 0 || lull.PerPull != 0 {
		t.Errorf("40s quiet where better players deal nothing cost %v of full damage, %.0f a pull: want 40s quiet costing nothing, the graph's first 8s of the stage included", lull.Costing, lull.PerPull)
	}
	burn := Quiet(mine, theirs, Part{Stage: "Burn"})
	weight := 100 / (100 * 318 / 360.0)
	if !burn.Enough || burn.Extra != sec(10) || !about(burn.PerPull, 10*weight*100, 1) {
		t.Errorf("got %v quiet, %.0f a pull, want 10s costing %.0f: 100 a second where better players average 88", burn.Extra, burn.PerPull, 10*weight*100)
	}
	whole := Quiet(mine, theirs, Part{})
	if !about(whole.PerPull, burn.PerPull, 1) {
		t.Errorf("the whole pull cost %.0f, want %.0f: the quiet time in the lull costs nothing there too", whole.PerPull, burn.PerPull)
	}
}

// With no stages, a boss cast lines pulls up. The player's raid sees the slam
// at 1:40 and better players' at 1:00, after which they deal nothing for 20
// seconds. The player's quiet 20 seconds after their slam cost nothing, though
// better players deal full damage at 1:40 by the clock.
func TestQuietLinesUpOnTheBossCastBefore(t *testing.T) {
	var mine, theirs []Pull
	for range 3 {
		p := sumPull(1, 10)
		p.BossCasts = []warcraftlogs.BossCast{bossCast("Slam", 100, 101)}
		p.Pauses = []warcraftlogs.Pause{{Start: sec(100), End: sec(120)}}
		mine = append(mine, p)
		k := sumPull(0, 10)
		k.BossCasts = []warcraftlogs.BossCast{bossCast("Slam", 60, 61)}
		more(&k, 0, 60, 80, -100)
		theirs = append(theirs, k)
	}
	q := Quiet(mine, theirs, Part{})
	if !q.Enough || q.Extra != sec(20) || q.PerPull != 0 {
		t.Errorf("got %v quiet costing %.0f a pull, want 20s costing nothing: lined up on the slam, not the clock", q.Extra, q.PerPull)
	}
}

// The player's raid comes back to the lull a second time, which better
// players' kills never do. Their quiet time there lines up with nothing, so
// it is left unpriced, and with more than a quarter of the quiet time
// unpriced there is no number at all.
func TestQuietSaysWhenTooFewBetterPlayersReachAStretch(t *testing.T) {
	var mine, theirs []Pull
	for range 3 {
		p := sumPull(1, 10)
		p.Stages = phases([]string{"Burn: one", "Lull: two", "Burn: one", "Lull: two"}, 0, 150, 200, 300)
		p.Pauses = []warcraftlogs.Pause{{Start: sec(160), End: sec(190)}, {Start: sec(305), End: sec(325)}}
		mine = append(mine, p)
		k := sumPull(0, 10)
		k.Stages = phases([]string{"Burn: one", "Lull: two", "Burn: one"}, 0, 100, 150)
		theirs = append(theirs, k)
	}
	if q := Quiet(mine, theirs, Part{Stage: "Lull"}); q.Enough || q.PerPull != 0 {
		t.Errorf("got %+v, want no number: 20 of the 50 quiet seconds are where no better player's kill went", q)
	}
	for i := range mine {
		mine[i].Pauses = []warcraftlogs.Pause{{Start: sec(160), End: sec(190)}, {Start: sec(305), End: sec(310)}}
	}
	q := Quiet(mine, theirs, Part{Stage: "Lull"})
	if !q.Enough || q.Unpriced != sec(5) || q.Extra != sec(30) {
		t.Errorf("got %+v, want a number with 5s unpriced and 30s priced: a tenth of the quiet time is too little to withhold it", q)
	}
}

// The first press sat ready from the pull; each later one from when the
// cooldown came back. The cooldown is measured when it is not given.
func TestWaitsCountFromWhenItWasReady(t *testing.T) {
	w, err := WaitsOf([]Pull{sumPull(1, 12, 72, 150)}, "Big Cooldown", 0)
	if err != nil {
		t.Fatalf("waits: %v", err)
	}
	if !w.Measured || w.Cooldown != sec(60) {
		t.Errorf("cooldown %v, measured %v: want 60s from the shortest gap", w.Cooldown, w.Measured)
	}
	want := []Wait{{0, sec(12), sec(12)}, {sec(72), sec(72), 0}, {sec(132), sec(150), sec(18)}}
	if got := w.Pulls[0].Uses; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if _, err := WaitsOf([]Pull{sumPull(1, 12)}, "Big Cooldown", 0); err != ErrNeverTwice {
		t.Errorf("got %v from one press, want ErrNeverTwice", err)
	}
}
