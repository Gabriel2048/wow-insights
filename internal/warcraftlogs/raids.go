package warcraftlogs

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

// Raid is one raid Warcraft Logs keeps rankings for.
type Raid struct {
	ID   int
	Name string
	// Frozen says its rankings are closed: its season is over, or has not
	// started.
	Frozen bool
	// Bosses are in the order Warcraft Logs lists them.
	Bosses []Boss
}

// Boss is one encounter of a raid.
type Boss struct {
	ID   int
	Name string
}

const (
	// The difficulties a plan is made for, by Warcraft Logs' own numbers.
	DifficultyHeroic = 4
	DifficultyMythic = 5
)

// notRaids are in the names of zones that are listed like a raid and are none
// a player raids in: the test realms', whose bosses have no rankings, and whole
// raids timed as if they were one boss.
var notRaids = []string{"(PTR)", "(Beta)", "Complete Raid"}

type raidsResponse struct {
	WorldData struct {
		Expansions []struct {
			Zones []struct {
				ID           int    `json:"id"`
				Name         string `json:"name"`
				Frozen       bool   `json:"frozen"`
				Encounters   []Boss `json:"encounters"`
				Difficulties []struct {
					ID int `json:"id"`
				} `json:"difficulties"`
			} `json:"zones"`
		} `json:"expansions"`
	} `json:"worldData"`
}

// Raids lists every raid with a Mythic difficulty, the newest first, for about
// five points. A new raid is in it as soon as Warcraft Logs has it, with no
// change to this code.
func (c *Client) Raids(ctx context.Context) ([]Raid, error) {
	var data raidsResponse
	if err := c.query(ctx, raidsOp, map[string]any{}, &data); err != nil {
		return nil, err
	}
	var raids []Raid
	for _, expansion := range data.WorldData.Expansions {
		for _, z := range expansion.Zones {
			mythic := false
			for _, d := range z.Difficulties {
				mythic = mythic || d.ID == DifficultyMythic
			}
			if !mythic || slices.ContainsFunc(notRaids, func(s string) bool { return strings.Contains(z.Name, s) }) {
				continue
			}
			raids = append(raids, Raid{ID: z.ID, Name: z.Name, Frozen: z.Frozen, Bosses: z.Encounters})
		}
	}
	// Zones are numbered as they are added, and the API lists them in no order.
	slices.SortFunc(raids, func(a, b Raid) int { return cmp.Compare(b.ID, a.ID) })
	return raids, nil
}

// CurrentRaid is the raid people are in now: the newest one whose rankings are
// open, passing over the single bosses that get a zone of their own. raids are
// newest first, as Raids returns them.
func CurrentRaid(raids []Raid) (Raid, bool) {
	i := slices.IndexFunc(raids, func(r Raid) bool { return !r.Frozen && len(r.Bosses) > 1 })
	if i < 0 {
		return Raid{}, false
	}
	return raids[i], true
}

// FindBoss looks an encounter up by its id, in any season.
func FindBoss(raids []Raid, id int) (Boss, bool) {
	for _, r := range raids {
		for _, b := range r.Bosses {
			if b.ID == id {
				return b, true
			}
		}
	}
	return Boss{}, false
}
