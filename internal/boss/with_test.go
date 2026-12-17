package boss

import (
	"slices"
	"strings"
	"testing"
	"time"

	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
)

const (
	nuke  = 3
	blast = 4
	brew  = 5
)

// coached are facts with everything that can go with the cooldown.
func coached() knowledge.Coaching {
	f := facts()
	f.Ready = []knowledge.ReadyWith{{Ability: knowledge.Ability{ID: nuke, Name: "Nuke"}, Before: 4 * time.Second, After: 6 * time.Second, Why: "Later is too late."}}
	f.Save = []knowledge.Saved{{Ability: knowledge.Ability{ID: blast, Name: "Blast"}, Why: "It helps."}}
	f.Potions = knowledge.Potions{Any: []knowledge.Ability{{ID: 99, Name: "Last Season's Brew"}, {ID: brew, Name: "Brew"}}, Why: "It stacks."}
	return f
}

func pressed(k *warcraftlogs.Kill, id int, at ...float64) {
	for _, s := range at {
		k.Casts = append(k.Casts, warcraftlogs.Cast{AbilityID: id, Offset: sec(s), End: sec(s)})
	}
}

// withOf is what goes with the cooldown in ten kills that press it at 0:10,
// 1:10 and 2:10.
func withOf(change func(i int, k *warcraftlogs.Kill)) With {
	return BuildPlan(tenKills(func(i int) warcraftlogs.Kill {
		k := kill(10, 70, 130)
		change(i, &k)
		return k
	}), coached()).Jobs[0].With
}

func row(t *testing.T, w With, label string) WithRow {
	t.Helper()
	i := slices.IndexFunc(w.Rows, func(r WithRow) bool { return r.Label == label })
	if i < 0 {
		t.Fatalf("no row %q in %+v", label, w.Rows)
	}
	return w.Rows[i]
}

func TestWhatGoesWithTheCooldown(t *testing.T) {
	w := withOf(func(i int, k *warcraftlogs.Kill) {
		pressed(k, nuke, 8, 38, 68, 98)
		if i < 5 {
			pressed(k, nuke, 128)
		}
		pressed(k, blast, 11, 12, 60, 71, 72, 131, 132)
		pressed(k, brew, 6)
	})
	for label, want := range map[string]string{
		"Damage potion":                     "With the 1st one, 4 seconds before it",
		"Big Cooldown without Nuke in time": "17%", // 5 of 30
		"From one Nuke to the next":         "30 seconds",
		"Blast inside Big Cooldown":         "2.0 times",
	} {
		if got := row(t, w, label).Theirs; got != want {
			t.Errorf("%s: %q, want %q", label, got, want)
		}
	}
	if want := "Drink the potion with the 1st one. Press Nuke as soon as it's back, every 30 seconds, and save Blast for each Big Cooldown."; w.Do != want {
		t.Errorf("what to do is %q, want %q", w.Do, want)
	}
	// The cooldown is a minute and the nuke half of one.
	if why := row(t, w, "From one Nuke to the next").Why; !strings.Contains(why, "every 2nd one is ready") {
		t.Errorf("why %q, want that every 2nd one is ready for it", why)
	}
	if len(w.Beside) != 2 || w.Beside[1].Middle != sec(-2) || len(w.Beside[1].Each) != 25 {
		t.Errorf("the picture has %+v, want the potion and 25 nukes, 2 seconds before in the middle", w.Beside)
	}
}

// A nuke that lands when the cooldown is nearly over is in the picture, and it
// is not in time.
func TestALatePressIsShownAndDoesNotCount(t *testing.T) {
	w := withOf(func(i int, k *warcraftlogs.Kill) {
		pressed(k, nuke, 8, 68, 138)
	})
	if got := row(t, w, "Big Cooldown without Nuke in time").Theirs; got != "33%" {
		t.Errorf("missing from %s, want 33%%: 8 seconds in is too late", got)
	}
	if got := len(w.Beside[0].Each); got != 30 {
		t.Errorf("the picture shows %d of 30 presses", got)
	}
}

// Last season Meteor took twice as long to come back, and better players went
// without it in most Combustions. The facts must not overrule them.
func TestNoAdviceBetterPlayersDoNotFollow(t *testing.T) {
	w := withOf(func(i int, k *warcraftlogs.Kill) { pressed(k, nuke, 8) })
	if strings.Contains(w.Do, "Nuke") || len(w.Beside) != 0 {
		t.Errorf("advises %q where they go without it in 2 of 3", w.Do)
	}
}

// Potions are replaced every season. A table that has only the old ones finds
// nobody drinking, which must not read as better players never drinking.
func TestNothingIsSaidOfAPotionHardlyAnybodyDrank(t *testing.T) {
	w := withOf(func(i int, k *warcraftlogs.Kill) {
		if i < 4 {
			pressed(k, brew, 8, 320)
		}
	})
	for _, r := range w.Rows {
		if r.Label == "Damage potion" {
			t.Errorf("says %q from 4 of 10", r.Theirs)
		}
	}
}

// On heroic Ula'tek better players save the potion for the third Combustion,
// when the boss's heart can be hit and they do twice the damage. The reason in
// the facts is about the first seconds of the fight and is wrong there.
func TestThePotionGoesWithTheUseBetterPlayersSaveItFor(t *testing.T) {
	job := BuildPlan(tenKills(func(i int) warcraftlogs.Kill {
		k := kill(10, 70, 130, 190)
		k.Health = []warcraftlogs.HealthPoint{{Offset: sec(9), Target: "Boss", Percent: 89}}
		damage(&k, 0, 130, 144, 300)
		if i > 0 {
			pressed(&k, brew, 126)
		}
		return k
	}), coached()).Jobs[0]
	for i, p := range job.Places {
		if want := i == 2; p.TakesPotion() != want {
			t.Errorf("the %s one takes the potion: %v, want %v", p.Label, p.TakesPotion(), want)
		}
	}
	const why = "9 of 10 better players drink it here. They hit Boss with it, and do 3 times as much damage as during their other ones, the potion included."
	if want := (Line{"Drink the potion with the 3rd one.", why}); !slices.Contains(job.Notes, want) {
		t.Errorf("notes %q, want %q", job.Notes, want)
	}
	if want := (WithRow{"Damage potion", "With the 3rd one, 4 seconds before it", why}); row(t, job.With, "Damage potion") != want {
		t.Errorf("row %q, want %q", row(t, job.With, "Damage potion"), want)
	}
}

// Half of them with one use and half with another is no advice for either.
func TestNoPlaceForThePotionWhenTheyDoNotAgree(t *testing.T) {
	w := withOf(func(i int, k *warcraftlogs.Kill) {
		if i < 5 {
			pressed(k, brew, 8)
		} else {
			pressed(k, brew, 68)
		}
	})
	if r := row(t, w, "Damage potion"); r.Theirs != "Better players don't agree" || strings.Contains(w.Do, "potion") {
		t.Errorf("says %q and advises %q", r.Theirs, w.Do)
	}
}

// A pull that ends before the potion is back does not count against anybody.
func TestASecondPotionIsExpectedOnlyInLongPulls(t *testing.T) {
	w := withOf(func(i int, k *warcraftlogs.Kill) {
		pressed(k, brew, 8)
		switch {
		case i < 4:
			pressed(k, brew, 308)
		case i > 5:
			k.Duration = sec(300)
		}
	})
	if got := row(t, w, "Second potion, in pulls long enough").Theirs; got != "4 of 6" {
		t.Errorf("%s drank again, want 4 of the 6 pulls long enough", got)
	}
}

// A spec can have a cooldown to time and nothing that goes with it.
func TestNothingGoesWithItWhenTheFactsNameNothing(t *testing.T) {
	if w := onlyJob(t, tenKills(func(int) warcraftlogs.Kill { return kill(10, 70) })).With; w.Do != "" || len(w.Rows) != 0 {
		t.Errorf("got %+v from facts that name nothing", w)
	}
}
