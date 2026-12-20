package analyst

import (
	"context"
	"strings"
	"testing"
	"time"
)

// handInLook is a Night over three of the player's pulls on two nights, after
// replay gave 1.22 and one picture was drawn.
func handInLook() *Look {
	l := &Look{Ask: Ask{Kind: Night}, c: &Coach{now: time.Now}}
	l.ws = &workspace{byID: map[string]*pull{}}
	for i, n := range []int{1, 2, 1} {
		p := &pull{id: "me-" + string(rune('1'+i)), date: "2026-12-0" + string(rune('1'+i/2)), n: n}
		p.Night = 1 + i/2
		l.ws.mine = append(l.ws.mine, p)
		l.ws.byID[p.id] = p
	}
	l.worths = []float64{1.22}
	l.Pictures = []Picture{{ID: "picture-1"}}
	return l
}

// misreadFinding is a finding about the third Combustion on The Twin Fangs,
// held to the rules hand_in enforces.
func misreadFinding() Finding {
	return Finding{
		Title: "Press the third Combustion in the storm", Change: "Press it as the storm begins.", When: "At about 2:40",
		Why: "Both bosses stand still in it.", HowOften: "In 11 of your 12 pulls on 1 and 2 December; 1 of 12 better players.",
		Pattern: misreads, Misread: "You seem to wait for the storm to end, as if the bosses move during it; they stay put until 3:05.",
		ShownBy: "Your press follows the end of the storm within 2 seconds in every pull.",
		Worth:   1.22, Measured: byReplay, WorkedOut: "Your pulls played again, pressing it 20 seconds sooner.", Sure: shown,
		Picture: "picture-1",
	}
}

func handIn(l *Look, a Answer) (string, bool) {
	out, err := l.handIn(context.Background(), a)
	if err != nil {
		return err.Error(), false
	}
	return out.(string), true
}

// A finding with everything in order is handed in, and nothing else is.
func TestHandInTakesAnAnswerThatHoldsUp(t *testing.T) {
	l := handInLook()
	a := Answer{Headline: "Press the third Combustion in the storm.", Findings: []Finding{misreadFinding()}, AlreadyRight: []string{"Your opener."}}
	if why, ok := handIn(l, a); !ok {
		t.Fatalf("refused: %s", why)
	}
	if l.Answer == nil || l.Refused != 0 {
		t.Errorf("answer %v, refused %d; want it kept and nothing refused", l.Answer, l.Refused)
	}
}

// Each refusal says why, so that Claude can correct it: an empty part, a
// picture that was not drawn, our own names, a number said to be ours that no
// function gave, and a misreading without a reason or stated as a fact.
func TestHandInRefusesWithTheReason(t *testing.T) {
	refuses := func(name string, change func(*Answer), want string) {
		t.Helper()
		l := handInLook()
		a := Answer{Headline: "Press the third Combustion in the storm.", Findings: []Finding{misreadFinding()}, AlreadyRight: []string{"Your opener."}}
		change(&a)
		why, ok := handIn(l, a)
		if ok {
			t.Errorf("%s was handed in; want it refused", name)
			return
		}
		if !strings.Contains(why, want) {
			t.Errorf("%s was refused with %q; want the reason to say %q", name, why, want)
		}
		if l.Answer != nil || l.Refused != 1 {
			t.Errorf("%s: answer %v, refused %d; want nothing kept and one refusal", name, l.Answer, l.Refused)
		}
	}
	refuses("an empty headline", func(a *Answer) { a.Headline = " " }, "has no headline")
	refuses("an empty part of a finding", func(a *Answer) { a.Findings[0].When = "" }, "Finding 1 has no when")
	refuses("a picture never drawn", func(a *Answer) { a.Findings[0].Picture = "picture-4" }, `"picture-4", which was not drawn`)
	refuses("a pull id", func(a *Answer) { a.Findings[0].HowOften = "In me-2 and me-3." }, `"me-2"`)
	refuses("a file name", func(a *Answer) { a.Findings[0].Why = "As kills.json shows." }, `"kills.json"`)
	refuses("a function's name", func(a *Answer) { a.Findings[0].ShownBy = "lines_up_with says so." }, `"lines_up_with"`)
	refuses("a pull number no night has", func(a *Answer) { a.Findings[0].HowOften = "Since your pull 3." }, "No night has a pull 3")
	refuses("a number of ours no function gave", func(a *Answer) { a.Findings[0].Worth = 4 }, "no function of ours gave that")
	refuses("a misreading without what shows it", func(a *Answer) { a.Findings[0].ShownBy = "" }, "not what they seem to believe and what in their pulls shows it")
	refuses("a misreading stated as a fact", func(a *Answer) {
		a.Findings[0].Misread = "You wait for the storm to end because the bosses move."
	}, "word it as one")
	refuses("a worth with nothing behind it", func(a *Answer) { a.Findings[0].Measured, a.Findings[0].Sure = notMeasured, notProven }, "make it 0")
	refuses("an estimate called shown", func(a *Answer) { a.Findings[0].Measured, a.Findings[0].Worth = ownEstimate, 3 }, "likely at best")
	refuses("the cheaper one first", func(a *Answer) {
		cheap := misreadFinding()
		cheap.Worth, cheap.Measured, cheap.Sure = 0, notMeasured, notProven
		a.Findings = []Finding{cheap, misreadFinding()}
	}, "put the most costly first")
	refuses("a finding that waits for an answer nobody is asked", func(a *Answer) { a.Findings[0].DependsOnAnswer = true }, "there is no question")
	refuses("nothing to say at all", func(a *Answer) { a.Findings, a.AlreadyRight = nil, nil }, "already_right has to say")
}

// A worth that is not from our code is the coach's own estimate, and says so
// wherever the player reads it.
func TestAnEstimateIsMarkedAsTheCoachsOwn(t *testing.T) {
	l := handInLook()
	f := misreadFinding()
	f.Worth, f.Measured, f.Sure = 2.5, ownEstimate, likely
	if why, ok := handIn(l, Answer{Headline: "Press it in the storm.", Findings: []Finding{f}}); !ok {
		t.Fatalf("refused: %s (an estimate may be handed in, marked as one)", why)
	}
	if !l.Answer.Findings[0].Estimate() || !strings.Contains(l.Answer.Markdown(), "the coach's own estimate") {
		t.Errorf("the estimate reads %q; want it marked as the coach's own", l.Answer.Findings[0].WorthText())
	}
	f.Measured = byReplay
	f.Worth = 1.2
	if !strings.Contains(f.WorthText(), "from replay") || strings.Contains(f.WorthText(), "estimate") {
		t.Errorf("a worth from replay reads %q; want it to say where it comes from, and no estimate", f.WorthText())
	}
}

// One pull proves nothing: with a single pull of the player's, no finding may
// say what they do again and again.
func TestOnePullIsNeverAHabit(t *testing.T) {
	l := handInLook()
	l.ws.mine = l.ws.mine[:1]
	f := misreadFinding()
	if why, ok := handIn(l, Answer{Headline: "x", Findings: []Finding{f}}); ok || !strings.Contains(why, "only one pull") {
		t.Errorf("a habit from one pull was %v: %s; want it refused", ok, why)
	}
	f.Pattern, f.Misread, f.ShownBy = cantTell, "", ""
	if why, ok := handIn(l, Answer{Headline: "x", Findings: []Finding{f}}); !ok {
		t.Errorf("refused: %s (one pull may still be described, as can't tell)", why)
	}
}

// A plan needs its moments, each with what the player sees and why.
func TestAPlanNeedsItsMoments(t *testing.T) {
	l := handInLook()
	l.Ask.Kind = Plan
	if why, ok := handIn(l, Answer{Headline: "Hold every Combustion for the adds."}); ok || !strings.Contains(why, "no moments") {
		t.Errorf("a plan with no moments was %v: %s; want it refused", ok, why)
	}
	m := Moment{When: "As Imbibe ends, about 0:24", Do: "Combustion on the adds", WatchFor: "The adds landing", Why: "They take the damage", WhyIs: "shown", SeenIn: "12 of 12"}
	if why, ok := handIn(l, Answer{Headline: "Hold every Combustion for the adds.", Moments: []Moment{m}}); !ok {
		t.Errorf("refused: %s", why)
	}
}

// On Entombed Sentinels, Mythic, the pauses while both bosses take 99% less
// damage cost about 1.9% by quiet, but only a third of that extra quiet time
// falls where better players deal damage: the rest is where they deal little
// too. Such a finding is a question for the player, never a misplay on its
// own. Quiet time in Stage One, where better players kept casting, still
// stands as one.
func TestQuietWhereEverybodyDealsLittleIsAQuestion(t *testing.T) {
	l := handInLook()
	l.worths = append(l.worths, 1.92, 1.53)
	l.quiets = []quieted{{worth: 1.92, dealing: 0.32}, {worth: 1.53, dealing: 0.94}}
	stasis := Finding{
		Title: "Keep casting through Vitriolic Stasis", Change: "Keep Fireball going through it.", When: "Each Stasis",
		Why: "Better players keep casting.", HowOften: "In 20 of 22 pulls on four nights.", Pattern: slips,
		Worth: 1.92, Measured: byQuiet, WorkedOut: "Priced by what better players deal at the same moments.", Sure: likely,
	}
	if why, ok := handIn(l, Answer{Headline: "x", Findings: []Finding{stasis}}); ok || !strings.Contains(why, "depend on their answer") {
		t.Errorf("a misplay where everybody deals little was %v: %s; want it refused until it asks", ok, why)
	}
	stasis.DependsOnAnswer = true
	if why, ok := handIn(l, Answer{Headline: "x", Findings: []Finding{stasis}, Question: "Is the stasis a job for you?"}); !ok {
		t.Errorf("refused: %s (as a question it may stand)", why)
	}
	stageOne := stasis
	stageOne.DependsOnAnswer, stageOne.Worth, stageOne.Title = false, 1.53, "Fewer gaps in Stage One"
	if why, ok := handIn(l, Answer{Headline: "x", Findings: []Finding{stageOne}}); !ok {
		t.Errorf("refused: %s (quiet time where better players deal damage is a misplay)", why)
	}
}
