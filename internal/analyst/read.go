package analyst

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"wowinsight/internal/boss"
	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
)

// The two ways a look has nothing to look at. Each is said on the page, and
// nothing was sent to Claude.
var (
	// ErrNoPulls is a player with no pulls on the boss that could be read.
	ErrNoPulls = errors.New("analyst: no pulls of the player's on this boss could be read")
	// ErrNoKills is a boss nobody with the player's job has a kill of that
	// could be read, on either difficulty.
	ErrNoKills = errors.New("analyst: no better player's kill of this boss could be read")
)

// pull is one pull with the id the model calls it by: "kill-3" for a better
// player's kill, "me-12" for the player's own. The ids are ours, and hand_in
// refuses an answer that uses them.
type pull struct {
	id string
	boss.Pull
	// date is the night's date, and n which pull of that night it was, from
	// 1; for a kill n is its place among the kills read.
	date string
	n    int
}

// workspace is everything one look has at hand.
type workspace struct {
	ask  Ask
	know knowledge.Knowledge
	// bossName is the boss as the game names it, and difficulty the one the
	// kills are from, which may be heroic standing in for Mythic.
	bossName   string
	difficulty int
	kills      []*pull
	mine       []*pull
	byID       map[string]*pull
	// earlier is how many kills are from the rankings before the current
	// ones, nights how many nights the player's pulls are from.
	earlier, nights int
	// roster is the names and codes of the player's own reports, which
	// nothing sent may hold. Not their servers: see guarded.
	roster guarded
	// spells names every spell and boss ability seen in the pulls by its id.
	spells map[string]int
}

func (w *workspace) all() []*pull { return slices.Concat(w.kills, w.mine) }

// pulls resolves the ids a function was given.
func (w *workspace) pulls(ids []string) ([]*pull, error) {
	if len(ids) == 0 {
		return nil, errors.New("no pulls were named; ids look like kill-1 or me-1")
	}
	out := make([]*pull, 0, len(ids))
	for _, id := range ids {
		p, ok := w.byID[strings.TrimSpace(id)]
		if !ok {
			return nil, fmt.Errorf("there is no pull %q; ids look like kill-1 or me-1", id)
		}
		out = append(out, p)
	}
	return out, nil
}

// sums is the pulls as internal/boss takes them.
func sums(ps []*pull) []boss.Pull {
	out := make([]boss.Pull, len(ps))
	for i, p := range ps {
		out[i] = p.Pull
	}
	return out
}

func (w *workspace) facts() knowledge.Coaching { return w.know.Coaching }

// read fetches what a look starts from: better players' kills and, for a
// Night, the player's latest nights and the roster of their reports.
func (l *Look) read(ctx context.Context) error {
	a := l.Ask
	know, _ := knowledge.Lookup(knowledge.SpecID{Class: a.Class, Spec: a.Spec})
	w := &workspace{ask: a, know: know, byID: map[string]*pull{}, spells: map[string]int{}}
	l.ws = w

	player := ""
	if a.Kind == Night {
		if err := l.readNights(ctx, w, &player); err != nil {
			return err
		}
	}
	if err := l.readKills(ctx, w, player); err != nil {
		return err
	}
	if w.bossName == "" {
		w.bossName = l.bossName(ctx)
	}
	for _, p := range w.all() {
		w.byID[p.id] = p
		for _, c := range p.Casts {
			w.spells[strings.ToLower(c.Name)] = cmp.Or(w.spells[strings.ToLower(c.Name)], c.AbilityID)
		}
		for _, b := range p.BossCasts {
			w.spells[strings.ToLower(b.Name)] = cmp.Or(w.spells[strings.ToLower(b.Name)], b.AbilityID)
		}
	}
	return nil
}

// readKills reads better players' kills as the boss page does: twelve, and
// twice as many where they start on different bosses, since half of twelve
// is too few for either start; heroic ones stand in while Mythic has too few.
func (l *Look) readKills(ctx context.Context, w *workspace, player string) error {
	read := func(difficulty, size int) (*warcraftlogs.KillSet, error) {
		return l.c.logs.Kills(ctx, warcraftlogs.KillQuery{
			Encounter: w.ask.Encounter, Difficulty: difficulty,
			Class: w.ask.Class, Spec: w.ask.Spec, Size: size, Player: player,
		}, w.know)
	}
	l.step("Reading better players' kills")
	difficulty := w.ask.Difficulty
	set, err := read(difficulty, warcraftlogs.DefaultKills)
	if err != nil {
		return fmt.Errorf("better players' kills: %w", err)
	}
	if len(set.Kills) < warcraftlogs.MinKills && difficulty == warcraftlogs.DifficultyMythic {
		l.step("Too few Mythic kills: reading heroic ones instead")
		heroic, err := read(warcraftlogs.DifficultyHeroic, warcraftlogs.DefaultKills)
		if err == nil && len(heroic.Kills) > len(set.Kills) {
			set, difficulty = heroic, warcraftlogs.DifficultyHeroic
		}
	}
	if len(boss.BuildPlan(set.Kills, w.know.Coaching).Jobs) > 1 {
		l.step("Better players start on different bosses: reading twice as many kills")
		if more, err := read(difficulty, 2*warcraftlogs.DefaultKills); err == nil {
			set = more
		}
	}
	w.difficulty = difficulty
	for i, k := range set.Kills {
		w.kills = append(w.kills, &pull{id: fmt.Sprintf("kill-%d", i+1), Pull: boss.FromKill(k), n: i + 1})
		if k.EarlierPatch {
			w.earlier++
		}
	}
	if len(w.kills) == 0 {
		return ErrNoKills
	}
	return nil
}

// readNights finds the player's latest nights from the report they pasted,
// reads their pulls, oldest night first, and the roster of every report they
// are in.
func (l *Look) readNights(ctx context.Context, w *workspace, player *string) error {
	a := w.ask
	l.step("Finding your latest nights on this boss")
	found, err := l.c.logs.Nights(ctx, warcraftlogs.NightsQuery{Code: a.Code, ActorID: a.Actor, Encounter: a.Encounter, Difficulty: a.Difficulty})
	if err != nil {
		return fmt.Errorf("the player's nights: %w", err)
	}
	nights := slices.Clone(found.Nights)
	slices.SortFunc(nights, func(x, y warcraftlogs.Night) int { return x.Start.Compare(y.Start) })
	seen := map[string]bool{}
	for i, night := range nights {
		date := night.Start.Format(time.DateOnly)
		l.step("Reading your night of " + date)
		pulls, err := l.c.logs.NightPulls(ctx, night, w.know)
		if err != nil {
			return fmt.Errorf("the player's night of %s: %w", date, err)
		}
		for k, p := range pulls {
			w.mine = append(w.mine, &pull{id: "me-" + strconv.Itoa(len(w.mine)+1), Pull: boss.FromNight(p, i+1), date: date, n: k + 1})
		}
		w.nights++
		for _, at := range night.Pulls {
			if seen[at.Code] {
				continue
			}
			seen[at.Code] = true
			if err := l.readRoster(ctx, w, at, player); err != nil {
				return err
			}
		}
	}
	if len(w.mine) == 0 {
		return ErrNoPulls
	}
	return nil
}

// readRoster reads who was in one of the player's reports, once a report. The
// names stay in memory: they are what nothing sent may hold.
func (l *Look) readRoster(ctx context.Context, w *workspace, at warcraftlogs.PullAt, player *string) error {
	d, err := l.c.logs.FightDetail(ctx, at.Code, at.FightID)
	if err != nil {
		return fmt.Errorf("who was in the player's report: %w", err)
	}
	w.roster.add(at.Code)
	for _, p := range d.Players {
		w.roster.add(p.Name)
		if p.ActorID == at.ActorID && *player == "" {
			*player = p.Name
		}
	}
	if w.bossName == "" {
		w.bossName = d.Fight.Name
	}
	return nil
}

// bossName is the boss's name from the list of raids, which is kept for a
// day, and a stand-in when the boss is not in it.
func (l *Look) bossName(ctx context.Context) string {
	raids, err := l.c.logs.Raids(ctx)
	if err == nil {
		for _, r := range raids {
			for _, b := range r.Bosses {
				if b.ID == l.Ask.Encounter {
					return b.Name
				}
			}
		}
	}
	return "this boss"
}

// difficultyName is a difficulty as a player says it.
func difficultyName(d int) string {
	switch d {
	case warcraftlogs.DifficultyMythic:
		return "Mythic"
	case warcraftlogs.DifficultyHeroic:
		return "heroic"
	}
	return "normal"
}
