package analyst

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"wowinsight/internal/boss"
	"wowinsight/internal/warcraftlogs"
)

// The functions of section 3.3 of #100's design. Each maps onto one sum of
// internal/boss or one lookup of internal/warcraftlogs, and builds its answer
// field by field into types of this package. They measure and never judge.

// dur reads seconds the model gave.
func dur(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// opt reads an optional number.
func opt(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

// worth notes a worth one of our functions gave, for hand_in to hold the
// answer to.
func (l *Look) worth(v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	l.mu.Lock()
	l.worths = append(l.worths, v)
	l.mu.Unlock()
}

// theirs are the player's own pulls the model named, or all of them.
func (l *Look) theirs(ids []string) ([]*pull, error) {
	if len(l.ws.mine) == 0 {
		return nil, errors.New("there are no pulls of the player's in this look: it is about better players' kills alone")
	}
	if len(ids) == 0 {
		return l.ws.mine, nil
	}
	ps, err := l.ws.pulls(ids)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		if !p.Own() {
			return nil, fmt.Errorf("%s is a better player's kill; this takes the player's own pulls", p.id)
		}
	}
	return ps, nil
}

// cooldownOf measures a spell's cooldown over every pull of the look, as the
// numbers in #120 were: better players press it the moment it is back more
// often than the player does.
func (l *Look) cooldownOf(spell string, lasts time.Duration) time.Duration {
	if lasts == 0 && strings.EqualFold(spell, l.ws.facts().Cooldown.Name) {
		lasts = l.ws.facts().Cooldown.Lasts
	}
	cd, err := boss.CooldownOf(sums(l.ws.all()), spell, lasts)
	if err != nil {
		return 0
	}
	return cd
}

// --- side_by_side ---

type sideIn struct {
	A           []string `json:"a"`
	B           []string `json:"b"`
	HealthBelow *float64 `json:"health_below"`
}

type sideOut struct {
	Cooldown       string     `json:"the_cooldown"`
	RowsAre        string     `json:"rows_are"`
	LowIs          float64    `json:"that_low_is_below"`
	InEachUse      [][3]any   `json:"casts_in_each_use_of_the_cooldown"`
	PerMinute      [][3]any   `json:"casts_per_minute_outside_it"`
	AtLowHealth    [][3]any   `json:"percent_of_casts_at_a_boss_that_low"`
	PullsAtLow     [2]int     `json:"pulls_with_casts_at_a_boss_that_low"`
	CastingNothing [2]float64 `json:"percent_of_time_casting_nothing"`
	PullsMeasured  [2]int     `json:"pulls_where_that_was_measured"`
	GivenUp        [2]float64 `json:"casts_given_up_per_minute"`
	DPS            [2]float64 `json:"damage_per_second"`
	DPSToBosses    [2]float64 `json:"damage_per_second_to_bosses"`
	CountsUntil    string     `json:"counts_until"`
}

func rows(in []boss.SpellRow) [][3]any {
	out := [][3]any{}
	for _, r := range in {
		out = append(out, [3]any{r.Spell, round(r.A, 10), round(r.B, 10)})
	}
	return out
}

func (l *Look) sideBySide(_ context.Context, in sideIn) (any, error) {
	a, err := l.ws.pulls(in.A)
	if err != nil {
		return nil, err
	}
	b, err := l.ws.pulls(in.B)
	if err != nil {
		return nil, err
	}
	low := cmp.Or(opt(in.HealthBelow), boss.DefaultLowHealth)
	s := boss.SideBySide(sums(a), sums(b), low, l.ws.facts())
	return sideOut{
		Cooldown: s.Cooldown, RowsAre: "[spell, a, b], each the middle of the pulls on that side", LowIs: s.LowHealth,
		InEachUse: rows(s.InEachUse), PerMinute: rows(s.PerMinuteOutside), AtLowHealth: rows(s.AtLowHealth),
		PullsAtLow:     [2]int{s.PullsAtLowHealth.A, s.PullsAtLowHealth.B},
		CastingNothing: [2]float64{round(s.CastingNothing.A, 10), round(s.CastingNothing.B, 10)},
		PullsMeasured:  [2]int{s.PullsMeasured.A, s.PullsMeasured.B},
		GivenUp:        [2]float64{round(s.GivenUp.A, 10), round(s.GivenUp.B, 10)},
		DPS:            [2]float64{math.Round(s.DPS.A), math.Round(s.DPS.B)},
		DPSToBosses:    [2]float64{math.Round(s.DPSToBosses.A), math.Round(s.DPSToBosses.B)},
		CountsUntil:    "the pull was lost for the player, or over",
	}, nil
}

// --- waits ---

type waitsIn struct {
	Pulls    []string `json:"pulls"`
	Spell    string   `json:"spell"`
	Cooldown *float64 `json:"cooldown"`
}

type waitOut struct {
	N       int     `json:"n"`
	Ready   float64 `json:"ready"`
	Pressed float64 `json:"pressed"`
	Waited  float64 `json:"waited"`
}

type pullWaitsOut struct {
	ID     string    `json:"id"`
	Uses   []waitOut `json:"uses"`
	Unused float64   `json:"ready_unused_at_end"`
}

type waitsOut struct {
	Cooldown float64        `json:"cooldown"`
	Measured bool           `json:"measured"`
	Pulls    []pullWaitsOut `json:"pulls"`
}

func (l *Look) waits(_ context.Context, in waitsIn) (any, error) {
	ps, err := l.ws.pulls(in.Pulls)
	if err != nil {
		return nil, err
	}
	cd := dur(opt(in.Cooldown))
	measured := cd == 0
	if measured {
		if cd = l.cooldownOf(in.Spell, 0); cd == 0 {
			return nil, fmt.Errorf("nobody pressed %s twice in one pull, so its cooldown can't be measured; give it", in.Spell)
		}
	}
	w, err := boss.WaitsOf(sums(ps), in.Spell, cd)
	if err != nil {
		return nil, err
	}
	out := waitsOut{Cooldown: sec(w.Cooldown), Measured: measured, Pulls: []pullWaitsOut{}}
	for i, pw := range w.Pulls {
		o := pullWaitsOut{ID: ps[i].id, Uses: []waitOut{}, Unused: sec(pw.UnusedAtEnd)}
		for n, u := range pw.Uses {
			o.Uses = append(o.Uses, waitOut{N: n + 1, Ready: sec(u.Ready), Pressed: sec(u.Pressed), Waited: sec(u.Waited)})
		}
		out.Pulls = append(out.Pulls, o)
	}
	return out, nil
}

// --- lines_up_with ---

type linesIn struct {
	Pulls []string `json:"pulls"`
	Spell string   `json:"spell"`
	Nth   int      `json:"nth"`
}

type cueOut struct {
	Follows string  `json:"follows"`
	After   float64 `json:"after"`
	Within  float64 `json:"within"`
	Pulls   int     `json:"pulls"`
}

type linesOut struct {
	Pulls int      `json:"pulls_with_that_press"`
	Cues  []cueOut `json:"cues"`
	Note  string   `json:"note,omitempty"`
}

// follows says what a cue is, in words the model can pass on.
func follows(c boss.LineUp, spell string) string {
	switch c.Counted {
	case boss.FromPull:
		return "the pull"
	case boss.FromBack:
		return spell + " coming back from its previous press"
	case boss.FromHealth:
		return fmt.Sprintf("%s going under %g%% health", c.Target, c.Below)
	case boss.FromBossCast:
		edge := "start"
		if c.Ends {
			edge = "end"
		}
		return fmt.Sprintf("the %s of %s, its %s time in the pull", edge, c.Ability, ordinal(c.Nth))
	case boss.FromStage:
		if c.Visit > 1 {
			return fmt.Sprintf("the start of %s, the %s time the fight is in it", c.Stage, ordinal(c.Visit))
		}
		return "the start of " + c.Stage
	}
	return "something"
}

func ordinal(n int) string {
	switch n {
	case 1:
		return "first"
	case 2:
		return "second"
	case 3:
		return "third"
	}
	return strconv.Itoa(n) + "th"
}

func (l *Look) linesUpWith(_ context.Context, in linesIn) (any, error) {
	ps, err := l.ws.pulls(in.Pulls)
	if err != nil {
		return nil, err
	}
	if in.Nth < 1 {
		return nil, errors.New("nth counts from 1")
	}
	u := boss.LinesUpWith(sums(ps), in.Spell, in.Nth, l.cooldownOf(in.Spell, 0))
	out := linesOut{Pulls: u.Pulls, Cues: []cueOut{}}
	for _, c := range u.Cues {
		out.Cues = append(out.Cues, cueOut{Follows: follows(c, in.Spell), After: sec(c.After), Within: sec(c.Within), Pulls: c.Pulls})
	}
	if len(u.Cues) > 1 && u.Cues[0].Within.Round(100*time.Millisecond) == u.Cues[1].Within.Round(100*time.Millisecond) {
		out.Note = "The first two cues are as tight as each other: nothing here can tell which one the player goes by."
	}
	if len(u.Cues) == 0 {
		out.Note = "Nothing lines up with that press in eight of ten of these pulls."
	}
	return out, nil
}

// --- replay ---

type avoidIn struct {
	Ability string   `json:"ability"`
	Stage   string   `json:"stage"`
	Lasts   *float64 `json:"lasts"`
}

type replayIn struct {
	Pulls   []string  `json:"pulls"`
	Spell   string    `json:"spell"`
	First   *float64  `json:"first"`
	Delay   *float64  `json:"delay"`
	Lasts   *float64  `json:"lasts"`
	Avoid   []avoidIn `json:"avoid"`
	Room    *float64  `json:"room"`
	HoldFor string    `json:"hold_for"`
}

type replayedPullOut struct {
	ID           string    `json:"id"`
	Pressed      []float64 `json:"pressed"`
	Plan         []float64 `json:"plan"`
	Finished     int       `json:"finished"`
	PlanFinished int       `json:"plan_finished"`
}

type momentOut struct {
	Which       int     `json:"which"`
	With        float64 `json:"with_a_use"`
	Without     float64 `json:"without"`
	AddsWith    float64 `json:"on_adds_with_a_use"`
	AddsWithout float64 `json:"on_adds_without"`
	YourWith    int     `json:"your_pulls_with_a_use"`
	YourWithout int     `json:"your_pulls_without"`
}

type onItOut struct {
	On        int `json:"on_such_a_moment"`
	Elsewhere int `json:"elsewhere"`
}

type replayOut struct {
	Cooldown     float64           `json:"cooldown"`
	Finished     int               `json:"finished"`
	PlanFinished int               `json:"plan_finished"`
	ValuedBy     string            `json:"valued_by"`
	Enough       bool              `json:"enough"`
	PerPull      *float64          `json:"plan_adds_per_pull"`
	Percent      *float64          `json:"plan_adds_percent_of_damage"`
	OneUse       *float64          `json:"one_use_adds,omitempty"`
	With         int               `json:"stretches_or_uses_with,omitempty"`
	Without      int               `json:"stretches_without,omitempty"`
	Moments      []momentOut       `json:"each_moment,omitempty"`
	Elsewhere    *float64          `json:"one_use_elsewhere_adds_seconds,omitempty"`
	UsesNow      *onItOut          `json:"uses_after_the_first_now,omitempty"`
	UsesPlan     *onItOut          `json:"uses_after_the_first_in_the_plan,omitempty"`
	StandIn      bool              `json:"partly_measured_in_better_players_kills,omitempty"`
	Pulls        []replayedPullOut `json:"pulls"`
}

func secs(ds []time.Duration) []float64 {
	out := make([]float64, len(ds))
	for i, d := range ds {
		out[i] = sec(d)
	}
	return out
}

func (l *Look) replay(ctx context.Context, in replayIn) (any, error) {
	mine, err := l.theirs(in.Pulls)
	if err != nil {
		return nil, err
	}
	facts := l.ws.facts()
	plan := boss.Instead{Spell: in.Spell, Delay: boss.DefaultDelay, Lasts: dur(opt(in.Lasts)), Room: dur(opt(in.Room)), HoldFor: in.HoldFor}
	if in.First != nil {
		plan.MovesFirst, plan.First = true, dur(*in.First)
	}
	if in.Delay != nil {
		plan.Delay = dur(*in.Delay)
	}
	for _, a := range in.Avoid {
		av := boss.Avoid{Ability: a.Ability, Lasts: dur(opt(a.Lasts)), Stage: a.Stage}
		if strings.EqualFold(strings.TrimSpace(a.Stage), "intermission") {
			av.Stage, av.IsIntermission = "", true
		}
		plan.Avoid = append(plan.Avoid, av)
	}
	cd := l.cooldownOf(in.Spell, plan.Lasts)
	if cd == 0 {
		return nil, fmt.Errorf("nobody pressed %s twice in one pull, so its cooldown can't be measured", in.Spell)
	}
	big := strings.EqualFold(in.Spell, facts.Cooldown.Name)
	if !big && in.HoldFor == "" {
		// A smaller spell is valued by what it does by itself, which is a
		// lookup into each of its uses.
		own := sums(mine)
		for _, u := range boss.OwnUses(own, in.Spell, facts) {
			d, err := l.c.logs.DamageBySpell(ctx, mine[u.Pull].Ref, warcraftlogs.DamageQuery{Span: u.Span})
			if err != nil {
				return nil, fmt.Errorf("what %s did by itself: %w", in.Spell, err)
			}
			plan.Itself = append(plan.Itself, d)
		}
	}
	r := boss.Replay(sums(mine), sums(l.ws.kills), plan, cd, facts)
	out := replayOut{Cooldown: sec(r.Cooldown), Finished: r.Finished, PlanFinished: r.PlanFinished, Enough: r.Enough, Pulls: []replayedPullOut{}}
	switch r.Valued {
	case boss.ByStretches:
		out.ValuedBy = "stretches with a use against stretches without"
	case boss.ByItself:
		out.ValuedBy = "what the spell does by itself, less the cast it takes the place of"
	case boss.ByMoments:
		out.ValuedBy = "each such moment with a use against the same moment without"
	}
	if r.Enough {
		out.PerPull, out.Percent = new(math.Round(r.PerPull)), new(round(r.Percent, 100))
		l.worth(round(r.Percent, 100))
		switch r.Valued {
		case boss.ByStretches, boss.ByItself:
			out.OneUse, out.With, out.Without = new(math.Round(r.OneUse)), r.With, r.Without
		case boss.ByMoments:
			for _, m := range r.Moments {
				out.Moments = append(out.Moments, momentOut{Which: m.Which, With: round(m.With, 10), Without: round(m.Without, 10),
					AddsWith: round(m.AddsWith, 10), AddsWithout: round(m.AddsWithout, 10), YourWith: m.YourWith, YourWithout: m.YourWithout})
			}
			out.Elsewhere = new(round(r.Elsewhere, 10))
			out.UsesNow = &onItOut{r.Now.On, r.Now.Elsewhere}
			out.UsesPlan = &onItOut{r.Plan.On, r.Plan.Elsewhere}
			out.StandIn = r.StandIn
		}
	}
	for i, p := range r.Pulls {
		out.Pulls = append(out.Pulls, replayedPullOut{ID: mine[i].id, Pressed: secs(p.Pressed), Plan: secs(p.Plan), Finished: p.Finished, PlanFinished: p.PlanFinished})
	}
	return out, nil
}

// --- quiet ---

type quietIn struct {
	Pulls        []string `json:"pulls"`
	Stage        string   `json:"stage"`
	Intermission bool     `json:"intermission"`
	Ability      string   `json:"ability"`
	Lasts        *float64 `json:"lasts"`
	From         *float64 `json:"from"`
	To           *float64 `json:"to"`
}

type quietOut struct {
	Enough   bool       `json:"enough"`
	Pulls    [2]int     `json:"pulls"`
	Share    [2]float64 `json:"percent_of_it_casting_nothing"`
	Extra    float64    `json:"extra_quiet_seconds_a_pull"`
	Costing  float64    `json:"of_it_where_better_players_deal_damage"`
	Unpriced float64    `json:"unpriced_seconds_a_pull"`
	Dealing  *float64   `json:"share_where_better_players_deal_damage,omitempty"`
	PerPull  *float64   `json:"costs_per_pull"`
	Percent  *float64   `json:"percent_of_damage"`
}

func (l *Look) quiet(_ context.Context, in quietIn) (any, error) {
	mine, err := l.theirs(in.Pulls)
	if err != nil {
		return nil, err
	}
	part := boss.Part{Stage: in.Stage, IsIntermission: in.Intermission, Ability: in.Ability, Lasts: dur(opt(in.Lasts)), From: dur(opt(in.From)), To: dur(opt(in.To))}
	q := boss.Quiet(sums(mine), sums(l.ws.kills), part)
	out := quietOut{Enough: q.Enough, Pulls: [2]int{q.Pulls.A, q.Pulls.B}}
	if q.Enough {
		out.Share = [2]float64{round(q.Share.A, 10), round(q.Share.B, 10)}
		out.Extra, out.Costing, out.Unpriced = sec(q.Extra), sec(q.Costing), sec(q.Unpriced)
		out.PerPull, out.Percent = new(math.Round(q.PerPull)), new(round(q.Percent, 100))
		l.worth(round(q.Percent, 100))
		if q.Extra > 0 {
			dealing := round(float64(q.Costing)/float64(q.Extra), 100)
			out.Dealing = new(dealing)
			l.mu.Lock()
			l.quiets = append(l.quiets, quieted{worth: round(q.Percent, 100), dealing: dealing})
			l.mu.Unlock()
		}
	}
	return out, nil
}

// --- compare ---

type markIn struct {
	ID string  `json:"id"`
	At float64 `json:"at"`
}

type compareIn struct {
	A       []markIn `json:"a"`
	B       []markIn `json:"b"`
	From    float64  `json:"from"`
	To      float64  `json:"to"`
	Targets string   `json:"targets"`
	Spell   string   `json:"spell"`
}

type sideCompared struct {
	Pulls  int     `json:"pulls"`
	Damage float64 `json:"damage"`
	Own    float64 `json:"in_seconds_of_their_own_average"`
	Uses   float64 `json:"uses"`
}

type beforeOut struct {
	Diff float64 `json:"a_minus_b"`
	Luck float64 `json:"chance_it_is_luck"`
}

type nightOut struct {
	Night int `json:"night"`
	A     int `json:"a"`
	B     int `json:"b"`
}

type compareOut struct {
	Enough     bool         `json:"enough"`
	A          sideCompared `json:"a"`
	B          sideCompared `json:"b"`
	Diff       float64      `json:"a_minus_b"`
	Percent    float64      `json:"percent_of_b"`
	Luck       float64      `json:"chance_it_is_luck"`
	OwnDiff    float64      `json:"a_minus_b_in_seconds_of_their_own_average"`
	OwnPercent float64      `json:"that_is_percent_of_a_pull_of_b"`
	OwnLuck    float64      `json:"chance_that_is_luck"`
	Before     *beforeOut   `json:"just_before,omitempty"`
	ByNight    []nightOut   `json:"by_night,omitempty"`
	LeftOut    int          `json:"left_out"`
	Unfair     []string     `json:"unfair_because"`
}

// unfairWords says each reason a comparison is less than fair.
var unfairWords = map[boss.Unfair]string{
	boss.FewPulls:        "fewer than four pulls on a side",
	boss.UnequalUses:     "the two sides used the cooldown unequally often in the stretch, so part of the difference is one use falling just inside or outside it",
	boss.DifferedBefore:  "the two sides already differed just before the stretch",
	boss.OneNightOneSide: "a night's pulls are all on one side, so this may be one night against another",
}

func (l *Look) marks(in []markIn) ([]boss.Mark, error) {
	out := make([]boss.Mark, 0, len(in))
	for _, m := range in {
		ps, err := l.ws.pulls([]string{m.ID})
		if err != nil {
			return nil, err
		}
		out = append(out, boss.Mark{Pull: &ps[0].Pull, At: dur(m.At)})
	}
	return out, nil
}

func (l *Look) compare(_ context.Context, in compareIn) (any, error) {
	a, err := l.marks(in.A)
	if err != nil {
		return nil, err
	}
	b, err := l.marks(in.B)
	if err != nil {
		return nil, err
	}
	targets := boss.Targets(in.Targets)
	if strings.EqualFold(in.Targets, "all") {
		targets = boss.AllTargets
	}
	c := boss.Compare(a, b, boss.Stretch{From: dur(in.From), To: dur(in.To), Targets: targets, Spell: in.Spell}, l.ws.facts())
	out := compareOut{Enough: c.Enough, LeftOut: c.LeftOut, Unfair: []string{}}
	for _, u := range c.Unfair {
		out.Unfair = append(out.Unfair, unfairWords[u])
	}
	if !c.Enough {
		return out, nil
	}
	side := func(s boss.Side) sideCompared {
		return sideCompared{Pulls: s.Pulls, Damage: math.Round(s.Damage), Own: round(s.Own, 100), Uses: round(s.Uses, 100)}
	}
	out.A, out.B = side(c.A), side(c.B)
	out.Diff, out.Percent, out.Luck = math.Round(c.Diff), round(c.Percent, 100), round(c.Luck, 10)
	out.OwnDiff, out.OwnPercent, out.OwnLuck = round(c.OwnDiff, 100), round(c.OwnPercent, 100), round(c.OwnLuck, 10)
	l.worth(out.Percent)
	l.worth(out.OwnPercent)
	if c.Before != nil {
		out.Before = &beforeOut{Diff: math.Round(c.Before.Diff), Luck: round(c.Before.Luck, 10)}
	}
	for _, n := range c.ByNight {
		out.ByNight = append(out.ByNight, nightOut(n))
	}
	return out, nil
}

// --- lookups ---

type spanIn struct {
	From *float64 `json:"from"`
	To   *float64 `json:"to"`
}

func (s spanIn) span() warcraftlogs.Span {
	return warcraftlogs.Span{From: dur(opt(s.From)), To: dur(opt(s.To))}
}

// each runs a lookup on every pull named, a few at a time, and keeps their
// order. One pull's events are read once, whole, and cut up in the client.
func each[T any](ctx context.Context, l *Look, ids []string, f func(context.Context, *pull) (T, error)) ([]T, error) {
	ps, err := l.ws.pulls(ids)
	if err != nil {
		return nil, err
	}
	out := make([]T, len(ps))
	errs := make([]error, len(ps))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, p := range ps {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			out[i], errs[i] = f(ctx, p)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

type hitsIn struct {
	Pulls []string `json:"pulls"`
	spanIn
}

type hitsOut struct {
	ID   string   `json:"id"`
	Hits [][6]any `json:"hits"`
}

func (l *Look) hitsTaken(ctx context.Context, in hitsIn) (any, error) {
	return each(ctx, l, in.Pulls, func(ctx context.Context, p *pull) (hitsOut, error) {
		hits, err := l.c.logs.HitsTaken(ctx, p.Ref, in.span())
		if err != nil {
			return hitsOut{}, err
		}
		out := hitsOut{ID: p.id, Hits: [][6]any{}}
		for _, h := range hits {
			out.Hits = append(out.Hits, [6]any{sec(h.From), sec(h.To), h.Ability, h.By, h.Count, math.Round(h.Total)})
		}
		return out, nil
	})
}

// auraKinds are the four kinds of aura, as the model names them.
var auraKinds = []string{"on enemies, their own", "put on enemies by the player", "put on the player by enemies", "on the player, from anyone"}

var auraOf = map[string]warcraftlogs.AuraKind{
	auraKinds[0]: warcraftlogs.EnemyAuras,
	auraKinds[1]: warcraftlogs.PlayerOnEnemies,
	auraKinds[2]: warcraftlogs.EnemiesOnPlayer,
	auraKinds[3]: warcraftlogs.PlayerBuffs,
}

type aurasIn struct {
	Pulls []string `json:"pulls"`
	What  string   `json:"what"`
	Names []string `json:"names"`
	spanIn
}

type aurasOut struct {
	ID    string   `json:"id"`
	Auras [][5]any `json:"auras"`
}

func (l *Look) auras(ctx context.Context, in aurasIn) (any, error) {
	kind, ok := auraOf[in.What]
	if !ok {
		return nil, fmt.Errorf("what is one of %q", auraKinds)
	}
	return each(ctx, l, in.Pulls, func(ctx context.Context, p *pull) (aurasOut, error) {
		as, err := l.c.logs.Auras(ctx, p.Ref, kind, in.span(), in.Names...)
		if err != nil {
			return aurasOut{}, err
		}
		out := aurasOut{ID: p.id, Auras: [][5]any{}}
		for _, a := range as {
			out.Auras = append(out.Auras, [5]any{sec(a.From), sec(a.To), a.Ability, a.On, a.By})
		}
		return out, nil
	})
}

type positionsIn struct {
	Pulls []string `json:"pulls"`
	From  float64  `json:"from"`
	To    float64  `json:"to"`
	Every *float64 `json:"every"`
}

type positionsOut struct {
	ID    string   `json:"id"`
	Spots [][4]any `json:"spots"`
}

// maxPositions is the longest stretch positions are given for at once: two
// seconds a spot for several actors is a long list.
const maxPositions = 240 * time.Second

func (l *Look) positions(ctx context.Context, in positionsIn) (any, error) {
	from, to := dur(in.From), dur(in.To)
	if to <= from || to-from > maxPositions {
		return nil, fmt.Errorf("to must be after from, and at most %d seconds later", int(maxPositions.Seconds()))
	}
	every := cmp.Or(dur(opt(in.Every)), 2*time.Second)
	return each(ctx, l, in.Pulls, func(ctx context.Context, p *pull) (positionsOut, error) {
		spots, err := l.c.logs.Positions(ctx, p.Ref, warcraftlogs.Span{From: from, To: to}, every)
		if err != nil {
			return positionsOut{}, err
		}
		out := positionsOut{ID: p.id, Spots: [][4]any{}}
		for _, s := range spots {
			out.Spots = append(out.Spots, [4]any{sec(s.At), s.Who, round(s.X, 10), round(s.Y, 10)})
		}
		return out, nil
	})
}

type damageIn struct {
	Pulls       []string `json:"pulls"`
	Target      string   `json:"target"`
	HealthBelow *float64 `json:"health_below"`
	HealthAbove *float64 `json:"health_above"`
	spanIn
}

type spellDamageOut struct {
	Spell   string         `json:"spell"`
	Hits    int            `json:"hits"`
	Ticks   int            `json:"ticks"`
	Crits   int            `json:"crits"`
	Total   float64        `json:"total"`
	Targets map[string]int `json:"targets"`
}

type damageOut struct {
	ID     string           `json:"id"`
	Spells []spellDamageOut `json:"spells"`
}

func (l *Look) damageBySpell(ctx context.Context, in damageIn) (any, error) {
	q := warcraftlogs.DamageQuery{Span: in.span(), Target: in.Target, HealthBelow: opt(in.HealthBelow), HealthAbove: opt(in.HealthAbove)}
	return each(ctx, l, in.Pulls, func(ctx context.Context, p *pull) (damageOut, error) {
		ds, err := l.c.logs.DamageBySpell(ctx, p.Ref, q)
		if err != nil {
			return damageOut{}, err
		}
		out := damageOut{ID: p.id, Spells: []spellDamageOut{}}
		for _, d := range ds {
			out.Spells = append(out.Spells, spellDamageOut{Spell: d.Spell, Hits: d.Hits, Ticks: d.Ticks, Crits: d.Crits, Total: math.Round(d.Total), Targets: d.Targets})
		}
		return out, nil
	})
}

type raidIn struct {
	Pulls  []string `json:"pulls"`
	Spells []string `json:"spells"`
}

type raidOut struct {
	ID        string       `json:"id"`
	Bloodlust [][2]float64 `json:"bloodlust"`
	Died      [][2]any     `json:"raiders_died"`
	Casts     [][3]any     `json:"casts"`
}

func (l *Look) raid(ctx context.Context, in raidIn) (any, error) {
	return each(ctx, l, in.Pulls, func(ctx context.Context, p *pull) (raidOut, error) {
		r, err := l.c.logs.Raid(ctx, p.Ref, in.Spells...)
		if err != nil {
			return raidOut{}, err
		}
		out := raidOut{ID: p.id, Bloodlust: [][2]float64{}, Died: [][2]any{}, Casts: [][3]any{}}
		for _, s := range r.Bloodlust {
			out.Bloodlust = append(out.Bloodlust, [2]float64{sec(s.From), sec(s.To)})
		}
		for _, d := range r.Deaths {
			out.Died = append(out.Died, [2]any{sec(d.At), d.Who})
		}
		for _, c := range r.Casts {
			out.Casts = append(out.Casts, [3]any{sec(c.At), c.Spell, c.By})
		}
		return out, nil
	})
}

type buildsIn struct {
	Pulls []string `json:"pulls"`
}

type trinketOut struct {
	Name      string `json:"name"`
	ItemLevel int    `json:"item_level"`
	Text      string `json:"text"`
}

type statsOut struct {
	Intellect   int `json:"intellect"`
	Crit        int `json:"crit"`
	Haste       int `json:"haste"`
	Mastery     int `json:"mastery"`
	Versatility int `json:"versatility"`
}

type buildOut struct {
	ID        string       `json:"id"`
	Known     bool         `json:"known"`
	ItemLevel float64      `json:"item_level,omitempty"`
	Stats     *statsOut    `json:"stats,omitempty"`
	Talents   []string     `json:"talents,omitempty"`
	Trinkets  []trinketOut `json:"trinkets,omitempty"`
}

func (l *Look) builds(ctx context.Context, in buildsIn) (any, error) {
	return each(ctx, l, in.Pulls, func(ctx context.Context, p *pull) (buildOut, error) {
		b, err := l.c.logs.Build(ctx, p.Ref)
		if err != nil {
			return buildOut{}, err
		}
		out := buildOut{ID: p.id}
		if b == nil {
			// The logger started after the pull began.
			return out, nil
		}
		out.Known, out.ItemLevel = true, round(b.ItemLevel, 10)
		out.Stats = &statsOut{b.Intellect, b.Crit, b.Haste, b.Mastery, b.Versatility}
		for _, t := range b.Talents {
			if k, ok := l.ws.know.Talent(t.ID); ok {
				name := k.Name
				if t.Rank > 1 {
					name += fmt.Sprintf(" (rank %d)", t.Rank)
				}
				out.Talents = append(out.Talents, name)
			}
		}
		for _, it := range b.Trinkets {
			t := trinketOut{Name: "item " + strconv.Itoa(it.ID), ItemLevel: it.ItemLevel, Text: "Its text could not be read today."}
			if l.c.texts != nil {
				if x, err := l.c.texts.Item(ctx, it.ID, it.ItemLevel); err == nil {
					t.Name, t.Text = x.Name, x.Text
				}
			}
			out.Trinkets = append(out.Trinkets, t)
		}
		return out, nil
	})
}

type spellTextIn struct {
	Spells []string `json:"spells"`
}

type spellTextOut struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Text     string `json:"text"`
	WhileOn  string `json:"while_on_someone,omitempty"`
	Mentions []int  `json:"mentions,omitempty"`
}

// maxTexts is how many texts one call reads: the service is asked one at a
// time, 400 ms apart.
const maxTexts = 40

func (l *Look) spellText(ctx context.Context, in spellTextIn) (any, error) {
	if len(in.Spells) == 0 || len(in.Spells) > maxTexts {
		return nil, fmt.Errorf("give 1 to %d spells", maxTexts)
	}
	if l.c.texts == nil {
		return nil, errors.New("spell texts can't be read in this look")
	}
	var out []any
	for _, s := range in.Spells {
		id, ok := l.spellID(s)
		if !ok {
			out = append(out, map[string]string{"asked": s, "error": "no spell, talent or ability by that name is in these pulls or the talents; give its id"})
			continue
		}
		t, err := l.c.texts.Spell(ctx, id, l.ws.tooltipDifficulty())
		if err != nil {
			out = append(out, map[string]string{"asked": s, "error": "its text could not be read"})
			continue
		}
		out = append(out, spellTextOut{ID: id, Name: t.Name, Text: t.Text, WhileOn: t.Buff, Mentions: t.Mentions})
	}
	return out, nil
}

// spellID finds a spell by its id, or by its name among the pulls' spells,
// the boss's abilities and the spec's talents.
func (l *Look) spellID(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if id, err := strconv.Atoi(s); err == nil && id > 0 {
		return id, true
	}
	if id, ok := l.ws.spells[strings.ToLower(s)]; ok && id > 0 {
		return id, true
	}
	for _, id := range slices.Sorted(maps.Keys(l.ws.know.Talents)) {
		if t := l.ws.know.Talents[id]; strings.EqualFold(t.Name, s) && t.Spell != 0 {
			return t.Spell, true
		}
	}
	return 0, false
}
