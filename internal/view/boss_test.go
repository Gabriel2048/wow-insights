package view

import (
	"strings"
	"testing"
	"time"

	"wowinsight/internal/boss"
)

func at(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// plannedJob has every kind of place: one by the boss's health, one in a later
// stage, and one nobody agrees on, which runs past the end of a typical kill.
func plannedJob() boss.Job {
	slam := &boss.Cue{Ability: "Slam", AbilityID: 77, After: at(3), Finishes: true}
	return boss.Job{
		Cooldown: "Combustion", Kills: 12, FromStage: true,
		Places: []boss.Place{
			{Spot: boss.Spot{Stage: "One", Visit: 1, Nth: 1}, Label: "One", First: true, Aim: at(12), Low: at(10), High: at(15), BelowHealth: 90, HealthAt: at(11), Cue: slam},
			{Spot: boss.Spot{Stage: "Two", Visit: 1, Nth: 1}, Label: "Two, 1st", From: at(100), Aim: at(20), Low: at(16), High: at(26), Wait: at(2), Target: "Slam", Cue: slam, Kills: 12, Potions: 11},
			{Spot: boss.Spot{Stage: "Two", Visit: 1, Nth: 2}, Label: "Two, 2nd", From: at(100), Aim: at(85), Low: at(80), High: at(120), Wait: at(3)},
		},
		Fight: boss.Fight{
			Length:  at(200),
			Stages:  []boss.Stage{{Name: "One", Start: 0, End: at(100)}, {Name: "Two", Start: at(100), End: at(200)}},
			Watched: []boss.Watched{{Ability: "Slam", AbilityID: 77, Casts: []boss.Moment{{Start: at(114), End: at(117)}}}},
		},
		With: boss.With{Lasts: at(14), Beside: []boss.Beside{
			{Name: "potion", Potion: true, Middle: at(-11), Side: "11 seconds before Combustion", Each: []time.Duration{at(-11), at(-14.9)}},
			{Name: "Meteor", Middle: at(-2), From: at(-4), To: at(6), Each: []time.Duration{at(-2), at(13)}},
		}},
	}
}

// The chart is a picture of the table: the same places, in order, each inside
// its own range, with the same time on it.
func TestTheChartSaysWhatTheTableSays(t *testing.T) {
	v := LayoutPlan(plannedJob(), 16)
	if len(v.Rows) != 3 || len(v.Chart.Aims) != 3 || len(v.Chart.Ranges.Bars) != 3 {
		t.Fatalf("%d rows, %d aims, %d ranges; want 3 of each", len(v.Rows), len(v.Chart.Aims), len(v.Chart.Ranges.Bars))
	}
	for i, aim := range v.Chart.Aims {
		r := v.Chart.Ranges.Bars[i]
		if aim.Percent < r.StartPercent || aim.Percent > r.StartPercent+r.WidthPercent {
			t.Errorf("%s: the aim at %.1f%% is outside its range, %.1f%% and %.1f%% wide", r.Name, aim.Percent, r.StartPercent, r.WidthPercent)
		}
		if i > 0 && aim.Percent <= v.Chart.Aims[i-1].Percent {
			t.Errorf("%s is drawn before the place it comes after", r.Name)
		}
		if aim.Vague == v.Rows[i].Agreed() {
			t.Errorf("%s: the chart and the table differ on whether better players agree", r.Name)
		}
	}
	for i, aim := range v.Chart.Aims {
		if want := i == 1; aim.Potion != want || v.Rows[i].TakesPotion() != want {
			t.Errorf("%s has the potion in the chart: %v, in the table: %v; want %v", v.Rows[i].Label, aim.Potion, v.Rows[i].TakesPotion(), want)
		}
	}
	if c := v.Chart; !c.Agreed || !c.Vague || !c.Potion {
		t.Errorf("the legend leaves out a mark that is drawn: agreed %v, vague %v, potion %v", c.Agreed, c.Vague, c.Potion)
	}
	if got := v.Chart.Aims[1].Label; got != v.Rows[1].When() {
		t.Errorf("the chart says %q and the table %q", got, v.Rows[1].When())
	}
	if got := v.Chart.Aims[0].Label; got != "under 90%" {
		t.Errorf("the first one says %q, want the health it waits for and no time", got)
	}
}

// The last use can be later than a typical kill ends. The axis grows for it.
func TestNothingIsDrawnOutsideTheChart(t *testing.T) {
	v := LayoutPlan(plannedJob(), 16)
	lanes := []Lane{v.Chart.Stages, v.Chart.Ranges, v.Chart.Watched[0].Casts}
	for _, r := range v.Beside.Rows {
		lanes = append(lanes, r.InTime)
		for _, d := range r.Each {
			if d.Percent < 0 || d.Percent > 100 {
				t.Errorf("a press of %s is drawn at %.1f%%", r.Name, d.Percent)
			}
		}
		if r.At < 0 || r.At > 100 {
			t.Errorf("the middle of %s is drawn at %.1f%%", r.Name, r.At)
		}
	}
	for _, l := range lanes {
		for _, b := range l.Bars {
			if b.StartPercent < 0 || b.StartPercent+b.WidthPercent > 100.001 {
				t.Errorf("%s %q is drawn from %.1f%%, %.1f%% wide", l.Class, b.Title, b.StartPercent, b.WidthPercent)
			}
		}
	}
}

// Wowhead shows Mythic numbers unless it is told the difficulty.
func TestEveryAbilityLinksToItsTextAtThePlayersDifficulty(t *testing.T) {
	v := LayoutPlan(plannedJob(), 15)
	for what, link := range map[string]Linked{"the table": v.Rows[1].Watch, "the chart": v.Chart.Watched[0].Ability} {
		if link.Name != "Slam" || !strings.HasSuffix(link.Href, "spell=77?dd=15") {
			t.Errorf("%s links %q to %q, want Slam at heroic", what, link.Name, link.Href)
		}
	}
	if w := v.Rows[1].Watch; w.Before+w.Name+w.After != "3 seconds after Slam finishes" {
		t.Errorf("the sentence became %q", w.Before+w.Name+w.After)
	}
	if w := v.Rows[0].Watch; w.Href != "" {
		t.Errorf("the first one says to watch the health bar and links to %q", w.Href)
	}
}

// An enemy can share its name with what it casts, and only the cast has a text
// to show.
func TestAnEnemyNamedLikeAnAbilityIsNotLinked(t *testing.T) {
	job := plannedJob()
	job.Places[0].BelowHealth = 0
	job.Notes = []boss.Line{{Head: "Hold it for Slam.", Text: "They hardly hit Slam while they wait."}, {Head: "The first one.", Text: "Press it at 0:12, 3 seconds after Slam finishes."}}
	v := LayoutPlan(job, 16)
	if got := v.Notes[0].Text; got.Href != "" {
		t.Errorf("linked the enemy in %q", job.Notes[0].Text)
	}
	if got := v.Notes[1].Text; got.Name != "Slam" || got.After != " finishes." {
		t.Errorf("did not link the cast in %q: %+v", job.Notes[1].Text, got)
	}
}

func TestAJobWithoutAPlanHasNoPictures(t *testing.T) {
	v := LayoutPlan(boss.Job{Rule: boss.Line{Head: "There's no plan yet."}}, 16)
	if v.Chart != nil || v.Beside != nil || len(v.Rows) != 0 {
		t.Errorf("drew %+v from no plan", v)
	}
}
