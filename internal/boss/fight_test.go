package boss

import (
	"testing"

	"wowinsight/internal/warcraftlogs"
)

// The picture is drawn against a typical kill, so a stage and what counts from
// it must be at the same place in it.
func TestATypicalKillHasItsStagesAndCastsInTheMiddle(t *testing.T) {
	job := onlyJob(t, tenKills(func(i int) warcraftlogs.Kill {
		two := 100 + 8*float64(i)
		k := kill(10, two+10)
		k.Duration = sec(300 + 10*float64(i))
		k.Stages = stages(map[string]float64{"Opening": 0, "Second": two})
		k.BossCasts = []warcraftlogs.BossCast{bossCast("Slam", two+5, two+8)}
		return k
	}))
	f := job.Fight
	if f.Length != sec(345) {
		t.Errorf("a typical kill is %v long, want the middle one, 5m45s", f.Length)
	}
	if len(f.Stages) != 2 || f.Stages[1].Start != sec(136) || f.Stages[0].End != sec(136) || f.Stages[1].End != f.Length {
		t.Fatalf("stages %+v, want the second from 2m16s to the end", f.Stages)
	}
	if got := job.Places[1].From; got != f.Stages[1].Start {
		t.Errorf("the second place counts from %v, and its stage starts at %v", got, f.Stages[1].Start)
	}
	if len(f.Watched) != 1 || len(f.Watched[0].Casts) != 1 {
		t.Fatalf("watched %+v, want the one cast of Slam", f.Watched)
	}
	if got := f.Watched[0].Casts[0]; got != (Moment{sec(141), sec(144)}) {
		t.Errorf("Slam is at %v, want 5 seconds into the stage and 3 seconds long", got)
	}
}

// A raid that ends the boss just as its last stage begins has seen nothing of
// it.
func TestAStageNobodyPlaysIsNotDrawn(t *testing.T) {
	job := onlyJob(t, tenKills(func(i int) warcraftlogs.Kill {
		k := kill(10, 70)
		k.Stages = stages(map[string]float64{"Opening": 0, "Last": 358})
		return k
	}))
	if len(job.Fight.Stages) != 1 {
		t.Errorf("stages %+v, want only the opening", job.Fight.Stages)
	}
}

// When the first use goes by the boss's health, the boss's health is what to
// watch, whatever the boss casts in the meantime.
func TestWatchTheHealthBarWhenItGoesByHealth(t *testing.T) {
	p := places(t, firstKills(
		func(i float64) float64 { return 11 + i },
		func(i float64) float64 { return 10 + i },
		func(i float64) float64 { return 5 }), 2)[0]
	if want := "Its health bar. Better players' raids got there at 0:15"; p.Watch() != want {
		t.Errorf("says to watch %q, want %q", p.Watch(), want)
	}
}

// A long wait where nobody agrees on the time must not look like advice.
func TestALongWaitIsNotGivenWhereTheyDoNotAgree(t *testing.T) {
	got := places(t, tenKills(func(i int) warcraftlogs.Kill {
		if i == 0 {
			return kill(10, 70)
		}
		return kill(10, 80+4*float64(i))
	}), 2)
	if got[1].Agreed() || got[1].Sat() != "" {
		t.Errorf("says %q of a place they don't agree on", got[1].Sat())
	}
}
