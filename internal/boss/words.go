package boss

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
)

// The sentences of a plan. No language model has a part in them: each is a
// claim a rule made, with its own numbers. None says more than was measured.

const (
	// soonest is the smallest "within N seconds" worth saying.
	soonest = 2 * time.Second
	// alike is how close waits must be to be given as one number.
	alike = 3 * time.Second
)

var noFacts = Line{"There's no plan yet.", "Nobody has written down what matters for this specialization."}

func noPlan(start string, kills int) Line {
	who := "better players"
	if start != "" {
		who += " who start on " + start
	}
	return Line{"There's no plan yet.", fmt.Sprintf("A plan needs %d kills by %s. So far there %s %d.", warcraftlogs.MinKills, who, plural(kills, "is", "are"), kills)}
}

// When is when to press it: a time, the boss's health, or that nobody agrees.
func (p Place) When() string {
	switch {
	case p.BelowHealth > 0:
		return fmt.Sprintf("Boss under %.0f%% health", p.BelowHealth)
	case !p.Agreed():
		return "Better players don't agree here"
	case p.Stage != "":
		return clock(p.Aim) + " in"
	}
	return clock(p.Aim)
}

// Hit is what to hit with it.
func (p Place) Hit() string {
	if p.Target == "" {
		return "Either"
	}
	return p.Target
}

// Between is the range 8 in 10 of them press in.
func (p Place) Between() string {
	s := clock(p.Low) + " to " + clock(p.High)
	if p.Stage != "" {
		s += " in"
	}
	return s
}

// Sat is how long it sat ready. Nothing is said of the first one, which was
// ready all along, nor of a long wait where they don't agree: that would read
// as advice to hold it.
func (p Place) Sat() string {
	switch {
	case p.First, !p.Agreed() && p.Wait >= heldFrom:
		return ""
	case p.Wait < time.Second:
		return "They press it at once"
	}
	return "They wait " + seconds(p.Wait)
}

// Watch is what to watch for.
func (p Place) Watch() string {
	if p.BelowHealth > 0 {
		s := "Its health bar"
		if p.HealthAt > 0 {
			s += fmt.Sprintf(". Better players' raids got there at %s", clock(p.HealthAt))
		}
		return s
	}
	if p.Cue == nil {
		return "No clear cue"
	}
	s := p.Cue.String()
	return strings.ToUpper(s[:1]) + s[1:]
}

func (c Cue) String() string {
	verb := "starts"
	if c.Finishes {
		verb = "finishes"
	}
	if c.After <= time.Second {
		return fmt.Sprintf("as %s %s", c.Ability, verb)
	}
	return fmt.Sprintf("%s after %s %s", seconds(c.After), c.Ability, verb)
}

// label names the places: by number, and by stage where they count from one.
func label(places []Place) {
	inStage := map[Spot]int{}
	for _, p := range places {
		inStage[Spot{Stage: p.Stage, Visit: p.Visit}]++
	}
	for i := range places {
		p := &places[i]
		if p.Stage == "" {
			p.Label = ordinal(p.Nth)
			continue
		}
		p.Label = p.stageName()
		if inStage[Spot{Stage: p.Stage, Visit: p.Visit}] > 1 {
			p.Label += ", " + ordinal(p.Nth)
		}
	}
}

// stageName tells a stage the fight comes back to from the first time.
func (p Place) stageName() string { return stageName(p.Stage, p.Visit) }

func stageName(stage string, visit int) string {
	if visit > 1 {
		return fmt.Sprintf("%s (%s time)", stage, ordinal(visit))
	}
	return stage
}

// name is the place inside a sentence.
func (p Place) name() string {
	switch {
	case p.Stage == "":
		return "the " + ordinal(p.Nth) + " one"
	case p.Label == p.stageName():
		return "the one in " + p.stageName()
	case p.Visit > 1:
		return "the " + ordinal(p.Nth) + " one in " + p.stageName()
	}
	return p.Stage + "'s " + ordinal(p.Nth) + " one"
}

// rule is the plan in one line: never held, always held, or held for some.
//
// It is about the wait, which can be short for everybody even where their times
// are far apart, as in a stage that raids reach at different moments. A long
// wait in such a place is not called a hold, and then the line no longer speaks
// for the whole fight.
func rule(places []Place) Line {
	var held []Place
	var quick, waits []time.Duration
	always := ", all fight long"
	for _, p := range places {
		switch {
		case p.First:
		case p.Held():
			held, waits = append(held, p), append(waits, p.Wait)
		case p.Wait < heldFrom:
			quick = append(quick, p.Wait)
		default:
			always = " nearly every time"
		}
	}
	switch {
	case len(held) == 0 && len(quick) == 0:
		return Line{"No clear rule.", "Better players don't use it often enough, or close enough together, to say more than the times below."}
	case len(held) == 0:
		return Line{"As soon as it's back.", fmt.Sprintf("Better players press it within %s of it coming back%s.", seconds(max(soonest, slices.Max(quick))), always)}
	case len(quick) == 0 && slices.Max(waits)-slices.Min(waits) <= alike:
		return Line{"Hold it, every time.", fmt.Sprintf("Better players let it sit ready for %s.", seconds(median(waits)))}
	}
	each := make([]string, len(held))
	for i, p := range held {
		each[i] = fmt.Sprintf("%s for %s", p.name(), seconds(p.Wait))
	}
	text := fmt.Sprintf("Better players hold %s.", list(each))
	if len(quick) == 0 {
		return Line{"Hold it, every time.", text}
	}
	return Line{fmt.Sprintf("As soon as it's back, with %d %s.", len(held), plural(len(held), "exception", "exceptions")), text}
}

func counted(j Job) string {
	from := "Counted from the pull, because that is where better players' times are closest together."
	if j.FromStage {
		from = "Counted from the start of each stage, because stages last longer in some raids than in others."
	}
	return fmt.Sprintf("%s Each time is the middle of %d players, and the range holds 8 in 10 of them.", from, j.Kills)
}

// notes are the reasons: for what is held, for the first one, for one that
// counts more than the rest, and for where the potion goes. Holds with the same reason share a line.
func notes(places []Place, facts knowledge.Coaching) []Line {
	var out []Line
	for i, p := range places {
		same := func(q Place) bool {
			return q.Held() && q.Why.Because == p.Why.Because && q.Why.Name == p.Why.Name
		}
		if !p.Held() || slices.ContainsFunc(places[:i], same) {
			continue
		}
		out = append(out, whyLine(slices.DeleteFunc(slices.Clone(places), func(q Place) bool { return !same(q) })))
	}
	if facts.First.BelowHealth > 0 && len(places) > 0 && places[0].First {
		out = append(out, firstLine(places[0], facts.First))
	}
	for _, p := range places {
		if p.CountsMore() {
			out = append(out, Line{
				fmt.Sprintf("%s counts more than the others.", capital(p.name())),
				fmt.Sprintf("Better players do %s times as much damage during it as during their other ones.", times1(p.Worth)),
			})
		}
	}
	// The first potion only. Where a second one goes is beside the rest of what
	// goes with the cooldown.
	if i := slices.IndexFunc(places, Place.TakesPotion); i >= 0 {
		p := places[i]
		out = append(out, Line{fmt.Sprintf("Drink the potion with %s.", p.name()), whyPotion(p, facts.Potions)})
	}
	return out
}

// whyLine is the reason for holding these, which all have the same one.
func whyLine(held []Place) Line {
	names := make([]string, len(held))
	var during, waiting []float64
	for i, p := range held {
		names[i] = p.name()
		during, waiting = append(during, p.Why.During), append(waiting, p.Why.Waiting)
	}
	which := list(names)
	switch why := held[0].Why; why.Because {
	case Adds:
		return Line{
			fmt.Sprintf("Hold %s for the adds.", which),
			fmt.Sprintf("%s of better players' damage lands on adds while it runs. While they wait, it's %s.", percent(median(during)), percent(median(waiting))),
		}
	case NothingToHit:
		return Line{
			fmt.Sprintf("Hold %s until there is something to hit.", which),
			fmt.Sprintf("Better players aren't casting for %s of the wait.", percent(median(waiting))),
		}
	case NewStage:
		return Line{
			fmt.Sprintf("%s starts while they wait.", why.Name),
			fmt.Sprintf("Better players press %s after that.", which),
		}
	case NewTarget:
		return Line{
			fmt.Sprintf("Hold %s for %s.", which, why.Name),
			"Better players hardly hit it while they wait, and switch to it when they press.",
		}
	case TargetAway:
		return Line{
			fmt.Sprintf("Hold %s until you can hit %s again.", which, why.Name),
			fmt.Sprintf("%s of better players go %s or more without hitting it, and press when they are back on it.", percent(median(waiting)), seconds(awayFor)),
		}
	}
	return Line{
		fmt.Sprintf("We don't know why better players hold %s.", which),
		"They leave it ready, but nothing in their logs says what for.",
	}
}

func firstLine(p Place, first knowledge.FirstUse) Line {
	if p.BelowHealth > 0 {
		return Line{"The first one waits.", fmt.Sprintf("Press it when the boss drops under %.0f%% health. %s", first.BelowHealth, first.Why)}
	}
	text := "Better players don't agree on when to press it."
	if p.Agreed() {
		text = fmt.Sprintf("Better players press it at %s", clock(p.Aim))
		if p.Cue != nil {
			text += ", " + p.Cue.String()
		}
		text += "."
	}
	return Line{fmt.Sprintf("The first one doesn't go by %.0f%% health here.", first.BelowHealth), text}
}

func clock(d time.Duration) string {
	s := int(d.Round(time.Second).Seconds())
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func seconds(d time.Duration) string {
	n := int(d.Round(time.Second).Seconds())
	return fmt.Sprintf("%d %s", n, plural(n, "second", "seconds"))
}

// times1 is a factor with one decimal, and none when it is whole.
func times1(f float64) string { return strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0") }

func percent(share float64) string { return fmt.Sprintf("%.0f%%", 100*share) }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func list(v []string) string {
	if len(v) < 2 {
		return strings.Join(v, "")
	}
	return strings.Join(v[:len(v)-1], ", ") + " and " + v[len(v)-1]
}

func ordinal(n int) string {
	switch {
	case n%100 >= 11 && n%100 <= 13:
	case n%10 == 1:
		return fmt.Sprintf("%dst", n)
	case n%10 == 2:
		return fmt.Sprintf("%dnd", n)
	case n%10 == 3:
		return fmt.Sprintf("%drd", n)
	}
	return fmt.Sprintf("%dth", n)
}
