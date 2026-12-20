package warcraftlogs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"wowinsight/internal/knowledge"
)

// A plan for a boss comes from better players' kills of it (#100): the best of
// the same spec on that boss and difficulty, whatever their item level. A Peer
// is not enough for one — it has no targets, no boss casts, no stages and no
// boss health — so this reads more of each pull, for about five points instead
// of one.
//
// The rule cohort.go sets holds here too: **nothing that leaves this package
// can name the player behind a kill.** Names and report codes stay in
// rankedPeer. The strings a BossPull does carry are the game's own, for
// spells, NPCs and stages, and a target is only ever named by finding it among
// the report's NPCs, so a raid-mate a spell landed on stays nameless.

// BossPull is one player's pull of a boss with what comparing pulls needs.
// It cannot name anyone, and must never gain a field that could.
type BossPull struct {
	// Ref is how the lookups find this pull again. It can be kept and handed
	// back, and read by nothing outside this package.
	Ref      PullRef
	Duration time.Duration
	Killed   bool
	// LostAt is when a wipe was lost for the player: their death, a quarter of
	// the raid being dead, or else its end. Zero for a kill.
	LostAt time.Duration
	// Stages is empty for the bosses that have none, which is several a season.
	Stages    []Phase
	Casts     []Cast
	BossCasts []BossCast
	Pauses    []Pause
	// GCD says whether Pauses could be worked out at all: no pauses, and
	// pauses nobody could measure, are both an empty list.
	GCD GCDModel
	// Damage is the player's damage over time, one entry per target.
	Damage []TargetDamage
	// Health is the boss's health where the spec's ShowsHealth spell landed.
	// Empty for a spec with no coaching facts.
	Health []HealthPoint
}

// TargetDamage is what a player did to one target over a pull. NPCs that share
// a name are one target.
type TargetDamage struct {
	Target string
	IsBoss bool
	DPS    *DPSGraph
}

// HealthPoint is how much health a boss had left at one moment. Target says
// which boss, for a fight with more than one.
type HealthPoint struct {
	Offset  time.Duration
	Target  string
	Percent float64
}

// Kill is one better player's kill of a boss.
type Kill struct {
	BossPull
	// Rank is the kill's place on the rankings it was found on, from 1.
	Rank int
	// EarlierPatch marks a kill from the rankings before the current ones,
	// where ranks start again from 1.
	EarlierPatch bool
}

// KillSet is the kills that could be read, and how many could not.
type KillSet struct {
	// Kills are best first: the current rankings in order, then the earlier
	// ones, whose damage was done in other gear and is not comparable.
	Kills []Kill
	// Skipped is how many were private, archived or incomplete. Each was
	// replaced by the next one down while there was one.
	Skipped int
}

// KillQuery says whose kills to read.
type KillQuery struct {
	Encounter  int
	Difficulty int
	Class      string // as Warcraft Logs spells it: "Mage", "DeathKnight"
	Spec       string // "Fire", "BeastMastery"
	// Size is how many kills to read.
	Size int
	// Player is the character the kills are compared with, so that no kill of
	// theirs is among them. Empty when there is none, as before a first pull.
	// It goes by name alone, whatever the realm: the API spells realms more
	// than one way, and missing a namesake's kill costs nothing while
	// comparing a player with themselves would be wrong.
	Player string
}

const (
	// DefaultKills is how many better players a plan is made from.
	DefaultKills = 12
	// MinKills is the fewest a plan can be made from. With fewer on the
	// current rankings — they start empty on patch day — the rankings before
	// them are read too.
	MinKills = 8
	// killTries bounds how far down the rankings unreadable kills are
	// replaced, as a multiple of Size, so a page of private reports cannot
	// spend the hour's budget.
	killTries = 2
)

// rankedPage is one rankings page and the partition before the one it shows.
type rankedPage struct {
	rows []rankedPeer
	// before is the id of the previous partition; zero when there is none.
	before int
}

// killSource is what reading kills needs. Like cohortSource, the Client
// answers it from the API and the Cache from memory.
type killSource interface {
	// killRankings is the top page in one partition; zero is the current one.
	killRankings(ctx context.Context, q KillQuery, partition int) (rankedPage, error)
	killPull(ctx context.Context, r rankedPeer, know knowledge.Knowledge) (*BossPull, error)
}

// Kills reads better players' kills of a boss from the API. know is the spec's
// tables; a spec with no coaching facts still gets everything but Health.
func (c *Client) Kills(ctx context.Context, q KillQuery, know knowledge.Knowledge) (*KillSet, error) {
	return readKills(ctx, c, q, know)
}

func readKills(ctx context.Context, src killSource, q KillQuery, know knowledge.Knowledge) (*KillSet, error) {
	if q.Encounter == 0 || q.Difficulty == 0 || q.Class == "" || q.Spec == "" || q.Size <= 0 {
		return nil, errors.New("warcraftlogs: reading kills needs an encounter, a difficulty, a class, a spec and a size")
	}
	set := &KillSet{}
	page, err := src.killRankings(ctx, q, 0)
	if err != nil {
		return nil, err
	}
	// Whoever is already in the set is not read again from earlier rankings:
	// a plan counts players, and the same one twice is one opinion.
	read := map[string]bool{}
	if err := set.readPage(ctx, src, page.rows, false, read, q, know); err != nil {
		return nil, err
	}
	if len(set.Kills) < min(MinKills, q.Size) && page.before != 0 {
		page, err := src.killRankings(ctx, q, page.before)
		if err != nil {
			return nil, err
		}
		if err := set.readPage(ctx, src, page.rows, true, read, q, know); err != nil {
			return nil, err
		}
	}
	return set, nil
}

// readPage reads down one rankings page until the set is full, replacing a
// kill that cannot be read with the next one.
func (s *KillSet) readPage(ctx context.Context, src killSource, rows []rankedPeer, earlier bool, read map[string]bool, q KillQuery, know knowledge.Knowledge) error {
	var queue []rankedPeer
	for _, r := range rows {
		if !strings.EqualFold(r.ref.Name, q.Player) && !read[strings.ToLower(r.ref.Name)] {
			queue = append(queue, r)
		}
	}
	queue = queue[:min(len(queue), killTries*q.Size)]
	for len(queue) > 0 && len(s.Kills) < q.Size {
		n := min(q.Size-len(s.Kills), len(queue))
		batch := queue[:n]
		queue = queue[n:]
		pulls, errs := fetchEach(ctx, batch, func(ctx context.Context, r rankedPeer) (*BossPull, error) {
			return src.killPull(ctx, r, know)
		})
		for i, r := range batch {
			switch {
			case errs[i] == nil:
				s.Kills = append(s.Kills, Kill{BossPull: *pulls[i], Rank: r.rank, EarlierPatch: earlier})
				read[strings.ToLower(r.ref.Name)] = true
			case unreadable(errs[i]):
				s.Skipped++
			default:
				return errs[i]
			}
		}
	}
	return nil
}

func (c *Client) killRankings(ctx context.Context, q KillQuery, partition int) (rankedPage, error) {
	return c.rankings(ctx, q.rankingsKey(partition))
}

// rankingsKey is the page the kills come from: every item level at once.
func (q KillQuery) rankingsKey(partition int) rankingsKey {
	return rankingsKey{
		encounter: q.Encounter, difficulty: q.Difficulty,
		class: q.Class, spec: q.Spec, page: 1, partition: partition,
	}
}

type killResponse struct {
	ReportData struct {
		Report *pullReport `json:"report"`
	} `json:"reportData"`
}

// pullReport is what a BossPull is built from.
type pullReport struct {
	Casts     eventPage        `json:"casts"`
	BossCasts eventPage        `json:"bossCasts"`
	Damage    dpsGraphResponse `json:"damage"`
	Health    healthPage       `json:"health"`
	Fights    []struct {
		fightPhases
		StartTime float64 `json:"startTime"`
		EndTime   float64 `json:"endTime"`
	} `json:"fights"`
	Phases     []encounterPhases `json:"phases"`
	MasterData masterData        `json:"masterData"`
}

type healthPage struct {
	Data              []healthEvent `json:"data"`
	NextPageTimestamp *float64      `json:"nextPageTimestamp"`
}

// cut reports whether any stream had more than its one page.
func (r *pullReport) cut() bool {
	return r.Casts.NextPageTimestamp != nil || r.BossCasts.NextPageTimestamp != nil || r.Health.NextPageTimestamp != nil
}

// healthEvent is a hit with the health of whoever ResourceActor says: 1 is the
// player who cast it, 2 the target.
type healthEvent struct {
	event
	ResourceActor int     `json:"resourceActor"`
	HitPoints     float64 `json:"hitPoints"`
	MaxHitPoints  float64 `json:"maxHitPoints"`
}

// resourceOfTarget is the ResourceActor of a hit carrying its target's health.
const resourceOfTarget = 2

func (c *Client) killPull(ctx context.Context, r rankedPeer, know knowledge.Knowledge) (*BossPull, error) {
	name := nameFilter(r.ref.Name)
	start := float64(r.start.Milliseconds())
	vars := map[string]any{
		"code": r.ref.Code, "id": r.ref.Fight, "filter": name,
		// The graph needs the pull's own times: without them it covers the
		// whole report, at one point every 45 seconds.
		"start": start, "end": start + float64(r.duration.Milliseconds()),
		"withHealth": false,
	}
	if id := know.Coaching.ShowsHealth.ID; id != 0 {
		vars["withHealth"], vars["health"] = true, fmt.Sprintf("%s and ability.id = %d", name, id)
	}
	var data killResponse
	err := c.query(ctx, killOp, vars, &data)
	report := data.ReportData.Report
	switch {
	case archived(err):
		return nil, fmt.Errorf("%w: a better player's report is archived", ErrReportNotFound)
	case report == nil:
		return nil, notFound(err, "a better player's report")
	case err != nil:
		return nil, err
	case len(report.Fights) == 0, len(report.Casts.Data) == 0, report.cut(), !oneCaster(report.Casts.Data):
		// Half a kill would be read as a player who stopped pressing, and two
		// raiders with one name as a player who pressed everything twice.
		return nil, errPeerMissing
	}
	pulled := report.Fights[0]
	fight := Fight{ID: r.ref.Fight, StartTime: pulled.StartTime, EndTime: pulled.EndTime}
	pull := buildBossPull(report, fight, know)
	pull.Killed = true
	// The filter went by name; the report knows them by the id their casts
	// carry, which oneCaster has just found to be one.
	pull.Ref = refOf(r.ref.Code, r.ref.Fight, report.Casts.Data[0].SourceID, pulled.StartTime, pulled.EndTime)
	return pull, nil
}

// oneCaster reports whether every cast came from one actor. The filter goes by
// name, and two raiders from different realms can share one.
func oneCaster(casts []event) bool {
	return !slices.ContainsFunc(casts, func(e event) bool { return e.SourceID != casts[0].SourceID })
}

// buildBossPull runs the builders a page's Timeline is made with over one
// pull, so both are read the same way.
func buildBossPull(report *pullReport, fight Fight, know knowledge.Knowledge) *BossPull {
	names, npcs := report.MasterData.names(), report.MasterData.npcsByID()
	pull := &BossPull{Duration: fight.Duration()}
	pull.Casts = buildCasts(report.Casts.Data, fight, names, nil, know)
	nameTargets(pull.Casts, npcs)
	pull.Pauses, pull.GCD = buildPauses(pull.Casts, fight, know)
	pull.BossCasts = buildBossCasts(report.BossCasts.Data, npcs, names, fight)
	if len(report.Fights) > 0 {
		pull.Stages = phasesOf(report.Fights[0].fightPhases, report.Phases, fight)
	}
	pull.Damage = damageByTarget(report.Damage, npcs, fight)
	pull.Health = bossHealth(report.Health.Data, npcs, fight)
	return pull
}

// damageByTarget splits a graph asked for by target into one curve each, in
// the order the API lists them. A series whose id is not an NPC's is the total
// or a mind-controlled player, and neither is a target.
func damageByTarget(response dpsGraphResponse, npcs map[int]Actor, fight Fight) []TargetDamage {
	var order []Actor
	byName := map[string]dpsGraphResponse{}
	for _, s := range response.Data.Series {
		id, _ := s.ID.(float64) // the total's id is the word "Total"
		npc, ok := npcs[int(id)]
		if !ok || npc.ID <= 0 {
			continue
		}
		one, seen := byName[npc.Name]
		if !seen {
			order = append(order, npc)
		}
		one.Data.Series = append(one.Data.Series, s)
		byName[npc.Name] = one
	}
	var damage []TargetDamage
	for _, npc := range order {
		if graph := buildDPS(byName[npc.Name], fight); graph != nil {
			damage = append(damage, TargetDamage{Target: npc.Name, IsBoss: npc.SubType == bossSubType, DPS: graph})
		}
	}
	return damage
}

// bossHealth reads the boss's health off the hits that carry it.
func bossHealth(events []healthEvent, npcs map[int]Actor, fight Fight) []HealthPoint {
	var points []HealthPoint
	for _, e := range events {
		npc, ok := npcs[e.TargetID]
		if !ok || npc.ID <= 0 || npc.SubType != bossSubType || e.ResourceActor != resourceOfTarget || e.MaxHitPoints <= 0 {
			continue
		}
		points = append(points, HealthPoint{
			Offset:  time.Duration(e.Timestamp-fight.StartTime) * time.Millisecond,
			Target:  npc.Name,
			Percent: 100 * e.HitPoints / e.MaxHitPoints,
		})
	}
	slices.SortStableFunc(points, func(a, b HealthPoint) int { return cmp.Compare(a.Offset, b.Offset) })
	return points
}
