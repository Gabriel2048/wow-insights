package boss

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
)

const (
	bigCooldown = 1
	filler      = 2
)

func facts() knowledge.Coaching {
	return knowledge.Coaching{
		Cooldown:    knowledge.CoachedCooldown{Ability: knowledge.Ability{ID: bigCooldown, Name: "Big Cooldown"}, Lasts: 14 * time.Second},
		First:       knowledge.FirstUse{BelowHealth: 90, Why: "Above that it adds little."},
		ShowsTarget: []knowledge.Ability{{ID: filler, Name: "Filler"}},
	}
}

func sec(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// kill is a six-minute kill with the cooldown pressed at these seconds, the
// boss hit every other second, and steady damage.
func kill(uses ...float64) warcraftlogs.Kill {
	var k warcraftlogs.Kill
	k.Killed, k.Duration, k.GCD.Modelled = true, sec(360), true
	for _, at := range uses {
		k.Casts = append(k.Casts, warcraftlogs.Cast{AbilityID: bigCooldown, Offset: sec(at), End: sec(at)})
	}
	for s := 0.0; s < 360; s += 2 {
		k.Casts = append(k.Casts, warcraftlogs.Cast{AbilityID: filler, Offset: sec(s), End: sec(s), Target: "Boss", TargetIsBoss: true})
	}
	k.Damage = []warcraftlogs.TargetDamage{
		{Target: "Boss", IsBoss: true, DPS: flat(100)},
		{Target: "Add", DPS: flat(0)},
	}
	return k
}

func flat(dps float64) *warcraftlogs.DPSGraph {
	g := &warcraftlogs.DPSGraph{Interval: time.Second}
	for s := range 360 {
		g.Points = append(g.Points, warcraftlogs.DPSPoint{Offset: sec(float64(s)), DPS: dps})
	}
	return g
}

// damage sets what a kill does to one target, 0 for the boss and 1 for the
// adds, over a stretch.
func damage(k *warcraftlogs.Kill, target int, from, to, dps float64) {
	for s := int(from); s < int(to); s++ {
		k.Damage[target].DPS.Points[s].DPS = dps
	}
}

// aim turns every filler cast in a stretch on somebody else.
func aim(k *warcraftlogs.Kill, from, to float64, target string, isBoss bool) {
	for i, c := range k.Casts {
		if c.AbilityID == filler && c.End >= sec(from) && c.End < sec(to) {
			k.Casts[i].Target, k.Casts[i].TargetIsBoss = target, isBoss
		}
	}
}

func bossCast(name string, from, to float64) warcraftlogs.BossCast {
	return warcraftlogs.BossCast{Name: name, AbilityID: 900 + len(name), Offset: sec(from), End: sec(to), Count: 1}
}

func stages(starts map[string]float64) []warcraftlogs.Phase {
	var out []warcraftlogs.Phase
	for name, at := range starts {
		out = append(out, warcraftlogs.Phase{Name: name, Start: sec(at)})
	}
	slices.SortFunc(out, func(a, b warcraftlogs.Phase) int { return int(a.Start - b.Start) })
	return out
}

// tenKills makes ten kills, each told which it is.
func tenKills(make func(i int) warcraftlogs.Kill) []warcraftlogs.Kill {
	var out []warcraftlogs.Kill
	for i := range 10 {
		out = append(out, make(i))
	}
	return out
}

// onlyJob is the plan of kills that all had the same job.
func onlyJob(t *testing.T, kills []warcraftlogs.Kill) Job {
	t.Helper()
	plan := BuildPlan(kills, facts())
	if len(plan.Jobs) != 1 {
		t.Fatalf("got %d jobs, want 1: these players all start on the same boss", len(plan.Jobs))
	}
	return plan.Jobs[0]
}

func places(t *testing.T, kills []warcraftlogs.Kill, want int) []Place {
	t.Helper()
	got := onlyJob(t, kills).Places
	if len(got) != want {
		t.Fatalf("got %d places in the plan, want %d: %+v", len(got), want, got)
	}
	return got
}

// Where a stage ends with the boss's health, a faster raid is in the next one
// sooner, and the same press is at a different time in every kill.
func TestItCountsFromTheStageWhenRaidsReachItAtDifferentTimes(t *testing.T) {
	job := onlyJob(t, tenKills(func(i int) warcraftlogs.Kill {
		two := 100 + 8*float64(i)
		k := kill(10, two+10)
		k.Stages = stages(map[string]float64{"Opening: The Gate": 0, "Second": two})
		return k
	}))
	if !job.FromStage {
		t.Fatal("the plan counts from the pull, where these players are up to 72 seconds apart and 10 seconds into the stage every time")
	}
	if len(job.Places) != 2 {
		t.Fatalf("got %d places, want 2", len(job.Places))
	}
	if p := job.Places[1]; p.Aim != sec(10) || p.Label != "Second" || p.When() != "0:10 in" {
		t.Errorf("second place is %q at %v (%q), want Second at 10s, counted from its start", p.Label, p.Aim, p.When())
	}
	if !strings.Contains(job.Counted, "start of each stage") {
		t.Errorf("the plan does not say it counts from the stage: %q", job.Counted)
	}
}

// The pull is one clock a player can follow through a whole fight, so a stage
// has to be worth it. Here the stages start at the same time in every kill.
func TestItCountsFromThePullWhenStagesAreNoTighter(t *testing.T) {
	job := onlyJob(t, tenKills(func(i int) warcraftlogs.Kill {
		k := kill(10+float64(i), 110+float64(i))
		k.Stages = stages(map[string]float64{"Opening": 0, "Second": 100})
		return k
	}))
	if job.FromStage {
		t.Error("the plan counts from the stage, which is no tighter than the pull here")
	}
	if got := job.Places[1].Label; got != "2nd" {
		t.Errorf("label %q, want 2nd", got)
	}
}

// Some fights come back to a stage. Its first time and its second are
// different moments and must not share a name.
func TestAStageTheFightComesBackToIsNamedApart(t *testing.T) {
	got := places(t, tenKills(func(i int) warcraftlogs.Kill {
		d := 8 * float64(i)
		k := kill(10, 110+d, 210+2*d)
		k.Stages = []warcraftlogs.Phase{{Name: "Ground", Start: 0}, {Name: "Air", Start: sec(100 + d)}, {Name: "Ground", Start: sec(200 + 2*d)}}
		return k
	}), 3)
	if got[0].Label != "Ground" || got[2].Label != "Ground (2nd time)" {
		t.Errorf("labels %q and %q, want Ground and Ground (2nd time)", got[0].Label, got[2].Label)
	}
}

// One kill in ten may be odd without moving the range, and a use only a few
// long kills reach is not part of the plan.
func TestAPlaceHasTheMiddleAimAndTheRangeOfEightInTen(t *testing.T) {
	got := places(t, tenKills(func(i int) warcraftlogs.Kill {
		second := 80 + float64(i)
		switch i {
		case 0:
			second = 70
		case 9:
			second = 118
		}
		if i < 5 {
			return kill(10, second, 200)
		}
		return kill(10, second)
	}), 2)
	p := got[1]
	if p.Aim != sec(84.5) || p.Low != sec(81) || p.High != sec(88) {
		t.Errorf("aim %v, range %v to %v; want 1m24.5s, 1m21s to 1m28s with the earliest and the latest left out", p.Aim, p.Low, p.High)
	}
	if p.Kills != 10 {
		t.Errorf("%d kills press here, want 10", p.Kills)
	}
}

func TestItSaysSoWhereBetterPlayersDoNotAgree(t *testing.T) {
	p := places(t, tenKills(func(i int) warcraftlogs.Kill {
		at := 80 + 4*float64(i)
		k := kill(10, at)
		k.BossCasts = []warcraftlogs.BossCast{bossCast("Slam", at-3, at-3)}
		return k
	}), 2)[1]
	if p.Agreed() || p.When() != "Better players don't agree here" {
		t.Errorf("says %q for presses 28 seconds apart, want that they don't agree", p.When())
	}
	if p.Held() {
		t.Error("a place nobody agrees on is called a hold")
	}
	if p.Cue != nil {
		t.Errorf("offers the cue %q where there is no advice to give", p.Cue)
	}
}

// On most bosses nobody ever holds it, and the few seconds it sits ready are
// reaction time.
func TestPressingItAsSoonAsItIsBackIsNotAHold(t *testing.T) {
	job := onlyJob(t, tenKills(func(i int) warcraftlogs.Kill { return kill(10, 70, 137) }))
	want := Line{"As soon as it's back.", "Better players press it within 7 seconds of it coming back, all fight long."}
	if job.Rule != want {
		t.Errorf("rule %q, want %q", job.Rule, want)
	}
	if got := job.Places[2].Wait; got != sec(7) {
		t.Errorf("it waits %v, want 7s: the press at 2:17 minus the one at 1:10 and a cooldown of a minute", got)
	}
}

func TestTheHeldOnesAreNamed(t *testing.T) {
	job := onlyJob(t, tenKills(func(i int) warcraftlogs.Kill { return kill(10, 70, 148, 219) }))
	want := Line{"As soon as it's back, with 2 exceptions.", "Better players hold the 3rd one for 18 seconds and the 4th one for 11 seconds."}
	if job.Rule != want {
		t.Errorf("rule %q, want %q", job.Rule, want)
	}
}

// One quick press in one kill is all that shows how long the cooldown is on a
// boss where everybody holds it every time, as on a fight with regular adds.
func TestAFightWhereItIsAlwaysHeld(t *testing.T) {
	job := onlyJob(t, tenKills(func(i int) warcraftlogs.Kill {
		if i == 0 {
			return kill(24, 87.7, 192)
		}
		return kill(24, 108, 192)
	}))
	want := Line{"Hold it, every time.", "Better players let it sit ready for 24 seconds."}
	if job.Rule != want {
		t.Errorf("rule %q, want %q", job.Rule, want)
	}
}

// Every one is held, but not alike. That is not "as soon as it's back" with
// nothing but exceptions.
func TestHeldEveryTimeForDifferentLengths(t *testing.T) {
	kills := tenKills(func(i int) warcraftlogs.Kill {
		if i == 0 {
			return kill(10, 70, 180)
		}
		return kill(10, 80, 170)
	})
	want := Line{"Hold it, every time.", "Better players hold the 2nd one for 10 seconds and the 3rd one for 30 seconds."}
	if got := onlyJob(t, kills).Rule; got != want {
		t.Errorf("rule %q, want %q", got, want)
	}
}

// Counted from the stage, raids move at different speeds, so the wait is the
// middle of each kill's own and not the distance between two middles.
func TestTheWaitInAStageIsEachKillsOwn(t *testing.T) {
	last := places(t, tenKills(func(i int) warcraftlogs.Kill {
		two := 120 + 8*float64(i)
		k := kill(10, two-50, two+25)
		k.Stages = stages(map[string]float64{"Opening": 0, "Second": two})
		return k
	}), 3)[2]
	if last.Wait != sec(15) || !last.Held() {
		t.Errorf("waits %v, want 15s in every kill, whenever its stage began", last.Wait)
	}
}

// The press comes as the boss's four second cast finishes, when the adds walk
// out. The start of that cast, and what the boss casts all the time, are worse
// things to watch.
func TestTheCueCanBeTheEndOfACast(t *testing.T) {
	p := places(t, tenKills(func(i int) warcraftlogs.Kill {
		at := 80 + float64(i)/2
		k := kill(10, at)
		k.BossCasts = []warcraftlogs.BossCast{bossCast("Drink", at-4-float64(i%3), at)}
		for s := 0.0; s < 300; s += 10 {
			k.BossCasts = append(k.BossCasts, bossCast("Swipe", s, s))
		}
		return k
	}), 2)[1]
	if p.Cue == nil {
		t.Fatal("found no cue, though a cast finishes on every press")
	}
	if p.Cue.Ability != "Drink" || !p.Cue.Finishes || p.Watch() != "As Drink finishes" {
		t.Errorf("cue %q, want %q", p.Watch(), "As Drink finishes")
	}
}

func TestNoCueWhenNothingComesBeforeMostPresses(t *testing.T) {
	p := places(t, tenKills(func(i int) warcraftlogs.Kill {
		k := kill(10, 80)
		if i < 7 {
			k.BossCasts = []warcraftlogs.BossCast{bossCast("Slam", 75, 75)}
		}
		return k
	}), 2)[1]
	if p.Cue != nil || p.Watch() != "No clear cue" {
		t.Errorf("cue %q from a cast seen before 7 presses of 10", p.Watch())
	}
}

func TestTheTargetIsNamedOnlyWhenMostHitIt(t *testing.T) {
	split := func(others int) Place {
		return places(t, tenKills(func(i int) warcraftlogs.Kill {
			k := kill(10, 70)
			if i < others {
				aim(&k, 70, 84, "Add", false)
			}
			return k
		}), 2)[1]
	}
	if got := split(3).Hit(); got != "Boss" {
		t.Errorf("says %q when 7 of 10 hit the boss", got)
	}
	if got := split(5).Hit(); got != "Either" {
		t.Errorf("says %q when half hit the add, want Either", got)
	}
}

// heldKills hold the second use for 18 seconds: ready at 1:10, pressed at 1:28.
// One quick pull shows the cooldown is a minute.
func heldKills(change func(k *warcraftlogs.Kill)) []warcraftlogs.Kill {
	return tenKills(func(i int) warcraftlogs.Kill {
		k := kill(10, 88, 148)
		change(&k)
		return k
	})
}

// The reason is what every other tool leaves out, so a wrong one is worse than
// none.
func TestWhyItIsHeld(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(k *warcraftlogs.Kill)
		want   Because
		says   string
	}{
		{"the adds come out", func(k *warcraftlogs.Kill) { damage(k, 1, 86, 110, 300) }, Adds, "for the adds"},
		{"there are always adds", func(k *warcraftlogs.Kill) { damage(k, 1, 0, 360, 300) }, Unknown, "We don't know why"},
		{"nothing to hit", func(k *warcraftlogs.Kill) {
			k.Pauses = []warcraftlogs.Pause{{Start: sec(72), End: sec(80), Duration: sec(8)}}
		}, NothingToHit, "something to hit"},
		{"pauses could not be measured", func(k *warcraftlogs.Kill) {
			k.GCD.Modelled = false
			k.Pauses = []warcraftlogs.Pause{{Start: sec(72), End: sec(80), Duration: sec(8)}}
		}, Unknown, "We don't know why"},
		{"a stage starts", func(k *warcraftlogs.Kill) {
			k.Stages = stages(map[string]float64{"Opening": 0, "Second": 85})
		}, NewStage, "Second starts while they wait"},
		{"a stage that had already started", func(k *warcraftlogs.Kill) {
			k.Stages = stages(map[string]float64{"Opening": 0, "Second": 60})
		}, Unknown, "We don't know why"},
		{"a target appears", func(k *warcraftlogs.Kill) { aim(k, 88, 102, "Big Add", false) }, NewTarget, "for Big Add"},
		{"the boss dives under and its adds stay", func(k *warcraftlogs.Kill) { aim(k, 79, 87, "Add", false) }, TargetAway, "until you can hit Boss again"},
		{"a glance at an add", func(k *warcraftlogs.Kill) { aim(k, 85, 86, "Add", false) }, Unknown, "We don't know why"},
		{"nothing happens", func(k *warcraftlogs.Kill) {}, Unknown, "We don't know why"},
	} {
		t.Run(c.name, func(t *testing.T) {
			job := onlyJob(t, heldKills(c.change))
			i := slices.IndexFunc(job.Places, Place.Held)
			if i < 0 {
				t.Fatalf("nothing is held in %+v", job.Places)
			}
			if got := job.Places[i].Why.Because; got != c.want {
				t.Errorf("reason %d, want %d", got, c.want)
			}
			if !slices.ContainsFunc(job.Notes, func(l Line) bool { return strings.Contains(l.Head, c.says) }) {
				t.Errorf("no note says %q: %q", c.says, job.Notes)
			}
		})
	}
}

// Warcraft Logs smooths its damage graph, so a burst shows up seconds before
// it happened. Those seconds must not make the adds look old.
func TestTheSmoothedGraphDoesNotHideTheAdds(t *testing.T) {
	job := onlyJob(t, heldKills(func(k *warcraftlogs.Kill) { damage(k, 1, 83, 110, 900) }))
	if got := job.Places[1].Why.Because; got != Adds {
		t.Errorf("reason %d, want the adds, whose damage the graph smears to 5 seconds before the press", got)
	}
}

// A boss that takes more damage for a while makes one use worth far more than
// the rest. The first is never compared with: Bloodlust and the potion are in
// it.
func TestAUseThatCountsMoreThanTheOthers(t *testing.T) {
	job := onlyJob(t, tenKills(func(i int) warcraftlogs.Kill {
		k := kill(10, 70, 130, 190)
		damage(&k, 0, 10, 24, 1000)
		damage(&k, 0, 130, 144, 300)
		return k
	}))
	for i, p := range job.Places {
		if want := i == 2; p.CountsMore() != want {
			t.Errorf("the %s one counts more: %v, want %v (worth %.1f)", p.Label, p.CountsMore(), want, p.Worth)
		}
	}
	if !slices.ContainsFunc(job.Notes, func(l Line) bool { return l.Head == "The 3rd one counts more than the others." }) {
		t.Errorf("no note says the 3rd one counts more: %q", job.Notes)
	}
}

// firstKills press the first one at a moment, with the boss under 90% at
// another and a boss cast at a third.
func firstKills(press, drop, cast func(i float64) float64) []warcraftlogs.Kill {
	return tenKills(func(i int) warcraftlogs.Kill {
		n := float64(i)
		k := kill(press(n), press(n)+60)
		k.Health = []warcraftlogs.HealthPoint{{Offset: sec(1), Target: "Boss", Percent: 99}, {Offset: sec(drop(n)), Target: "Boss", Percent: 89}}
		k.BossCasts = []warcraftlogs.BossCast{bossCast("Slam", cast(n), cast(n))}
		return k
	})
}

// A slower raid gets the boss under 90% later, so a time would call a correct
// opener late. It did, in 50 of one player's 54 pulls.
func TestTheFirstOneGoesByTheBosssHealth(t *testing.T) {
	p := places(t, firstKills(
		func(i float64) float64 { return 11 + i },
		func(i float64) float64 { return 10 + i },
		func(i float64) float64 { return 5 }), 2)[0]
	if p.When() != "Boss under 90% health" {
		t.Errorf("says %q, want the boss's health", p.When())
	}
	if p.HealthAt != sec(14.5) {
		t.Errorf("better players' raids got there at %v, want the middle one, 14.5s", p.HealthAt)
	}
}

// On a boss that loses health slowly, better players press long before it is
// under 90%, all at the same moment. Waiting for the health there would cost a
// player most of a minute.
func TestTheFirstOneGoesByWhatBetterPlayersGoBy(t *testing.T) {
	job := onlyJob(t, firstKills(
		func(i float64) float64 { return 11 + i/4 },
		func(i float64) float64 { return 45 + 3*i },
		func(i float64) float64 { return 9 + i/4 }))
	p := job.Places[0]
	if p.BelowHealth != 0 || p.When() != "0:12" {
		t.Errorf("says %q, want 0:12", p.When())
	}
	want := Line{"The first one doesn't go by 90% health here.", "Better players press it at 0:12, 2 seconds after Slam starts."}
	if !slices.Contains(job.Notes, want) {
		t.Errorf("notes %q, want %q", job.Notes, want)
	}
}

// On heroic Ula'tek better players pressed at 0:03 to 0:13 and the boss was
// under 90% at 0:33. Their times were too far apart for the clock to be twice
// as tight, and the plan said to wait for the health nobody had waited for.
func TestNobodyIsToldToWaitForAHealthBetterPlayersDoNotWaitFor(t *testing.T) {
	first := func(away float64) Place {
		return places(t, firstKills(
			func(i float64) float64 { return 20 + i },
			func(i float64) float64 { return 20 + i - away },
			func(i float64) float64 { return 1 }), 2)[0]
	}
	for _, away := range []float64{-27, 12} {
		if p := first(away); p.BelowHealth != 0 || p.When() != "0:25" {
			t.Errorf("pressed %v seconds from the health, the plan says %q, want when they press", away, p.When())
		}
	}
	// A few seconds off is still waiting for it.
	for _, away := range []float64{-5, 8} {
		if p := first(away); p.BelowHealth == 0 {
			t.Errorf("pressed %v seconds from the health, the plan says %q, want the health", away, p.When())
		}
	}
}

// Which of two bosses a player is given decides their timing, so each job is
// its own plan. One player who starts elsewhere is not a job.
func TestEachJobHasItsOwnPlan(t *testing.T) {
	var kills []warcraftlogs.Kill
	for i := range 21 {
		k := kill(10, 70)
		switch {
		case i < 8:
			k = kill(10, 85)
			aim(&k, 0, 360, "Other Boss", true)
		case i == 20:
			aim(&k, 0, 360, "Third Boss", true)
		}
		kills = append(kills, k)
	}
	plan := BuildPlan(kills, facts())
	if len(plan.Jobs) != 2 {
		t.Fatalf("got %d jobs, want 2", len(plan.Jobs))
	}
	for i, want := range []struct {
		start string
		kills int
		aim   time.Duration
	}{{"Boss", 12, sec(70)}, {"Other Boss", 8, sec(85)}} {
		job := plan.Jobs[i]
		if job.Start != want.start || job.Kills != want.kills {
			t.Errorf("job %d is %q from %d kills, want %q from %d", i, job.Start, job.Kills, want.start, want.kills)
		}
		if len(job.Places) != 2 || job.Places[1].Aim != want.aim {
			t.Errorf("%s: places %+v, want the 2nd at %v", want.start, job.Places, want.aim)
		}
	}
}

// Hitting adds first is not another job: both do it on the same boss.
func TestStartingOnAddsIsNotAnotherJob(t *testing.T) {
	onlyJob(t, tenKills(func(i int) warcraftlogs.Kill {
		k := kill(10, 70)
		if i < 5 {
			aim(&k, 0, 360, "Add", false)
		}
		return k
	}))
}

func TestNoPlanFromFewerThanEightKills(t *testing.T) {
	kills := tenKills(func(int) warcraftlogs.Kill { return kill(10, 70) })
	if !onlyJob(t, kills[:8]).Ready() {
		t.Error("no plan from 8 kills, which is enough")
	}
	for _, n := range []int{0, 1, 7} {
		job := onlyJob(t, kills[:n])
		if job.Ready() || job.Rule.Head != "There's no plan yet." {
			t.Errorf("%d kills give %q", n, job.Rule)
		}
	}
}

func TestASpecWithoutFactsHasNoPlan(t *testing.T) {
	plan := BuildPlan(tenKills(func(int) warcraftlogs.Kill { return kill(10, 70) }), knowledge.Coaching{})
	if len(plan.Jobs) != 1 || plan.Jobs[0].Ready() || plan.Jobs[0].Rule != noFacts {
		t.Errorf("got %+v, want one job that says there is no plan", plan)
	}
}

// A kill can come without damage, boss casts, health or any cast at a boss. It
// still says when the cooldown was pressed.
func TestAKillWithMissingPartsStillCounts(t *testing.T) {
	got := places(t, tenKills(func(int) warcraftlogs.Kill {
		k := kill(10, 70, 150)
		k.Damage, k.Casts = nil, k.Casts[:3]
		return k
	}), 3)
	if got[2].Wait != sec(20) || got[2].Why.Because != Unknown {
		t.Errorf("waits %v because %d, want 20s and no reason", got[2].Wait, got[2].Why.Because)
	}
}

// **Nothing here is written for one boss.** The next raid has to work the day
// it opens, so a name from this one in the code means a rule that will not.
func TestTheCodeNamesNoBoss(t *testing.T) {
	t.Parallel()
	raid := []string{
		"Nek'zali", "Sentinels", "Vashnik", "Explorers", "Gebbo", "Epu", "Sszorak", "Twin Fangs", "Vexhul", "Ithraz",
		"Coiled Altar", "Zul'jan", "Malacrass", "Ula'tek", "Nymrissa", "Kith'ix",
		"Stage One", "Stage Two", "Stage Three", "Intermission", "Howling Maelstrom",
		"Imbibe", "Submerge", "Sanguine Storm", "Caustic Deluge", "Stir the Depths", "Toxic Deluge", "Venomfang",
		"Gloombomb", "Ghastly Regeneration", "Call of the Serpent", "Dripping Fangs", "Coiling Ichor",
	}
	quoted := make([]string, len(raid))
	for i, name := range raid {
		quoted[i] = regexp.QuoteMeta(name)
	}
	names := regexp.MustCompile(`(?i)\b(` + strings.Join(quoted, "|") + `)\b`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		code, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		read++
		for _, found := range names.FindAllString(string(code), -1) {
			t.Errorf("%s names %q, so something in it is about one boss", file, found)
		}
	}
	if read == 0 {
		t.Fatal("found no code to search")
	}
}
