package boss

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"wowinsight/internal/knowledge"
)

const (
	// near is how far from a press of the cooldown something can be and still
	// be shown beside it. A potion further away belongs to something else.
	near = 15 * time.Second
	// mostShare is how many of them must do something for it to be advice.
	mostShare = 0.5
	// together is how close two presses are when one goes with the other.
	together = 750 * time.Millisecond
	// longEnough is how much of a pull must be left after the potion is back
	// for a second one to be expected.
	longEnough = 25 * time.Second
	// enoughPulls is how few pulls say anything about a second potion.
	enoughPulls = 3
)

// With is what better players use with the cooldown. The zero value is a spec
// with nothing written down to go with it, or kills that show none of it.
type With struct {
	// Do is what to do, in a sentence. Empty when they do none of it often
	// enough to advise.
	Do   string
	Rows []WithRow
	// Beside is what they press in the seconds around the cooldown, which
	// then runs for Lasts.
	Beside []Beside
	Lasts  time.Duration
}

// WithRow is one thing that goes with the cooldown.
type WithRow struct{ Label, Theirs, Why string }

// Beside is one thing pressed in the seconds around the cooldown. Times count
// from that press, and before it they are negative.
type Beside struct {
	Name string
	// Potion tells the potion from an ability.
	Potion bool
	// Middle is the middle one of Each.
	Middle time.Duration
	// Side says in words where that is.
	Side string
	Each []time.Duration
	// From and To are where an ability is in time. Both are zero for a potion.
	From, To time.Duration
}

// goesWith measures what goes with the cooldown. cooldown is how long that
// itself takes to come back.
func goesWith(pulls []pull, places []Place, cooldown time.Duration, facts knowledge.Coaching) With {
	w := With{Lasts: facts.Cooldown.Lasts}
	var do []string
	big := facts.Cooldown

	var potions []Place
	for _, p := range places {
		if p.TakesPotion() {
			potions = append(potions, p)
		}
	}
	switch {
	case len(potions) > 0:
		p := potions[0]
		b := Beside{Name: "potion", Potion: true, Each: p.potionEach, Middle: p.PotionAt, Side: side(p.PotionAt, big.Name)}
		w.Beside = append(w.Beside, b)
		w.Rows = append(w.Rows, WithRow{"Damage potion", "With " + p.name() + apart(p.PotionAt), whyPotion(p, facts.Potions)})
	case drinkers(pulls, facts.Potions) >= mostShare:
		w.Rows = append(w.Rows, WithRow{"Damage potion", "Better players don't agree", fmt.Sprintf("They drink one, but not with the same %s.", big.Name)})
	}
	for _, r := range facts.Ready {
		b, missing, of := inTime(pulls, r, big.Lasts)
		// Where half of theirs go without it, it does not belong there, whatever
		// the facts say: its cooldown was twice as long a season ago.
		share := float64(missing) / float64(max(1, of))
		if len(b.Each) == 0 || share >= mostShare {
			continue
		}
		b.Side = side(b.Middle, big.Name)
		w.Beside = append(w.Beside, b)
		w.Rows = append(w.Rows, WithRow{
			fmt.Sprintf("%s without %s in time", big.Name, r.Name), percent(share),
			fmt.Sprintf("In time is from %s before it to %s into it. %s", seconds(r.Before), seconds(r.After), r.Why),
		})
		gap, back := between(pulls, r.ID)
		if back == 0 || gap-back >= heldFrom {
			// They leave it ready for longer than that, so how long it takes to
			// come back says nothing about when to press it.
			do = append(do, fmt.Sprintf("have %s ready for each %s", r.Name, big.Name))
			continue
		}
		why := fmt.Sprintf("It's back after %s.", seconds(back))
		if n := int(cooldown / back); n > 0 && cooldown%back == 0 {
			which := "each one"
			if n > 1 {
				which = "every " + ordinal(n) + " one"
			}
			why += fmt.Sprintf(" Pressed right then, %s is ready for %s.", which, big.Name)
		}
		w.Rows = append(w.Rows, WithRow{fmt.Sprintf("From one %s to the next", r.Name), seconds(gap), why})
		do = append(do, fmt.Sprintf("press %s as soon as it's back, every %s", r.Name, seconds(back)))
	}
	for _, s := range facts.Save {
		n, ok := inside(pulls, s.ID, big.Lasts)
		if !ok {
			continue
		}
		w.Rows = append(w.Rows, WithRow{fmt.Sprintf("%s inside %s", s.Name, big.Name), fmt.Sprintf("%.1f times", n), s.Why})
		if n >= 1 {
			do = append(do, fmt.Sprintf("save %s for each %s", s.Name, big.Name))
		}
	}
	if row, ok := secondPotion(pulls, facts.Potions); ok {
		if len(potions) > 1 {
			row.Why += fmt.Sprintf(" Most of them drink it with %s.", potions[1].name())
		}
		w.Rows = append(w.Rows, row)
	}
	if len(do) > 0 {
		w.Do = capital(strings.Join(do, ", and ")) + "."
	}
	if len(potions) > 0 {
		w.Do = strings.TrimSpace(fmt.Sprintf("Drink the potion with %s. %s", potions[0].name(), w.Do))
	}
	return w
}

// inTime lines an ability up with each use of the cooldown that ran to its
// end, and counts those it was missing from.
func inTime(pulls []pull, r knowledge.ReadyWith, lasts time.Duration) (b Beside, missing, of int) {
	b = Beside{Name: r.Name, From: -r.Before, To: r.After}
	for _, p := range pulls {
		pressed := p.presses(r.ID)
		for _, at := range p.uses {
			if at+lasts > p.Duration {
				continue
			}
			of++
			if !slices.ContainsFunc(pressed, func(t time.Duration) bool { return t >= at-r.Before && t < at+r.After }) {
				missing++
			}
			if t, ok := nearest(pressed, at); ok && t-at < lasts {
				b.Each = append(b.Each, t-at)
			}
		}
	}
	b.Middle = median(b.Each)
	return b, missing, of
}

// potionsBeside are the potions drunk near these presses, one at most for each,
// counted from the press.
func potionsBeside(presses []press, potions knowledge.Potions) []time.Duration {
	var out []time.Duration
	for _, u := range presses {
		if at, ok := nearest(u.pull.potions(potions), u.at); ok {
			out = append(out, at-u.at)
		}
	}
	return out
}

// drinkers is the share of them that drank a potion at all. A table of last
// season's potions finds nobody.
func drinkers(pulls []pull, potions knowledge.Potions) float64 {
	n := 0
	for _, p := range pulls {
		if len(p.potions(potions)) > 0 {
			n++
		}
	}
	return float64(n) / float64(max(1, len(pulls)))
}

// whyPotion is why the potion goes with this use. The reason in the facts is
// about the boss's first health and holds only for a first use that waits for
// it. Elsewhere there is what the kills show: how many drink it, what they hit,
// and whether this use brings more. That last number has the potion in it, so
// it says so.
func whyPotion(p Place, potions knowledge.Potions) string {
	many := fmt.Sprintf("%d of %d better players drink it here.", p.Potions, p.Kills)
	switch {
	case p.First && p.BelowHealth > 0:
		return many + " " + potions.Why
	case p.Target == "":
		return many
	case p.CountsMore():
		return many + fmt.Sprintf(" They hit %s with it, and do %s times as much damage as during their other ones, the potion included.", p.Target, times1(p.Worth))
	}
	return many + fmt.Sprintf(" They hit %s with it.", p.Target)
}

// secondPotion counts who drank again in the pulls long enough for it. How
// long that is comes from the shortest time between two, which with so few of
// them can be half a minute too long. That leaves pulls out, and is why the
// page does not say the number.
func secondPotion(pulls []pull, potions knowledge.Potions) (WithRow, bool) {
	var all [][]time.Duration
	for _, p := range pulls {
		all = append(all, p.potions(potions))
	}
	back := comesBack(all, 0)
	if back == 0 {
		return WithRow{}, false
	}
	again, of := 0, 0
	for i, p := range pulls {
		if len(all[i]) == 0 || p.Duration < all[i][0]+back+longEnough {
			continue
		}
		of++
		if len(all[i]) > 1 {
			again++
		}
	}
	if of < enoughPulls {
		return WithRow{}, false
	}
	return WithRow{"Second potion, in pulls long enough", fmt.Sprintf("%d of %d", again, of), "It comes back during the pull, so there is time for another."}, true
}

// between is the middle time from one press of an ability to the next, and how
// long it takes to come back.
func between(pulls []pull, id int) (gap, back time.Duration) {
	var gaps []time.Duration
	var all [][]time.Duration
	for _, p := range pulls {
		pressed := p.presses(id)
		all = append(all, pressed)
		for i := 1; i < len(pressed); i++ {
			gaps = append(gaps, pressed[i]-pressed[i-1])
		}
	}
	return median(gaps), comesBack(all, 0)
}

// inside is how often an ability is pressed while the cooldown runs, on
// average: a middle would hide the difference one more makes.
func inside(pulls []pull, id int, lasts time.Duration) (float64, bool) {
	pressed, of := 0, 0
	for _, p := range pulls {
		all := p.presses(id)
		for _, at := range p.uses {
			if at+lasts > p.Duration {
				continue
			}
			of++
			for _, t := range all {
				if t >= at && t < at+lasts {
					pressed++
				}
			}
		}
	}
	return float64(pressed) / float64(max(1, of)), of > 0
}

// presses are when an ability was used.
func (p *pull) presses(ids ...int) []time.Duration {
	var out []time.Duration
	for _, c := range p.Casts {
		if !c.Cancelled && slices.Contains(ids, c.AbilityID) {
			out = append(out, c.End)
		}
	}
	slices.Sort(out)
	return out
}

func (p *pull) potions(potions knowledge.Potions) []time.Duration {
	var ids []int
	for _, a := range potions.Any {
		ids = append(ids, a.ID)
	}
	return p.presses(ids...)
}

// nearest is the moment closest to another, when one is near enough.
func nearest(moments []time.Duration, to time.Duration) (time.Duration, bool) {
	var best time.Duration
	found := false
	for _, m := range moments {
		if away := (m - to).Abs(); away <= near && (!found || away < (best-to).Abs()) {
			best, found = m, true
		}
	}
	return best, found
}

// apart says how far from the press something is, when it isn't with it.
func apart(d time.Duration) string {
	switch {
	case d.Abs() < together:
		return ""
	case d < 0:
		return fmt.Sprintf(", %s before it", seconds(max(time.Second, -d)))
	}
	return fmt.Sprintf(", %s into it", seconds(max(time.Second, d)))
}

// side says where something goes beside the cooldown.
func side(d time.Duration, cooldown string) string {
	switch {
	case d.Abs() < together:
		return "With " + cooldown
	case d < 0:
		return fmt.Sprintf("%s before %s", seconds(max(time.Second, -d)), cooldown)
	}
	return fmt.Sprintf("%s into %s", seconds(max(time.Second, d)), cooldown)
}
