package view

import (
	"fmt"
	"strings"
	"time"

	"wowinsight/internal/boss"
)

const (
	// besideLead is the room drawn before the press in the picture of what goes
	// with the cooldown, and besideMost how far it may grow to fit a potion
	// drunk early.
	besideLead, besideMost = 8 * time.Second, 15 * time.Second
	// besideMargin is the room left beyond the earliest thing it has to show.
	besideMargin = 2 * time.Second
	// besideStep is the distance between two times on that picture's axis.
	besideStep = 4 * time.Second
	// scatterRows is how many rows single presses are spread over, so that
	// those at the same moment can be told apart.
	scatterRows = 5
)

// BossPlan is the plan for one job on a boss with a position for everything
// drawn. The job is embedded: facts come from it, geometry from here.
type BossPlan struct {
	boss.Job
	// Notes shadow the job's, with their boss abilities linked.
	Notes []Note
	Rows  []PlanRow
	// Chart is nil for a job with no plan yet, and Beside for one whose spec has
	// nothing that goes with the cooldown.
	Chart  *PlanChart
	Beside *BesideChart
}

// Note is a claim and its explanation.
type Note struct {
	Head string
	Text Linked
}

// Linked is a sentence with at most one boss ability in it, as a link whose
// tooltip says what the ability does. Href is empty when there is none, and
// then Before is the whole sentence.
type Linked struct{ Before, Name, Href, After string }

// PlanRow is one use of the cooldown in the table.
type PlanRow struct {
	boss.Place
	Watch Linked
}

// PlanChart is the plan drawn against a typical kill.
type PlanChart struct {
	Minutes []Mark
	Stages  Lane
	// Watched is one lane per boss ability, with the ability's link.
	Watched []WatchedLane
	// Ranges hold 8 in 10 better players, and Aims are what to aim for.
	Ranges Lane
	Aims   []Mark
	// Agreed, Vague and Potion say which kinds of mark are among the aims, so
	// that the legend explains those and no others.
	Agreed, Vague, Potion bool
}

// WatchedLane is when the boss casts one ability.
type WatchedLane struct {
	Ability Linked
	Casts   Lane
}

// Mark is one labelled moment on an axis.
type Mark struct {
	Percent float64
	Label   string
	// Vague marks a place better players don't agree on: the label stands in
	// the middle of their range and there is nothing to aim for.
	Vague bool
	// Potion marks a use the potion goes with.
	Potion bool
}

// BesideChart is the seconds around one press of the cooldown.
type BesideChart struct {
	// Running is the cooldown from the press to its end.
	Running Bar
	Seconds []Mark
	Rows    []BesideRow
}

// BesideRow is where one thing goes.
type BesideRow struct {
	boss.Beside
	// InTime is empty for what has no window.
	InTime Lane
	Each   []Dot
	At     float64
}

// Dot is one press by one player.
type Dot struct {
	Percent float64
	Row     int
}

// axis is a stretch of time drawn from edge to edge.
type axis struct{ from, total time.Duration }

func (a axis) percent(at time.Duration) float64 {
	return 100 * float64(at-a.from) / float64(a.total)
}

func (a axis) bar(start, end time.Duration, name, title string) Bar {
	return Bar{Start: start, End: end, Name: name, Title: title, StartPercent: a.percent(start), WidthPercent: 100 * float64(end-start) / float64(a.total)}
}

// LayoutPlan positions a job's plan. wowheadDifficulty is the one the player is
// about to play, which is not always the one the plan was made from.
func LayoutPlan(job boss.Job, wowheadDifficulty int) *BossPlan {
	v := &BossPlan{Job: job}
	for _, n := range job.Notes {
		var cue *boss.Cue
		// Only the note about the first use names an ability, its cue.
		if len(job.Places) > 0 {
			cue = job.Places[0].Cue
		}
		v.Notes = append(v.Notes, Note{n.Head, link(n.Text, cue, wowheadDifficulty)})
	}
	for _, p := range job.Places {
		v.Rows = append(v.Rows, PlanRow{Place: p, Watch: link(p.Watch(), p.Cue, wowheadDifficulty)})
	}
	if job.Ready() {
		v.Chart = planChart(job, wowheadDifficulty)
		v.Beside = besideChart(job)
	}
	return v
}

// link finds a cue in a sentence that describes it and links its ability. The
// whole cue is looked for and not only the name, which can also be an enemy's.
func link(sentence string, cue *boss.Cue, wowheadDifficulty int) Linked {
	if cue == nil {
		return Linked{Before: sentence}
	}
	// The sentence may begin with the cue, and then in a capital.
	_, phrase, _ := strings.Cut(cue.String(), " ")
	at := strings.Index(sentence, phrase)
	if at < 0 {
		return Linked{Before: sentence}
	}
	at += strings.Index(phrase, cue.Ability)
	return Linked{
		Before: sentence[:at], Name: cue.Ability, After: sentence[at+len(cue.Ability):],
		Href: spellHref(cue.AbilityID, wowheadDifficulty),
	}
}

func planChart(job boss.Job, wowheadDifficulty int) *PlanChart {
	a := axis{total: job.Fight.Length}
	for _, p := range job.Places {
		// The last use can be later than a typical kill ends.
		a.total = max(a.total, p.From+p.High)
	}
	c := &PlanChart{Stages: Lane{Class: "stage", Labelled: true}, Ranges: Lane{Class: "range"}}
	for at := time.Duration(0); at <= a.total; at += time.Minute {
		c.Minutes = append(c.Minutes, Mark{Percent: a.percent(at), Label: clock(at)})
	}
	for _, s := range job.Fight.Stages {
		b := a.bar(s.Start, s.End, s.Name, fmt.Sprintf("%s — usually from %s", s.Name, clock(s.Start)))
		if s.IsIntermission {
			b.Class = "intermission"
		}
		c.Stages.Bars = append(c.Stages.Bars, b)
	}
	for _, w := range job.Fight.Watched {
		lane := WatchedLane{Ability: Linked{Name: w.Ability, Href: spellHref(w.AbilityID, wowheadDifficulty)}, Casts: Lane{Class: "bosscast"}}
		for _, m := range w.Casts {
			lane.Casts.Bars = append(lane.Casts.Bars, a.bar(m.Start, min(m.End, a.total), w.Ability, fmt.Sprintf("%s, usually at %s", w.Ability, clock(m.Start))))
		}
		c.Watched = append(c.Watched, lane)
	}
	for _, p := range job.Places {
		low, high := p.From+p.Low, p.From+p.High
		b := a.bar(low, high, p.Label, fmt.Sprintf("%s: 8 in 10 press it from %s", p.Label, p.Between()))
		m := Mark{Percent: a.percent(p.From + p.Aim), Label: p.When()}
		switch {
		case p.BelowHealth > 0:
			m.Label = fmt.Sprintf("under %.0f%%", p.BelowHealth)
		case !p.Agreed():
			m = Mark{Percent: a.percent(low + (high-low)/2), Label: "don't agree", Vague: true}
			b.Class = "vague"
		}
		c.Agreed, c.Vague = c.Agreed || !m.Vague, c.Vague || m.Vague
		if p.TakesPotion() {
			m.Potion, c.Potion = true, true
		}
		c.Ranges.Bars, c.Aims = append(c.Ranges.Bars, b), append(c.Aims, m)
	}
	return c
}

func besideChart(job boss.Job) *BesideChart {
	with := job.With
	if len(with.Beside) == 0 {
		return nil
	}
	lead := besideLead
	for _, b := range with.Beside {
		lead = max(lead, -b.Middle+besideMargin, -b.From+besideMargin)
	}
	lead = min(lead, besideMost)
	a := axis{from: -lead, total: lead + with.Lasts}
	c := &BesideChart{Running: a.bar(0, with.Lasts, job.Cooldown, fmt.Sprintf("%s runs for %s", job.Cooldown, short(with.Lasts)))}
	for at := -(lead / besideStep) * besideStep; at < with.Lasts; at += besideStep {
		label := "press it"
		switch n := int(at.Abs().Seconds()); {
		case at < 0:
			label = fmt.Sprintf("%ds before", n)
		case at > 0:
			label = fmt.Sprintf("%ds in", n)
		}
		c.Seconds = append(c.Seconds, Mark{Percent: a.percent(at), Label: label})
	}
	for _, b := range with.Beside {
		row := BesideRow{Beside: b, At: a.percent(max(b.Middle, -lead)), InTime: Lane{Class: "intime"}}
		if b.To > b.From {
			row.InTime.Bars = []Bar{a.bar(b.From, b.To, "", b.Name+" is in time here")}
		}
		for i, at := range b.Each {
			if at >= -lead && at <= with.Lasts {
				row.Each = append(row.Each, Dot{Percent: a.percent(at), Row: i % scatterRows})
			}
		}
		c.Rows = append(c.Rows, row)
	}
	return c
}
