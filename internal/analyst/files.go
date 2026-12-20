package analyst

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"wowinsight/internal/wowhead"
)

// The files are built field by field into these types, never by marshalling a
// warcraftlogs value: a field added upstream must not ride along to Claude
// unnoticed. Their order is the order the model reads them in.

type filePull struct {
	ID     string  `json:"id"`
	Night  string  `json:"night,omitempty"`
	Pull   int     `json:"pull,omitempty"`
	Length float64 `json:"length"`
	Killed bool    `json:"killed"`
	LostAt float64 `json:"lost_at,omitempty"`
	DiedAt float64 `json:"died_at,omitempty"`
	// EarlierPatch marks a kill from the rankings before the current ones.
	EarlierPatch bool        `json:"earlier_patch,omitempty"`
	Stages       []fileStage `json:"stages"`
	Casts        []fileCast  `json:"casts"`
	BossCasts    []fileBoss  `json:"boss_casts"`
	NotCasting   []fileSpan  `json:"not_casting"`
	// Measured is false when pauses could not be worked out at all, so an
	// empty not_casting says nothing.
	Measured   bool         `json:"not_casting_measured"`
	Damage     []fileDamage `json:"damage"`
	BossHealth []fileHealth `json:"boss_health"`
}

type fileStage struct {
	Name         string  `json:"name"`
	Start        float64 `json:"start"`
	End          float64 `json:"end"`
	Intermission bool    `json:"intermission,omitempty"`
}

type fileCast struct {
	Start        float64 `json:"start"`
	End          float64 `json:"end"`
	Spell        string  `json:"spell"`
	Target       string  `json:"target,omitempty"`
	TargetIsBoss bool    `json:"target_is_boss,omitempty"`
	Cancelled    bool    `json:"cancelled,omitempty"`
}

type fileBoss struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Ability string  `json:"ability"`
	By      string  `json:"by"`
	Count   int     `json:"count,omitempty"`
}

type fileSpan struct {
	From float64 `json:"from"`
	To   float64 `json:"to"`
}

type fileDamage struct {
	Target string       `json:"target"`
	IsBoss bool         `json:"is_boss"`
	Points [][2]float64 `json:"points"`
}

// fileHealth is [time, boss, percent].
type fileHealth [3]any

// fileText is what the game says about one ability.
type fileText struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Text        string `json:"text"`
	WhileOn     string `json:"while_on_someone,omitempty"`
	MentionedBy string `json:"mentioned_by,omitempty"`
}

// sec is a time as the files give it: seconds from the pull, to a hundredth.
func sec(d time.Duration) float64 { return math.Round(d.Seconds()*100) / 100 }

func round(x, to float64) float64 { return math.Round(x*to) / to }

func filePulls(ps []*pull, earlier func(*pull) bool) []filePull {
	out := make([]filePull, 0, len(ps))
	for _, p := range ps {
		f := filePull{
			ID: p.id, Length: sec(p.Duration), Killed: p.Killed,
			LostAt: sec(p.LostAt), DiedAt: sec(p.DiedAt), EarlierPatch: earlier(p),
			Measured:   p.GCD.Modelled,
			Stages:     []fileStage{},
			Casts:      []fileCast{},
			BossCasts:  []fileBoss{},
			NotCasting: []fileSpan{},
			Damage:     []fileDamage{},
			BossHealth: []fileHealth{},
		}
		if p.Own() {
			f.Night, f.Pull = p.date, p.n
		}
		for _, s := range p.Stages {
			f.Stages = append(f.Stages, fileStage{Name: s.Name, Start: sec(s.Start), End: sec(s.End), Intermission: s.IsIntermission})
		}
		for _, c := range p.Casts {
			f.Casts = append(f.Casts, fileCast{Start: sec(c.Offset), End: sec(c.End), Spell: c.Name, Target: c.Target, TargetIsBoss: c.TargetIsBoss, Cancelled: c.Cancelled})
		}
		for _, b := range p.BossCasts {
			x := fileBoss{Start: sec(b.Offset), End: sec(b.End), Ability: b.Name, By: b.Source}
			if b.Count > 1 {
				x.Count = b.Count
			}
			f.BossCasts = append(f.BossCasts, x)
		}
		for _, q := range p.Pauses {
			f.NotCasting = append(f.NotCasting, fileSpan{From: sec(q.Start), To: sec(q.End)})
		}
		for _, t := range p.Damage {
			d := fileDamage{Target: t.Target, IsBoss: t.IsBoss, Points: [][2]float64{}}
			if t.DPS != nil {
				for _, q := range t.DPS.Points {
					d.Points = append(d.Points, [2]float64{sec(q.Offset), math.Round(q.DPS)})
				}
			}
			f.Damage = append(f.Damage, d)
		}
		for _, h := range p.Health {
			f.BossHealth = append(f.BossHealth, fileHealth{sec(h.Offset), h.Target, round(h.Percent, 10)})
		}
		out = append(out, f)
	}
	return out
}

// file is one file of the workspace.
type file struct {
	name string
	body []byte
}

// files are what the workspace starts with, README first.
func (l *Look) files(texts []fileText, missing int) ([]file, error) {
	w := l.ws
	isEarlier := func(p *pull) bool { return false }
	earlier := map[*pull]bool{}
	if w.earlier > 0 {
		// The earlier patch's kills come last among the kills.
		for _, p := range w.kills[len(w.kills)-w.earlier:] {
			earlier[p] = true
		}
		isEarlier = func(p *pull) bool { return earlier[p] }
	}
	out := []file{{name: "README.md", body: []byte(l.readme(missing))}}
	add := func(name string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("writing %s: %w", name, err)
		}
		out = append(out, file{name: name, body: b})
		return nil
	}
	if err := add("kills.json", filePulls(w.kills, isEarlier)); err != nil {
		return nil, err
	}
	if len(w.mine) > 0 {
		if err := add("my_pulls.json", filePulls(w.mine, isEarlier)); err != nil {
			return nil, err
		}
	}
	if err := add("abilities.json", texts); err != nil {
		return nil, err
	}
	return out, nil
}

// abilityTexts reads what the game says about every boss ability in the
// pulls, and about the spells those texts name, which is often where the
// damage is. A text the service cannot give is counted, and the look goes on
// without it.
func (l *Look) abilityTexts(ctx context.Context) ([]fileText, int) {
	if l.c.texts == nil {
		return []fileText{}, 0
	}
	var ids []int
	names := map[int]string{}
	for _, p := range l.ws.all() {
		for _, b := range p.BossCasts {
			if b.AbilityID != 0 && !slices.Contains(ids, b.AbilityID) {
				ids = append(ids, b.AbilityID)
				names[b.AbilityID] = b.Name
			}
		}
	}
	slices.Sort(ids)
	l.step("Reading what the boss's abilities do")
	d := l.ws.tooltipDifficulty()
	out := []fileText{}
	missing := 0
	seen := map[int]bool{}
	var mentioned []fileText
	for _, id := range ids {
		t, err := l.c.texts.Spell(ctx, id, d)
		if err != nil {
			if !errors.Is(err, wowhead.ErrNotFound) {
				missing++
			}
			continue
		}
		seen[id] = true
		out = append(out, fileText{ID: id, Name: t.Name, Text: t.Text, WhileOn: t.Buff})
		for _, m := range t.Mentions {
			if seen[m] || slices.Contains(ids, m) {
				continue
			}
			seen[m] = true
			mt, err := l.c.texts.Spell(ctx, m, d)
			if err != nil {
				if !errors.Is(err, wowhead.ErrNotFound) {
					missing++
				}
				continue
			}
			mentioned = append(mentioned, fileText{ID: m, Name: mt.Name, Text: mt.Text, WhileOn: mt.Buff, MentionedBy: cmpName(t.Name, names[id])})
		}
	}
	return append(out, mentioned...), missing
}

func cmpName(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// tooltipDifficulty is the difficulty a text's numbers are for.
func (w *workspace) tooltipDifficulty() wowhead.Difficulty {
	if w.ask.Difficulty == 5 {
		return wowhead.Mythic
	}
	return wowhead.Heroic
}

// ownFields are the fields only the player's own pulls have.
const ownFields = "| `night`, `pull` | Which night, and which pull of that night |\n" +
	"| `lost_at` | When a wipe was lost for the player: their death, or a quarter of the raid dead. What happens after it says nothing about how they play |\n" +
	"| `died_at` | When the player first died, in a kill as well |\n"

// readme says what each file holds, and the spec's facts.
func (l *Look) readme(missing int) string {
	w := l.ws
	var mine, extra, note strings.Builder
	if len(w.mine) > 0 {
		fmt.Fprintf(&mine, "| `my_pulls.json` | The player's own pulls on this boss: %d over %d night(s), in the order they were played. Pulls under 30 seconds are left out. |\n", len(w.mine), w.nights)
		extra.WriteString(ownFields)
	}
	if w.difficulty != w.ask.Difficulty {
		fmt.Fprintf(&note, "\nThe kills are %s: there are too few %s kills yet, and heroic ones stand in for them.\n", difficultyName(w.difficulty), difficultyName(w.ask.Difficulty))
	}
	if w.earlier > 0 {
		fmt.Fprintf(&note, "\nThe last %d kills are from the rankings before the current ones (`earlier_patch`): their damage was done in other gear and is not comparable.\n", w.earlier)
	}
	if missing > 0 {
		fmt.Fprintf(&note, "\nThe texts of %d abilities could not be read today. `abilities.json` is without them.\n", missing)
	}
	return strings.NewReplacer(
		"{boss}", w.bossName, "{difficulty}", difficultyName(w.ask.Difficulty),
		"{kill_difficulty}", difficultyName(w.difficulty),
		"{n}", fmt.Sprint(len(w.kills)), "{spec}", specName(w.ask),
		"{mine}", mine.String(), "{extra}", extra.String(), "{note}", note.String(),
		"{facts}", factsText(w),
	).Replace(readmeText)
}

// specName is the spec as a player says it: "Fire Mage".
func specName(a Ask) string {
	return strings.TrimSpace(a.Spec + " " + a.Class)
}

// factsText is the spec's facts from internal/knowledge, the short list that
// no log can tell and is checked each season. A spec nobody has written facts
// for gets a sentence saying so, and the look goes on.
func factsText(w *workspace) string {
	c := w.know.Coaching
	if !c.Authored() {
		return "Nobody has written facts for this spec yet. Work out what you need from the kills, and look spells up.\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "- **%s** is the cooldown the specialization is played around. It lasts %s.\n", c.Cooldown.Name, seconds(c.Cooldown.Lasts))
	for _, r := range c.Ready {
		fmt.Fprintf(&b, "- **%s** belongs with %s, from %s before it to %s into it. %s\n", r.Name, c.Cooldown.Name, seconds(r.Before), seconds(r.After), r.Why)
	}
	for _, s := range c.Save {
		fmt.Fprintf(&b, "- **%s**: %s\n", s.Name, s.Why)
	}
	if len(c.Potions.Any) > 0 {
		var names []string
		for _, p := range c.Potions.Any {
			names = append(names, p.Name)
		}
		fmt.Fprintf(&b, "- **Damage potions**: %s. %s\n", strings.Join(names, ", "), c.Potions.Why)
	}
	if len(c.WhileMoving) > 0 {
		var names []string
		for _, p := range c.WhileMoving {
			names = append(names, p.Name)
		}
		fmt.Fprintf(&b, "- %s can be cast while walking.\n", strings.Join(names, " and "))
	}
	b.WriteString("- What a spell or a talent does, and which talents a player took, can be looked up.\n")
	return b.String()
}

// seconds is a duration as a sentence says it.
func seconds(d time.Duration) string {
	s := d.Seconds()
	if s == math.Trunc(s) {
		return fmt.Sprintf("%d seconds", int(s))
	}
	return fmt.Sprintf("%.1f seconds", s)
}
