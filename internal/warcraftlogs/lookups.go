package warcraftlogs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The lookups go into one pull further than a BossPull does (#118): what hit
// the player, what was on whom, where the player and the bosses stood, what
// each spell did, what the raid did, and the player's gear and talents. The
// coach asks them about a job before it blames a pause, and it can only do that
// when it sees the orbs that hit the player and where the boss went.
//
// Two rules shape all of it.
//
// **A pull's events of one kind are read once, whole, and cut up here.** Each
// lookup reads the streams it needs for the whole pull, builds this package's
// own view of them, and cuts that to the stretch it was asked about. The Cache
// keeps the view, never the response, so a second question about the same pull
// costs nothing: asking the API again for every stretch used 2,700 points in an
// hour in the proof of concept.
//
// **No raider's name leaves this package.** The player is ThePlayer, another
// raider is named by class, a pet is a pet, and only the game's own names —
// spells, NPCs — are written as they are. A player's name is read from the
// report for one thing, the filter that finds what they put on enemies, and
// goes no further than the request.

// PullRef names one player's pull of a boss so that it can be looked into
// again. Other packages keep it and hand it back; they cannot read it, because
// it holds a report code, which can be someone else's. It is comparable, and
// the zero value names no pull.
type PullRef struct {
	code  string
	fight int
	// actor is the player in that report.
	actor int
	// start and end are the pull's times in the report's own milliseconds,
	// which every event is stamped with.
	start, end float64
}

// IsZero reports whether the ref names no pull, as for one that was built
// without the lookups in mind.
func (r PullRef) IsZero() bool { return r.code == "" }

// String hides what the ref holds, so that printing a BossPull with %v cannot
// spell out a report code.
func (r PullRef) String() string {
	if r.IsZero() {
		return "no pull"
	}
	return "a pull"
}

// GoString hides it from %#v too.
func (r PullRef) GoString() string { return "warcraftlogs.PullRef{" + r.String() + "}" }

func (r PullRef) duration() time.Duration { return offsetOf(r.end, r) }

func offsetOf(ts float64, r PullRef) time.Duration {
	return time.Duration(ts-r.start) * time.Millisecond
}

// Span is a stretch of a pull, counted from its start. A zero To is the end of
// the pull, so the zero Span is all of it.
type Span struct {
	From, To time.Duration
}

func (s Span) end(r PullRef) time.Duration {
	if s.To == 0 {
		return r.duration()
	}
	return s.To
}

// holds reports whether a moment is inside the span.
func (s Span) holds(at time.Duration, r PullRef) bool { return at >= s.From && at <= s.end(r) }

// meets reports whether a stretch from..to overlaps the span.
func (s Span) meets(from, to time.Duration, r PullRef) bool { return to >= s.From && from <= s.end(r) }

// How the lookups name who did something, beside the game's names for NPCs.
const (
	// ThePlayer is the player whose pull it is.
	ThePlayer = "the player"
	// TheEnvironment is damage nobody dealt: a fall, a pool on the ground.
	TheEnvironment = "the environment"
	// Unknown is an actor the report does not list, such as a pet.
	Unknown = "unknown"
)

// aRaider names another raider by class and nothing else.
func aRaider(class string) string {
	return "a raider (" + cmp.Or(class, unknownClass) + ")"
}

// pullNames is what the ids in one pull stand for. It holds names of players,
// so it never leaves the package; who() is what turns an id into a word that
// may.
type pullNames struct {
	abilities map[int]string
	players   map[int]Actor
	npcs      map[int]Actor
}

func namesOf(m masterData) *pullNames {
	n := &pullNames{abilities: m.names(), players: map[int]Actor{}, npcs: map[int]Actor{}}
	for _, a := range m.Actors {
		n.players[a.ID] = a
	}
	for _, a := range m.NPCs {
		n.npcs[a.ID] = a
	}
	return n
}

func (n *pullNames) ability(id int) string {
	if name := n.abilities[id]; name != "" {
		return name
	}
	return "Spell " + strconv.Itoa(id)
}

// who names an actor the way a lookup may: the player, a raider by class, or
// an NPC by the game's name, numbered when several share it.
func (n *pullNames) who(id, instance int, r PullRef) string {
	if id == r.actor {
		return ThePlayer
	}
	if id < 0 {
		return TheEnvironment
	}
	if p, ok := n.players[id]; ok {
		return aRaider(p.SubType)
	}
	npc, ok := n.npcs[id]
	switch {
	case !ok:
		return Unknown
	case instance > 1:
		return npc.Name + " " + strconv.Itoa(instance)
	}
	return npc.Name
}

// lookEvent is one event with everything a lookup reads off it.
type lookEvent struct {
	Timestamp      float64 `json:"timestamp"`
	Type           string  `json:"type"`
	SourceID       int     `json:"sourceID"`
	TargetID       int     `json:"targetID"`
	TargetInstance int     `json:"targetInstance"`
	AbilityGameID  int     `json:"abilityGameID"`
	Amount         float64 `json:"amount"`
	Absorbed       float64 `json:"absorbed"`
	HitType        int     `json:"hitType"`
	Tick           bool    `json:"tick"`
	// With includeResources: whose resources and place the event carries, 1
	// for its source and 2 for its target, and those.
	ResourceActor int     `json:"resourceActor"`
	HitPoints     float64 `json:"hitPoints"`
	MaxHitPoints  float64 `json:"maxHitPoints"`
	X             float64 `json:"x"`
	Y             float64 `json:"y"`

	// Only a combatantinfo event has these.
	Gear []struct {
		ID        int `json:"id"`
		ItemLevel int `json:"itemLevel"`
	} `json:"gear"`
	TalentTree []struct {
		ID   int `json:"id"`
		Rank int `json:"rank"`
	} `json:"talentTree"`
	Intellect   int `json:"intellect"`
	Crit        int `json:"critSpell"`
	Haste       int `json:"hasteSpell"`
	Mastery     int `json:"mastery"`
	Versatility int `json:"versatilityDamageDone"`
}

// hitCrit is the hitType of a critical hit.
const hitCrit = 2

// stream is one kind of a pull's events. own streams are the player's, by
// their actor id: for an aura, the API calls the one who has it the source.
type stream struct {
	kind, side string
	own        bool
	// byPlayer filters by the player's name, for what they put on enemies,
	// which an actor id cannot ask for.
	byPlayer  bool
	filter    string
	resources bool
}

var (
	takenStream   = stream{kind: "DamageTaken", side: "Friendlies", own: true}
	buffsStream   = stream{kind: "Buffs", side: "Friendlies", own: true}
	debuffsStream = stream{kind: "Debuffs", side: "Friendlies", own: true}
	enemyBuffs    = stream{kind: "Buffs", side: "Enemies"}
	appliedStream = stream{kind: "Debuffs", side: "Enemies", byPlayer: true}
	dealtStream   = stream{kind: "DamageDone", side: "Friendlies", own: true, resources: true}
	// The player's own place rides on their casts.
	movesStream = stream{kind: "Casts", side: "Friendlies", own: true, resources: true}
	// A boss's place is read off the tanks' hits on it, who hit it all the
	// time. A filter on the target being a boss finds nothing; the hits are cut
	// to the bosses here, by the target's sub-type.
	tanksStream     = stream{kind: "DamageDone", side: "Friendlies", filter: `source.role = "tank"`, resources: true}
	deathsStream    = stream{kind: "Deaths", side: "Friendlies"}
	raidCastsStream = stream{kind: "Casts", side: "Friendlies", filter: `type = "cast"`}
	combatantStream = stream{kind: "CombatantInfo", side: "Friendlies", own: true}
)

// lookupSource is what the lookups need. Like killSource, the Client answers it
// from the API and the Cache from memory. Every method gives the whole pull;
// the lookups cut it.
type lookupSource interface {
	pullNames(ctx context.Context, r PullRef) (*pullNames, error)
	// The rest are handed the names, so that they are read once however many
	// streams need them.
	taken(ctx context.Context, r PullRef, n *pullNames) ([]takenHit, error)
	auras(ctx context.Context, r PullRef, n *pullNames, kind AuraKind) ([]Aura, error)
	spots(ctx context.Context, r PullRef, n *pullNames) ([]Spot, error)
	dealt(ctx context.Context, r PullRef, n *pullNames) ([]dealtHit, error)
	deaths(ctx context.Context, r PullRef, n *pullNames) ([]Death, error)
	raidCasts(ctx context.Context, r PullRef, n *pullNames) ([]RaidCast, error)
	build(ctx context.Context, r PullRef) (*Build, error)
}

// errNoPull is a lookup asked about a ref that names no pull.
var errNoPull = errors.New("warcraftlogs: the lookup was given no pull")

// --- Hits taken ---

// Hit is what hit the player: one ability from one source, its hits less than
// hitGap apart taken together, because a pool ticks every second.
type Hit struct {
	From, To  time.Duration
	AbilityID int
	Ability   string
	By        string
	Count     int
	// Total is the damage, absorbed included.
	Total float64
}

// hitGap is how far apart two hits of one ability can be and still be one row.
const hitGap = 3 * time.Second

type takenHit struct {
	at        time.Duration
	abilityID int
	ability   string
	by        string
	amount    float64
}

func buildTaken(events []lookEvent, n *pullNames, r PullRef) []takenHit {
	var hits []takenHit
	for _, e := range events {
		if e.Type != "damage" || e.TargetID != r.actor {
			continue
		}
		hits = append(hits, takenHit{
			at: offsetOf(e.Timestamp, r), abilityID: e.AbilityGameID, ability: n.ability(e.AbilityGameID),
			by: n.who(e.SourceID, 0, r), amount: e.Amount + e.Absorbed,
		})
	}
	slices.SortStableFunc(hits, func(a, b takenHit) int { return cmp.Compare(a.at, b.at) })
	return hits
}

// HitsTaken is what hit the player during a stretch of a pull, first hit first.
func (c *Client) HitsTaken(ctx context.Context, r PullRef, s Span) ([]Hit, error) {
	return hitsTaken(ctx, c, r, s)
}

func hitsTaken(ctx context.Context, src lookupSource, r PullRef, s Span) ([]Hit, error) {
	if r.IsZero() {
		return nil, errNoPull
	}
	n, err := src.pullNames(ctx, r)
	if err != nil {
		return nil, err
	}
	all, err := src.taken(ctx, r, n)
	if err != nil {
		return nil, err
	}
	type key struct {
		ability int
		by      string
	}
	rows := []Hit{}
	open := map[key]int{}
	for _, h := range all {
		if !s.holds(h.at, r) {
			continue
		}
		k := key{h.abilityID, h.by}
		i, ok := open[k]
		if !ok || h.at-rows[i].To > hitGap {
			rows = append(rows, Hit{From: h.at, To: h.at, AbilityID: h.abilityID, Ability: h.ability, By: h.by})
			i = len(rows) - 1
			open[k] = i
		}
		rows[i].To, rows[i].Count, rows[i].Total = h.at, rows[i].Count+1, rows[i].Total+h.amount
	}
	return rows, nil
}

// --- Auras ---

// AuraKind says which auras to look at.
type AuraKind int

// The four kinds of aura a lookup reads.
const (
	// EnemyAuras are enemies' own buffs: a shield, an immunity, a boss
	// empowering itself.
	EnemyAuras AuraKind = iota
	// PlayerOnEnemies are the debuffs the player put on enemies.
	PlayerOnEnemies
	// EnemiesOnPlayer are the debuffs on the player.
	EnemiesOnPlayer
	// PlayerBuffs are the buffs on the player, whoever cast them.
	PlayerBuffs
)

func (k AuraKind) stream() (stream, bool) {
	switch k {
	case EnemyAuras:
		return enemyBuffs, true
	case PlayerOnEnemies:
		return appliedStream, true
	case EnemiesOnPlayer:
		return debuffsStream, true
	case PlayerBuffs:
		return buffsStream, true
	}
	return stream{}, false
}

// Aura is one aura on someone, from when until when. One that was there when
// the pull began, and was taken off during it, starts at zero; one still there
// at the end ends with the pull.
type Aura struct {
	From, To  time.Duration
	AbilityID int
	Ability   string
	On, By    string
}

// sameApply is how close two applications of one aura are taken as one: the
// log writes some of them twice.
const sameApply = 100 * time.Millisecond

func buildAuras(events []lookEvent, n *pullNames, r PullRef, kind AuraKind) []Aura {
	type key struct{ ability, target, instance int }
	auras := []Aura{}
	open := map[key]int{}
	for _, e := range events {
		if kind == PlayerOnEnemies && e.SourceID != r.actor {
			continue
		}
		k, at := key{e.AbilityGameID, e.TargetID, e.TargetInstance}, offsetOf(e.Timestamp, r)
		switch e.Type {
		case "applybuff", "applydebuff":
			if i, ok := open[k]; ok && at-auras[i].From < sameApply {
				continue
			}
			open[k] = len(auras)
			auras = append(auras, Aura{
				From: at, To: r.duration(), AbilityID: e.AbilityGameID, Ability: n.ability(e.AbilityGameID),
				On: n.who(e.TargetID, e.TargetInstance, r), By: n.who(e.SourceID, 0, r),
			})
		case "removebuff", "removedebuff":
			if i, ok := open[k]; ok {
				auras[i].To = at
				delete(open, k)
				continue
			}
			auras = append(auras, Aura{
				From: 0, To: at, AbilityID: e.AbilityGameID, Ability: n.ability(e.AbilityGameID),
				On: n.who(e.TargetID, e.TargetInstance, r), By: n.who(e.SourceID, 0, r),
			})
		}
	}
	slices.SortStableFunc(auras, func(a, b Aura) int { return cmp.Compare(a.From, b.From) })
	return auras
}

// Auras is the auras of one kind that were up during a stretch of a pull. names
// keeps only those with one of the names, case aside; none keeps every one.
func (c *Client) Auras(ctx context.Context, r PullRef, kind AuraKind, s Span, names ...string) ([]Aura, error) {
	return auras(ctx, c, r, kind, s, names)
}

func auras(ctx context.Context, src lookupSource, r PullRef, kind AuraKind, s Span, names []string) ([]Aura, error) {
	if r.IsZero() {
		return nil, errNoPull
	}
	if _, ok := kind.stream(); !ok {
		return nil, fmt.Errorf("warcraftlogs: no kind of aura %d", kind)
	}
	n, err := src.pullNames(ctx, r)
	if err != nil {
		return nil, err
	}
	all, err := src.auras(ctx, r, n, kind)
	if err != nil {
		return nil, err
	}
	out := []Aura{}
	for _, a := range all {
		if s.meets(a.From, a.To, r) && named(a.Ability, a.AbilityID, names) {
			out = append(out, a)
		}
	}
	return out, nil
}

// named reports whether a spell is one of names, by its name or its id. An
// empty list names every spell.
func named(ability string, id int, names []string) bool {
	return len(names) == 0 || slices.ContainsFunc(names, func(n string) bool {
		n = strings.TrimSpace(n)
		return strings.EqualFold(n, ability) || n == strconv.Itoa(id)
	})
}

// --- Positions ---

// Spot is where someone stood at one moment, in yards on the map's own axes.
type Spot struct {
	At   time.Duration
	Who  string
	X, Y float64
}

// resourceOfSource is the ResourceActor of an event carrying its source's
// place, as resourceOfTarget is of one carrying its target's.
const resourceOfSource = 1

// yardsPerUnit turns the log's map units into yards.
const yardsPerUnit = 0.01

func buildSpots(moves, tanks []lookEvent, n *pullNames, r PullRef) []Spot {
	spots := []Spot{}
	add := func(e lookEvent, who string) {
		if e.X == 0 && e.Y == 0 {
			return
		}
		spots = append(spots, Spot{At: offsetOf(e.Timestamp, r), Who: who, X: e.X * yardsPerUnit, Y: e.Y * yardsPerUnit})
	}
	for _, e := range moves {
		if e.ResourceActor == resourceOfSource && e.SourceID == r.actor {
			add(e, ThePlayer)
		}
	}
	for _, e := range tanks {
		if npc, ok := n.npcs[e.TargetID]; ok && npc.SubType == bossSubType && e.ResourceActor == resourceOfTarget {
			add(e, n.who(e.TargetID, e.TargetInstance, r))
		}
	}
	slices.SortStableFunc(spots, func(a, b Spot) int { return cmp.Compare(a.At, b.At) })
	return spots
}

// Positions is where the player and the bosses stood during a stretch of a
// pull. every keeps at most one spot of each per that much time; zero keeps
// every one the log has.
func (c *Client) Positions(ctx context.Context, r PullRef, s Span, every time.Duration) ([]Spot, error) {
	return positions(ctx, c, r, s, every)
}

func positions(ctx context.Context, src lookupSource, r PullRef, s Span, every time.Duration) ([]Spot, error) {
	if r.IsZero() {
		return nil, errNoPull
	}
	n, err := src.pullNames(ctx, r)
	if err != nil {
		return nil, err
	}
	all, err := src.spots(ctx, r, n)
	if err != nil {
		return nil, err
	}
	out := []Spot{}
	last := map[string]time.Duration{}
	for _, p := range all {
		if !s.holds(p.At, r) {
			continue
		}
		if at, seen := last[p.Who]; seen && p.At-at < every {
			continue
		}
		last[p.Who] = p.At
		out = append(out, p)
	}
	return out, nil
}

// --- Damage by spell ---

// DamageQuery says which of the player's damage to add up.
type DamageQuery struct {
	Span
	// Target keeps only hits on one target, by the name a lookup gives it:
	// "Ula'tek", or "Ula'tek 2" for one of several.
	Target string
	// HealthBelow and HealthAbove keep only hits on a target whose health, in
	// percent, was below or at least that. A hit that does not say its
	// target's health is left out when either is set. Zero is no limit.
	HealthBelow, HealthAbove float64
}

// SpellDamage is what one of the player's spells did.
type SpellDamage struct {
	AbilityID int
	Spell     string
	Hits      int
	Ticks     int
	Crits     int
	// Total is the damage, absorbed included.
	Total float64
	// Targets is how often it hit each target.
	Targets map[string]int
}

type dealtHit struct {
	at        time.Duration
	abilityID int
	spell     string
	target    string
	base      string // the target's name without its number
	tick      bool
	crit      bool
	amount    float64
	// health is the target's health in percent, or -1 when the hit does not
	// say.
	health float64
}

func buildDealt(events []lookEvent, n *pullNames, r PullRef) []dealtHit {
	var hits []dealtHit
	for _, e := range events {
		if e.Type != "damage" || e.SourceID != r.actor {
			continue
		}
		h := dealtHit{
			at: offsetOf(e.Timestamp, r), abilityID: e.AbilityGameID, spell: n.ability(e.AbilityGameID),
			target: n.who(e.TargetID, e.TargetInstance, r), base: n.who(e.TargetID, 0, r),
			tick: e.Tick, crit: e.HitType == hitCrit, amount: e.Amount + e.Absorbed, health: -1,
		}
		if e.ResourceActor == resourceOfTarget && e.MaxHitPoints > 0 {
			h.health = 100 * e.HitPoints / e.MaxHitPoints
		}
		hits = append(hits, h)
	}
	return hits
}

// DamageBySpell adds up the player's damage by spell, the most first.
func (c *Client) DamageBySpell(ctx context.Context, r PullRef, q DamageQuery) ([]SpellDamage, error) {
	return damageBySpell(ctx, c, r, q)
}

func damageBySpell(ctx context.Context, src lookupSource, r PullRef, q DamageQuery) ([]SpellDamage, error) {
	if r.IsZero() {
		return nil, errNoPull
	}
	n, err := src.pullNames(ctx, r)
	if err != nil {
		return nil, err
	}
	all, err := src.dealt(ctx, r, n)
	if err != nil {
		return nil, err
	}
	by := map[int]*SpellDamage{}
	for _, h := range all {
		switch {
		case !q.holds(h.at, r):
			continue
		case q.Target != "" && !strings.EqualFold(q.Target, h.target) && !strings.EqualFold(q.Target, h.base):
			continue
		case (q.HealthBelow > 0 || q.HealthAbove > 0) && h.health < 0:
			continue
		case q.HealthBelow > 0 && h.health >= q.HealthBelow:
			continue
		case q.HealthAbove > 0 && h.health < q.HealthAbove:
			continue
		}
		s := by[h.abilityID]
		if s == nil {
			s = &SpellDamage{AbilityID: h.abilityID, Spell: h.spell, Targets: map[string]int{}}
			by[h.abilityID] = s
		}
		if h.tick {
			s.Ticks++
		} else {
			s.Hits++
		}
		if h.crit {
			s.Crits++
		}
		s.Total += h.amount
		s.Targets[h.target]++
	}
	out := []SpellDamage{}
	for _, s := range by {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b SpellDamage) int {
		return cmp.Or(cmp.Compare(b.Total, a.Total), cmp.Compare(a.AbilityID, b.AbilityID))
	})
	return out, nil
}

// --- The raid ---

// RaidEvents is what the raid did around the player in one pull.
type RaidEvents struct {
	// Bloodlust is when the player had Bloodlust or anything like it.
	Bloodlust []Span
	// Deaths are the raiders' deaths, the player's among them.
	Deaths []Death
	// Casts are the casts of the spells asked about, by anyone in the raid.
	Casts []RaidCast
}

// Death is a raider dying.
type Death struct {
	At  time.Duration
	Who string
}

// RaidCast is one raider's cast.
type RaidCast struct {
	At        time.Duration
	AbilityID int
	Spell     string
	By        string
}

func buildDeaths(events []lookEvent, n *pullNames, r PullRef) []Death {
	deaths := []Death{}
	for _, e := range events {
		if _, raider := n.players[e.TargetID]; e.Type != "death" || !raider {
			continue
		}
		deaths = append(deaths, Death{At: offsetOf(e.Timestamp, r), Who: n.who(e.TargetID, 0, r)})
	}
	slices.SortStableFunc(deaths, func(a, b Death) int { return cmp.Compare(a.At, b.At) })
	return deaths
}

func buildRaidCasts(events []lookEvent, n *pullNames, r PullRef) []RaidCast {
	casts := []RaidCast{}
	for _, e := range events {
		if e.Type != "cast" {
			continue
		}
		casts = append(casts, RaidCast{At: offsetOf(e.Timestamp, r), AbilityID: e.AbilityGameID, Spell: n.ability(e.AbilityGameID), By: n.who(e.SourceID, 0, r)})
	}
	slices.SortStableFunc(casts, func(a, b RaidCast) int { return cmp.Compare(a.At, b.At) })
	return casts
}

// Raid is when the player had Bloodlust, when raiders died, and who cast the
// spells named, by name or id. With no spells the raid's casts are not read at
// all, which is the larger part of what this costs.
func (c *Client) Raid(ctx context.Context, r PullRef, spells ...string) (*RaidEvents, error) {
	return raid(ctx, c, r, spells)
}

func raid(ctx context.Context, src lookupSource, r PullRef, spells []string) (*RaidEvents, error) {
	if r.IsZero() {
		return nil, errNoPull
	}
	// Bloodlust is read off the player's buffs, which the auras read as well:
	// one stream, one read.
	n, err := src.pullNames(ctx, r)
	if err != nil {
		return nil, err
	}
	buffs, err := src.auras(ctx, r, n, PlayerBuffs)
	if err != nil {
		return nil, err
	}
	out := &RaidEvents{Bloodlust: []Span{}, Casts: []RaidCast{}}
	for _, a := range buffs {
		if a.On == ThePlayer && slices.Contains(lustAbilityIDs, a.AbilityID) {
			out.Bloodlust = append(out.Bloodlust, Span{From: a.From, To: a.To})
		}
	}
	if out.Deaths, err = src.deaths(ctx, r, n); err != nil {
		return nil, err
	}
	if len(spells) == 0 {
		return out, nil
	}
	casts, err := src.raidCasts(ctx, r, n)
	if err != nil {
		return nil, err
	}
	for _, c := range casts {
		if named(c.Spell, c.AbilityID, spells) {
			out.Casts = append(out.Casts, c)
		}
	}
	return out, nil
}

// --- The build ---

// Build is the player's gear, stats and talents as the pull began.
type Build struct {
	// ItemLevel is the average of what they wore, the shirt and the tabard
	// aside.
	ItemLevel float64
	// The stats, as ratings.
	Intellect, Crit, Haste, Mastery, Versatility int
	// Talents are the ids of the talent tree's entries they chose.
	Talents []Talent
	// Trinkets are the two trinkets they wore.
	Trinkets []Item
}

// Talent is one entry of the talent tree, and how many ranks of it were taken.
type Talent struct {
	ID, Rank int
}

// Item is one item and its item level.
type Item struct {
	ID, ItemLevel int
}

// The gear slots that matter here, as the log numbers them from zero.
const (
	slotShirt    = 3
	slotTabard   = 18
	slotTrinket1 = 12
	slotTrinket2 = 13
)

// buildOf reads the player's combatant info. It is nil when the log has none,
// which happens when the logger started after the pull.
func buildOf(events []lookEvent, r PullRef) *Build {
	i := slices.IndexFunc(events, func(e lookEvent) bool { return e.Type == "combatantinfo" && e.SourceID == r.actor })
	if i < 0 {
		return nil
	}
	e := events[i]
	b := &Build{Intellect: e.Intellect, Crit: e.Crit, Haste: e.Haste, Mastery: e.Mastery, Versatility: e.Versatility, Talents: []Talent{}, Trinkets: []Item{}}
	sum, worn := 0, 0
	for slot, g := range e.Gear {
		if g.ItemLevel > 1 && slot != slotShirt && slot != slotTabard {
			sum, worn = sum+g.ItemLevel, worn+1
		}
		if (slot == slotTrinket1 || slot == slotTrinket2) && g.ID != 0 {
			b.Trinkets = append(b.Trinkets, Item{ID: g.ID, ItemLevel: g.ItemLevel})
		}
	}
	if worn > 0 {
		b.ItemLevel = math.Round(10*float64(sum)/float64(worn)) / 10
	}
	for _, t := range e.TalentTree {
		b.Talents = append(b.Talents, Talent{ID: t.ID, Rank: t.Rank})
	}
	return b
}

// Build is the player's gear, stats and talents in one pull, or nil when the
// log does not say.
func (c *Client) Build(ctx context.Context, r PullRef) (*Build, error) {
	return readBuild(ctx, c, r)
}

func readBuild(ctx context.Context, src lookupSource, r PullRef) (*Build, error) {
	if r.IsZero() {
		return nil, errNoPull
	}
	return src.build(ctx, r)
}

// --- Reading from the API ---

func (c *Client) pullNames(ctx context.Context, r PullRef) (*pullNames, error) {
	master, err := c.wholeMasterData(ctx, r.code)
	if err != nil {
		return nil, err
	}
	return namesOf(master), nil
}

func (c *Client) taken(ctx context.Context, r PullRef, n *pullNames) ([]takenHit, error) {
	return readThen(ctx, c, r, n, takenStream, buildTaken)
}

func (c *Client) auras(ctx context.Context, r PullRef, n *pullNames, kind AuraKind) ([]Aura, error) {
	s, ok := kind.stream()
	if !ok {
		return nil, fmt.Errorf("warcraftlogs: no kind of aura %d", kind)
	}
	return readThen(ctx, c, r, n, s, func(events []lookEvent, n *pullNames, r PullRef) []Aura {
		return buildAuras(events, n, r, kind)
	})
}

func (c *Client) spots(ctx context.Context, r PullRef, n *pullNames) ([]Spot, error) {
	moves, err := c.pullEvents(ctx, r, movesStream, n)
	if err != nil {
		return nil, err
	}
	tanks, err := c.pullEvents(ctx, r, tanksStream, n)
	if err != nil {
		return nil, err
	}
	return buildSpots(moves, tanks, n, r), nil
}

func (c *Client) dealt(ctx context.Context, r PullRef, n *pullNames) ([]dealtHit, error) {
	return readThen(ctx, c, r, n, dealtStream, buildDealt)
}

func (c *Client) deaths(ctx context.Context, r PullRef, n *pullNames) ([]Death, error) {
	return readThen(ctx, c, r, n, deathsStream, buildDeaths)
}

func (c *Client) raidCasts(ctx context.Context, r PullRef, n *pullNames) ([]RaidCast, error) {
	return readThen(ctx, c, r, n, raidCastsStream, buildRaidCasts)
}

func (c *Client) build(ctx context.Context, r PullRef) (*Build, error) {
	events, err := c.pullEvents(ctx, r, combatantStream, nil)
	if err != nil {
		return nil, err
	}
	return buildOf(events, r), nil
}

// readThen reads one stream and builds it with the names.
func readThen[T any](ctx context.Context, c *Client, r PullRef, n *pullNames, s stream, build func([]lookEvent, *pullNames, PullRef) T) (T, error) {
	var zero T
	events, err := c.pullEvents(ctx, r, s, n)
	if err != nil {
		return zero, err
	}
	return build(events, n, r), nil
}

// pullEvents reads one stream of a pull to its end. n is needed only by a
// stream that goes by the player's name.
func (c *Client) pullEvents(ctx context.Context, r PullRef, s stream, n *pullNames) ([]lookEvent, error) {
	vars := map[string]any{
		"code": r.code, "id": r.fight, "kind": s.kind, "side": s.side,
		"start": r.start, "end": r.end,
	}
	if s.own {
		vars["source"] = r.actor
	}
	if s.resources {
		vars["resources"] = true
	}
	if s.filter != "" {
		vars["filter"] = s.filter
	}
	if s.byPlayer {
		player, ok := n.players[r.actor]
		if !ok || player.Name == "" {
			return nil, fmt.Errorf("%w: the report does not list the player", ErrUpstream)
		}
		vars["filter"] = nameFilter(player.Name)
	}
	var all []lookEvent
	for range maxEventPages {
		var data struct {
			ReportData struct {
				Report *struct {
					Events struct {
						Data              []lookEvent `json:"data"`
						NextPageTimestamp *float64    `json:"nextPageTimestamp"`
					} `json:"events"`
				} `json:"report"`
			} `json:"reportData"`
		}
		err := c.query(ctx, pullEventsOp, vars, &data)
		page := data.ReportData.Report
		switch {
		case archived(err):
			return nil, fmt.Errorf("%w: a looked-into report is archived", ErrReportNotFound)
		case page == nil:
			return nil, notFound(err, "a looked-into report")
		case err != nil:
			return nil, err
		}
		all = append(all, page.Events.Data...)
		next := page.Events.NextPageTimestamp
		if next == nil {
			return all, nil
		}
		if *next <= vars["start"].(float64) {
			return nil, fmt.Errorf("%w: a pull's events do not advance", ErrUpstream)
		}
		vars["start"] = *next
	}
	// Half a pull would read as a player nothing hit in its second half.
	return nil, fmt.Errorf("%w: a pull's events did not end after %d pages", ErrUpstream, maxEventPages)
}

// refOf makes the ref of a pull whose times are known.
func refOf(code string, fight, actor int, start, end float64) PullRef {
	return PullRef{code: code, fight: fight, actor: actor, start: start, end: end}
}
