package boss

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"wowinsight/internal/warcraftlogs"
)

const (
	// watchedAtMost is how many boss abilities a picture of the fight shows. The
	// plan may name more; the table beside the picture has them all.
	watchedAtMost = 3
	// shortestStage is how much of a stage a typical kill must hold for it to be
	// drawn. A boss that dies just as its last one starts has no such stage.
	shortestStage = 5 * time.Second
)

// Fight is a typical kill: the middle of every kill the plan is made from. It
// is there to draw the plan against, and nothing is judged by it.
type Fight struct {
	Length time.Duration
	// Stages is empty for a boss that has none.
	Stages []Stage
	// Watched are the boss abilities the plan says to watch for, the one it
	// names most often first, and in the order of the fight otherwise.
	Watched []Watched
}

// Stage is one stage at its usual time.
type Stage struct {
	Name       string
	Start, End time.Duration
	// IsIntermission is the log's own word for it.
	IsIntermission bool
}

// Watched is when the boss usually casts one ability.
type Watched struct {
	Ability   string
	AbilityID int
	Casts     []Moment
}

// Moment is a stretch of the fight, from the pull.
type Moment struct{ Start, End time.Duration }

// typicalFight is the middle of these pulls, with the abilities the places
// name.
func typicalFight(pulls []pull, places []Place, fromStage bool) Fight {
	var lengths []time.Duration
	for _, p := range pulls {
		lengths = append(lengths, p.Duration)
	}
	fight := Fight{Length: median(lengths)}

	starts := map[Spot][]time.Duration{}
	between := map[Spot]bool{}
	for _, p := range pulls {
		for i, s := range p.Stages {
			spot := Spot{Stage: s.ShortName(), Visit: p.visit(i)}
			starts[spot] = append(starts[spot], s.Start)
			between[spot] = s.IsIntermission
		}
	}
	maps.DeleteFunc(starts, func(_ Spot, at []time.Duration) bool {
		return float64(len(at)) < placeShare*float64(len(pulls)) || median(at) > fight.Length-shortestStage
	})
	for spot, at := range starts {
		fight.Stages = append(fight.Stages, Stage{Name: stageName(spot.Stage, spot.Visit), Start: median(at), IsIntermission: between[spot]})
	}
	slices.SortFunc(fight.Stages, func(a, b Stage) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.Name, b.Name))
	})
	for i := range fight.Stages {
		fight.Stages[i].End = fight.Length
		if i+1 < len(fight.Stages) {
			fight.Stages[i].End = fight.Stages[i+1].Start
		}
	}

	named, ids := map[string]int{}, map[string]int{}
	var abilities []string
	for _, p := range places {
		// The first one can go by the boss's health, and then its cue is not
		// what the plan says to watch.
		if p.Cue != nil && p.BelowHealth == 0 {
			if named[p.Cue.Ability] == 0 {
				abilities = append(abilities, p.Cue.Ability)
			}
			named[p.Cue.Ability]++
			ids[p.Cue.Ability] = p.Cue.AbilityID
		}
	}
	slices.SortStableFunc(abilities, func(a, b string) int { return cmp.Compare(named[b], named[a]) })
	for _, name := range abilities[:min(len(abilities), watchedAtMost)] {
		fight.Watched = append(fight.Watched, Watched{Ability: name, AbilityID: ids[name], Casts: usualCasts(name, pulls, fight, fromStage)})
	}
	return fight
}

// usualCasts lines up one ability's casts over the pulls, the way the plan
// lines up the presses, and keeps those most pulls have.
func usualCasts(ability string, pulls []pull, fight Fight, fromStage bool) []Moment {
	type cast struct{ from, lasts []time.Duration }
	casts := map[Spot]*cast{}
	for _, p := range pulls {
		seen := map[Spot]int{}
		for _, c := range bossEvents(p.BossCasts)[ability] {
			var spot Spot
			from := c.Offset
			if fromStage && len(p.Stages) > 0 {
				stage := p.stageAt(c.Offset)
				spot = Spot{Stage: p.Stages[stage].ShortName(), Visit: p.visit(stage)}
				from = max(0, from-p.Stages[stage].Start)
			}
			seen[spot]++
			spot.Nth = seen[spot]
			if casts[spot] == nil {
				casts[spot] = &cast{}
			}
			casts[spot].from = append(casts[spot].from, from)
			casts[spot].lasts = append(casts[spot].lasts, castTime(c))
		}
	}
	var out []Moment
	for spot, c := range casts {
		start := fight.startOf(spot) + median(c.from)
		if float64(len(c.from)) < placeShare*float64(len(pulls)) || start >= fight.Length {
			continue
		}
		out = append(out, Moment{Start: start, End: start + median(c.lasts)})
	}
	slices.SortFunc(out, func(a, b Moment) int { return cmp.Compare(a.Start, b.Start) })
	return out
}

// castTime is how long a cast's bar was, and nothing for what is too short or
// too long to be one.
func castTime(c warcraftlogs.BossCast) time.Duration {
	if bar := c.CastTime(); bar >= barFrom && bar <= barTo {
		return bar
	}
	return 0
}

// startOf is when the stage a spot counts from usually begins, and the pull
// for one that counts from no stage.
func (f Fight) startOf(s Spot) time.Duration {
	if s.Stage == "" {
		return 0
	}
	name := stageName(s.Stage, s.Visit)
	for _, stage := range f.Stages {
		if stage.Name == name {
			return stage.Start
		}
	}
	return 0
}
