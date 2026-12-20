package boss

import (
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"wowinsight/internal/warcraftlogs"
)

// The sums of #120. Each measures one thing about a set of pulls the same way
// every time, and says when there is too little to measure or what would make
// a comparison unfair. None of them gives a reason or writes a sentence: what
// follows from a number is the coach's to say, and the number is ours, because
// left to its own scripts the model gave 4% and 10% for the same fix.
//
// Two rules hold in every one of them:
//
//   - A pull counts until it was lost for the player (Pull.Until), and nothing
//     after their death. What a player did not press while dead is not a
//     misplay.
//   - The same pulls give the same numbers: nothing is summed in the order of a
//     map, and the one random draw (luck) has a fixed seed.

// Pull is one pull as the sums see it: a better player's kill, or one of the
// player's own pulls. It is a different thing from pull, which is a kill as
// the plan reads it.
type Pull struct {
	warcraftlogs.BossPull
	// Night is which of the player's nights the pull was in, from 1 for the
	// earliest. Zero for a better player's kill.
	Night int
	// DiedAt is when the player first died, and zero when they did not or
	// nobody knows: a better player's kill does not say.
	DiedAt time.Duration
}

// FromKill is a better player's kill.
func FromKill(k warcraftlogs.Kill) Pull { return Pull{BossPull: k.BossPull} }

// FromNight is one of the player's own pulls, on their night-th night.
func FromNight(p warcraftlogs.NightPull, night int) Pull {
	return Pull{BossPull: p.BossPull, Night: night, DiedAt: p.DiedAt}
}

// Own reports whether the pull is the player's.
func (p *Pull) Own() bool { return p.Night > 0 }

// Until is how long the pull counts for the player: to the end, or to when a
// wipe was lost for them, or to their death, whichever came first.
func (p *Pull) Until() time.Duration {
	end := p.Duration
	for _, at := range []time.Duration{p.LostAt, p.DiedAt} {
		if at > 0 {
			end = min(end, at)
		}
	}
	return end
}

// pressed is when a spell went off, by its name in the log, up to Until.
func (p *Pull) pressed(spell string) []time.Duration {
	var out []time.Duration
	for _, c := range p.Casts {
		if !c.Cancelled && c.End <= p.Until() && strings.EqualFold(c.Name, spell) {
			out = append(out, c.End)
		}
	}
	slices.Sort(out)
	return out
}

// Targets says whose damage counts: AllTargets, BossTargets, AddTargets, or one target by
// its name in the log.
type Targets string

const (
	AllTargets  Targets = ""
	BossTargets Targets = "bosses"
	AddTargets  Targets = "adds"
)

func (t Targets) keeps(d warcraftlogs.TargetDamage) bool {
	switch t {
	case AllTargets:
		return true
	case BossTargets:
		return d.IsBoss
	case AddTargets:
		return !d.IsBoss
	}
	return strings.EqualFold(d.Target, string(t))
}

// damageIn is the damage done between two moments, from the graph: each point
// holds until the next one.
func (p *Pull) damageIn(from, to time.Duration, t Targets) float64 {
	var total float64
	for _, d := range p.Damage {
		if d.DPS == nil || !t.keeps(d) {
			continue
		}
		q := d.DPS.Points
		for i := 1; i < len(q); i++ {
			if a, b := max(from, q[i-1].Offset), min(to, q[i].Offset); b > a {
				total += q[i-1].DPS * (b - a).Seconds()
			}
		}
	}
	return total
}

// average is the damage per second from the pull up to a moment, which is
// what a stretch is measured in when two players are compared: gear and group
// drop out of it. Up to that moment, and not over the whole pull, because a
// kill goes on into the stretch where everybody does more.
func (p *Pull) average(upTo time.Duration) float64 {
	upTo = min(upTo, p.Until())
	if upTo <= 0 {
		return 1
	}
	return max(1, p.damageIn(0, upTo, AllTargets)/upTo.Seconds())
}

// ErrNeverTwice is the answer for a spell whose cooldown had to be measured
// and could not be: nobody pressed it twice in one pull.
var ErrNeverTwice = errors.New("nobody pressed it twice in one pull")

// shortestCooldown is what a spell that lasts no time at all is held to: two
// presses closer than this are a press logged twice, or a spell with charges.
const shortestCooldown = 5 * time.Second

// CooldownOf measures how long a spell takes to come back over these pulls,
// the way the plan measures the big cooldown: the shortest time between two
// presses, rounded down to the five-second steps the game uses. lasts is how
// long it is up for, and a gap no longer than that is one press logged twice.
func CooldownOf(pulls []Pull, spell string, lasts time.Duration) (time.Duration, error) {
	uses := make([][]time.Duration, 0, len(pulls))
	for i := range pulls {
		uses = append(uses, pulls[i].pressed(spell))
	}
	cd := comesBack(uses, max(lasts, shortestCooldown))
	if cd == 0 {
		return 0, ErrNeverTwice
	}
	return cd, nil
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	var s float64
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

func sum(v []float64) float64 {
	var s float64
	for _, x := range v {
		s += x
	}
	return s
}

// luckDraws is how many times luck shuffles the pulls.
const luckDraws = 4000

// luck is how often, in percent, shuffling the pulls between the two sides
// gives a difference at least this large. The seed is fixed, so one question
// always has one answer.
func luck(a, b []float64) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 100
	}
	d := math.Abs(mean(a) - mean(b))
	z := slices.Concat(a, b)
	r := rand.New(rand.NewPCG(1, 2))
	hit := 0
	for range luckDraws {
		r.Shuffle(len(z), func(i, j int) { z[i], z[j] = z[j], z[i] })
		// A tiny tolerance, so that a shuffle that gives the same difference
		// in another order of additions still counts as as large.
		if math.Abs(mean(z[:len(a)])-mean(z[len(a):])) >= d-1e-9*max(1, d) {
			hit++
		}
	}
	return 100 * float64(hit) / luckDraws
}
