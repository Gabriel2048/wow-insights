package warcraftlogs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"wowinsight/internal/knowledge"
)

// A player's habits on a boss show over nights, not in one pull (#100), and
// their nights are spread over many reports, logged by whoever in the raid had
// the logger on. This finds them, starting from the one report the player
// opened, and reads their pulls into the same BossPull a better player's kill
// is read into.
//
// The player's name and realm are needed for the search and stay in this file.
// What leaves the package carries report codes, because a page links back to
// the player's own pulls, and no name.

// NightsQuery says whose nights to find, on which boss.
type NightsQuery struct {
	// Code is the report the player opened, and ActorID who they are in it.
	Code    string
	ActorID int

	Encounter  int
	Difficulty int
	// Added are the codes of reports the player added by hand, because the
	// search missed them.
	Added []string
}

// Nights is a player's latest nights on a boss, newest first.
type Nights struct {
	Nights []Night
	// Searched is false when Warcraft Logs does not know the character, which
	// it can also be told to hide. Only the opened and the added reports were
	// looked into then.
	Searched bool
	// Skipped is how many of the reports the search found could not be read.
	Skipped int
	// Unusable are the added reports that gave nothing: private, archived, or
	// without the player on this boss and difficulty.
	Unusable []string
}

// Night is one raid evening on one boss at one difficulty, in the order it was
// played. Its pulls can be in more than one report.
type Night struct {
	Start time.Time
	Pulls []PullAt
}

// PullAt is where one finished pull of a player's is logged.
type PullAt struct {
	Code    string
	FightID int
	// ActorID is who the player is in that report. It differs between reports.
	ActorID int
	Start   time.Time
	Killed  bool

	fight   Fight
	raiders []int
}

// Duration is how long the pull lasted.
func (p PullAt) Duration() time.Duration { return p.fight.Duration() }

func (p PullAt) end() time.Time { return p.Start.Add(p.Duration()) }

// NightPull is one of the player's own pulls, and where it is logged.
type NightPull struct {
	BossPull
	At PullAt
	// DiedAt is when the player first died, in a kill as well as in a wipe;
	// zero when they did not.
	DiedAt time.Duration
}

const (
	// KeepNights is how many nights are read. Older ones cost as much and say
	// less about how the player plays now.
	KeepNights = 4
	// minPull is the shortest pull that counts. A shorter one was reset.
	minPull = 30 * time.Second
	// nightGap is what separates two nights: far longer than a raid's break,
	// far shorter than the time between two evenings.
	nightGap = 6 * time.Hour
	// cutShort is how much longer another raider's log of the same pull must
	// be to be read instead: a logger that started late has every time wrong.
	cutShort = 5 * time.Second
	// sameLength is how far two logs of one pull can differ in its length.
	sameLength = 150 * time.Millisecond
	// longestEvening is the longest report trusted to hold everything logged
	// while it ran. Longer ones cover several evenings, with the logger off
	// in between.
	longestEvening = 12 * time.Hour
	// maxEventPages bounds how many requests one night's events may take.
	maxEventPages = 10
	// maxRealmPages bounds a region's list; the largest has three.
	maxRealmPages = 10
)

// realm is one realm: as logs spell it, and as a character is looked up by it.
type realm struct{ name, slug string }

// character is who to search for. It is identity, and stays here.
type character struct{ name, realm, region string }

// reportSpan is a report the search found, and when it ran.
type reportSpan struct {
	code       string
	start, end time.Time
	zone       int
}

// covers reports whether o ran while r did: two raiders logging one evening.
func (r reportSpan) covers(o reportSpan) bool {
	const clocks = time.Minute // room for two raiders' clocks to differ
	return r.end.Sub(r.start) <= longestEvening &&
		!o.start.Before(r.start.Add(-clocks)) && !o.end.After(r.end.Add(clocks))
}

// bossReport is one report's pulls of a boss.
type bossReport struct {
	start, end time.Time
	zone       int
	regionID   int
	region     string
	fights     []bossFight
}

type bossFight struct {
	Fight
	inProgress bool
}

// nightSource is what finding and reading nights needs. Like killSource, the
// Client answers it from the API and the Cache from memory.
type nightSource interface {
	realms(ctx context.Context, regionID int) ([]realm, error)
	characterReports(ctx context.Context, who character) ([]reportSpan, error)
	bossFights(ctx context.Context, code string, encounter, difficulty int) (*bossReport, error)
	// raiders is everyone in a report. ended is when its last event was,
	// which says how long the answer can be kept.
	raiders(ctx context.Context, code string, ended time.Time) ([]Actor, error)
	// nightPulls reads pulls of one report, in the order given.
	nightPulls(ctx context.Context, pulls []PullAt, know knowledge.Knowledge) ([]*NightPull, error)
}

// Nights finds a player's latest nights on a boss.
func (c *Client) Nights(ctx context.Context, q NightsQuery) (*Nights, error) {
	return findNights(ctx, c, q)
}

// NightPulls reads every pull of a night, in the order they were played.
func (c *Client) NightPulls(ctx context.Context, n Night, know knowledge.Knowledge) ([]NightPull, error) {
	return readNight(ctx, c, n, know)
}

func findNights(ctx context.Context, src nightSource, q NightsQuery) (*Nights, error) {
	if q.Code == "" || q.ActorID == 0 || q.Encounter == 0 || q.Difficulty == 0 {
		return nil, errors.New("warcraftlogs: finding nights needs a report, a player, an encounter and a difficulty")
	}
	opened, err := src.bossFights(ctx, q.Code, q.Encounter, q.Difficulty)
	if err != nil {
		return nil, err
	}
	raiders, err := src.raiders(ctx, q.Code, opened.end)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(raiders, func(a Actor) bool { return a.ID == q.ActorID })
	if i < 0 {
		return nil, fmt.Errorf("warcraftlogs: no player %d in the report", q.ActorID)
	}
	player := raiders[i]

	found := &Nights{}
	// The reports somebody chose, whose nights are kept however old they are.
	chosen := []string{q.Code}
	pulls := opened.pullsOf(q.Code, q.ActorID)
	for _, code := range q.Added {
		if slices.Contains(chosen, code) {
			continue
		}
		_, more, err := pullsIn(ctx, src, code, player, q)
		if err != nil && !errors.Is(err, ErrReportNotFound) {
			return nil, err
		}
		if len(more) == 0 {
			found.Unusable = append(found.Unusable, code)
			continue
		}
		chosen = append(chosen, code)
		pulls = append(pulls, more...)
	}

	reports, err := otherReports(ctx, src, player, opened)
	switch {
	case errors.Is(err, errNoCharacter):
	case err != nil:
		return nil, err
	default:
		found.Searched = true
		reports = slices.DeleteFunc(reports, func(r reportSpan) bool {
			return r.zone != opened.zone || slices.Contains(chosen, r.code) || slices.Contains(found.Unusable, r.code)
		})
		more, skipped, err := search(ctx, src, reports, player, q)
		if err != nil {
			return nil, err
		}
		pulls, found.Skipped = append(pulls, more...), skipped
	}
	found.Nights = latest(nightsOf(pulls, chosen), chosen)
	return found, nil
}

// errNoCharacter is a player Warcraft Logs has no page for, or hides.
var errNoCharacter = errors.New("warcraftlogs: no such character")

// otherReports is every recent report the player is in.
func otherReports(ctx context.Context, src nightSource, player Actor, opened *bossReport) ([]reportSpan, error) {
	if player.Server == "" || opened.regionID == 0 {
		return nil, errNoCharacter
	}
	realms, err := src.realms(ctx, opened.regionID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(realms, func(r realm) bool { return strings.EqualFold(r.name, player.Server) })
	if i < 0 {
		return nil, errNoCharacter
	}
	return src.characterReports(ctx, character{name: player.Name, realm: realms[i].slug, region: opened.region})
}

// search looks into reports an evening at a time, the newest first, until it
// has found enough nights.
func search(ctx context.Context, src nightSource, reports []reportSpan, player Actor, q NightsQuery) (pulls []PullAt, skipped int, err error) {
	queue := evenings(reports)
	for len(queue) > 0 && len(nightsOf(pulls, nil)) < KeepNights {
		n := min(peerConcurrency, len(queue))
		batch := queue[:n]
		queue = queue[n:]
		type result struct {
			pulls   []PullAt
			skipped int
			err     error
		}
		got := make([]result, n)
		var wg sync.WaitGroup
		for i, evening := range batch {
			wg.Go(func() {
				r := &got[i]
				r.pulls, r.skipped, r.err = searchEvening(ctx, src, evening, player, q)
			})
		}
		wg.Wait()
		for _, r := range got {
			if r.err != nil {
				return nil, 0, r.err
			}
			pulls = append(pulls, r.pulls...)
			skipped += r.skipped
		}
	}
	return pulls, skipped, nil
}

// searchEvening looks into one evening's reports, the longest first. Several
// raiders log the same raid, so when one log does not have the boss, those
// that ran inside it are not asked: most evenings are spent on other bosses,
// and this is what keeps them to a point or two each. When it does have the
// boss every log is asked, because on a real evening one that ran for four
// hours had missed a pull that a shorter one had.
func searchEvening(ctx context.Context, src nightSource, reports []reportSpan, player Actor, q NightsQuery) (pulls []PullAt, skipped int, err error) {
	for len(reports) > 0 {
		r := reports[0]
		reports = reports[1:]
		hasBoss, more, err := pullsIn(ctx, src, r.code, player, q)
		switch {
		case errors.Is(err, ErrReportNotFound):
			skipped++
			continue
		case err != nil:
			return nil, 0, err
		}
		pulls = append(pulls, more...)
		if !hasBoss {
			reports = slices.DeleteFunc(reports, r.covers)
		}
	}
	return pulls, skipped, nil
}

// evenings groups reports by when they began, newest evening first and the
// longest report of each first.
func evenings(reports []reportSpan) [][]reportSpan {
	reports = slices.SortedStableFunc(slices.Values(reports), func(a, b reportSpan) int { return b.start.Compare(a.start) })
	var groups [][]reportSpan
	for i, r := range reports {
		if i == 0 || reports[i-1].start.Sub(r.start) > nightGap {
			groups = append(groups, nil)
		}
		last := len(groups) - 1
		groups[last] = append(groups[last], r)
	}
	for _, g := range groups {
		slices.SortStableFunc(g, func(a, b reportSpan) int { return cmp.Compare(b.end.Sub(b.start), a.end.Sub(a.start)) })
	}
	return groups
}

// pullsIn is the player's pulls in another report, where they are found by
// name and realm: an actor id means nothing outside its own report. hasBoss is
// whether anyone in the report pulled the boss, with the player or without.
func pullsIn(ctx context.Context, src nightSource, code string, player Actor, q NightsQuery) (hasBoss bool, pulls []PullAt, err error) {
	report, err := src.bossFights(ctx, code, q.Encounter, q.Difficulty)
	if err != nil || len(report.fights) == 0 {
		return false, nil, err
	}
	raiders, err := src.raiders(ctx, code, report.end)
	if err != nil {
		return true, nil, err
	}
	i := slices.IndexFunc(raiders, func(a Actor) bool {
		return strings.EqualFold(a.Name, player.Name) && strings.EqualFold(a.Server, player.Server)
	})
	if i < 0 {
		return true, nil, nil
	}
	return true, report.pullsOf(code, raiders[i].ID), nil
}

// pullsOf is the finished pulls a player was in that lasted long enough.
func (r *bossReport) pullsOf(code string, actorID int) []PullAt {
	var pulls []PullAt
	for _, f := range r.fights {
		if f.inProgress || f.Duration() < minPull || !slices.Contains(f.FriendlyPlayers, actorID) {
			continue
		}
		pulls = append(pulls, PullAt{
			Code: code, FightID: f.ID, ActorID: actorID,
			Start:  r.start.Add(time.Duration(f.StartTime) * time.Millisecond),
			Killed: f.Kill != nil && *f.Kill,
			fight:  f.Fight, raiders: f.FriendlyPlayers,
		})
	}
	return pulls
}

// nightsOf counts each pull once and groups them into nights, newest first.
//
// One log is kept for as much of a night as it can be, the
// reports somebody chose first and then the one with the most pulls, because
// the first look at a night's casts is most of what it costs.
func nightsOf(pulls []PullAt, chosen []string) []Night {
	count := map[string]int{}
	for _, p := range pulls {
		count[p.Code]++
	}
	order := func(code string) int {
		if i := slices.Index(chosen, code); i >= 0 {
			return i
		}
		return len(chosen)
	}
	pulls = slices.SortedStableFunc(slices.Values(pulls), func(a, b PullAt) int {
		return cmp.Or(
			cmp.Compare(order(a.Code), order(b.Code)),
			cmp.Compare(count[b.Code], count[a.Code]),
			cmp.Compare(a.Code, b.Code),
			a.Start.Compare(b.Start),
		)
	})
	var kept []PullAt
	for _, p := range pulls {
		i := slices.IndexFunc(kept, func(k PullAt) bool { return samePull(k, p) })
		switch {
		case i < 0:
			kept = append(kept, p)
		case p.Duration() > kept[i].Duration()+cutShort:
			kept[i] = p
		}
	}
	slices.SortFunc(kept, func(a, b PullAt) int { return a.Start.Compare(b.Start) })

	var nights []Night
	for i, p := range kept {
		if i == 0 || p.Start.Sub(kept[i-1].end()) > nightGap {
			nights = append(nights, Night{Start: p.Start})
		}
		last := &nights[len(nights)-1]
		last.Pulls = append(last.Pulls, p)
	}
	slices.Reverse(nights)
	return nights
}

// samePull reports whether two logs are of one pull. Raiders' clocks differ,
// by 17 to 21 seconds on most of the pulls measured, so a start time does not
// say. Nobody is in two pulls at once, so two that share more than half of the
// shorter one are the same; less can be two pulls in a row seen by two clocks.
//
// One raider's clock was half an hour ahead. Its pulls overlap nothing, but a
// clock that is wrong still runs at the right speed: the logs of one pull
// agreed on its length within 81 milliseconds.
func samePull(a, b PullAt) bool {
	if a.Code != b.Code && a.Start.Sub(b.Start).Abs() < time.Hour && (a.Duration()-b.Duration()).Abs() <= sameLength {
		return true
	}
	start, end := a.Start, a.end()
	if b.Start.After(start) {
		start = b.Start
	}
	if b.end().Before(end) {
		end = b.end()
	}
	return end.Sub(start) > min(a.Duration(), b.Duration())/2
}

// latest keeps the newest KeepNights. The night of a report somebody chose is
// always among them, in place of one nobody asked for.
func latest(nights []Night, chosen []string) []Night {
	rank := func(n Night) int {
		best := len(chosen)
		for _, p := range n.Pulls {
			if i := slices.Index(chosen, p.Code); i >= 0 {
				best = min(best, i)
			}
		}
		return best
	}
	// Stable, so that nights nobody chose stay newest first.
	nights = slices.SortedStableFunc(slices.Values(nights), func(a, b Night) int { return cmp.Compare(rank(a), rank(b)) })
	nights = nights[:min(len(nights), KeepNights)]
	slices.SortFunc(nights, func(a, b Night) int { return b.Start.Compare(a.Start) })
	return nights
}

func readNight(ctx context.Context, src nightSource, n Night, know knowledge.Knowledge) ([]NightPull, error) {
	byReport := map[string][]PullAt{}
	var codes []string
	for _, p := range n.Pulls {
		if byReport[p.Code] == nil {
			codes = append(codes, p.Code)
		}
		byReport[p.Code] = append(byReport[p.Code], p)
	}
	var night []NightPull
	for _, code := range codes {
		pulls, err := src.nightPulls(ctx, byReport[code], know)
		if err != nil {
			return nil, err
		}
		for _, p := range pulls {
			night = append(night, *p)
		}
	}
	slices.SortStableFunc(night, func(a, b NightPull) int { return a.At.Start.Compare(b.At.Start) })
	return night, nil
}

func (c *Client) realms(ctx context.Context, regionID int) ([]realm, error) {
	var all []realm
	for page := 1; page <= maxRealmPages; page++ {
		var data struct {
			WorldData struct {
				Region *struct {
					Servers struct {
						HasMorePages bool `json:"has_more_pages"`
						Data         []struct {
							NormalizedName string `json:"normalizedName"`
							Slug           string `json:"slug"`
						} `json:"data"`
					} `json:"servers"`
				} `json:"region"`
			} `json:"worldData"`
		}
		if err := c.query(ctx, realmsOp, map[string]any{"region": regionID, "page": page}, &data); err != nil {
			return nil, err
		}
		if data.WorldData.Region == nil {
			return nil, fmt.Errorf("%w: no region %d", ErrUpstream, regionID)
		}
		servers := data.WorldData.Region.Servers
		for _, s := range servers.Data {
			all = append(all, realm{name: s.NormalizedName, slug: s.Slug})
		}
		if !servers.HasMorePages {
			break
		}
	}
	return all, nil
}

func (c *Client) characterReports(ctx context.Context, who character) ([]reportSpan, error) {
	var data struct {
		CharacterData struct {
			Character *struct {
				RecentReports *struct {
					Data []struct {
						Code      string  `json:"code"`
						StartTime float64 `json:"startTime"`
						EndTime   float64 `json:"endTime"`
						Zone      *struct {
							ID int `json:"id"`
						} `json:"zone"`
					} `json:"data"`
				} `json:"recentReports"`
			} `json:"character"`
		} `json:"characterData"`
	}
	vars := map[string]any{"name": who.name, "realm": who.realm, "region": who.region}
	err := c.query(ctx, characterReportsOp, vars, &data)
	missing := data.CharacterData.Character == nil || data.CharacterData.Character.RecentReports == nil
	if _, answered := Partial(err); missing && (err == nil || answered) {
		return nil, errNoCharacter
	}
	if err != nil {
		return nil, err
	}
	var reports []reportSpan
	for _, r := range data.CharacterData.Character.RecentReports.Data {
		// No zone is a report of nothing Warcraft Logs ranks.
		if r.Zone == nil {
			continue
		}
		reports = append(reports, reportSpan{code: r.Code, start: unixMilli(r.StartTime), end: unixMilli(r.EndTime), zone: r.Zone.ID})
	}
	return reports, nil
}

func unixMilli(ms float64) time.Time { return time.UnixMilli(int64(ms)).UTC() }

func (c *Client) bossFights(ctx context.Context, code string, encounter, difficulty int) (*bossReport, error) {
	var data struct {
		ReportData struct {
			Report *struct {
				StartTime float64 `json:"startTime"`
				EndTime   float64 `json:"endTime"`
				Region    *struct {
					ID   int    `json:"id"`
					Slug string `json:"slug"`
				} `json:"region"`
				Zone *struct {
					ID int `json:"id"`
				} `json:"zone"`
				ArchiveStatus *struct {
					IsArchived   bool `json:"isArchived"`
					IsAccessible bool `json:"isAccessible"`
				} `json:"archiveStatus"`
				Fights []struct {
					ID              int     `json:"id"`
					Kill            *bool   `json:"kill"`
					StartTime       float64 `json:"startTime"`
					EndTime         float64 `json:"endTime"`
					InProgress      bool    `json:"inProgress"`
					FriendlyPlayers []int   `json:"friendlyPlayers"`
				} `json:"fights"`
			} `json:"report"`
		} `json:"reportData"`
	}
	err := c.query(ctx, bossFightsOp, map[string]any{"code": code, "encounter": encounter, "difficulty": difficulty}, &data)
	r := data.ReportData.Report
	if r == nil {
		return nil, notFound(err, code)
	}
	if err != nil {
		return nil, err
	}
	// Its list of pulls can still be read, and nothing that happened in them.
	if a := r.ArchiveStatus; a != nil && a.IsArchived && !a.IsAccessible {
		return nil, fmt.Errorf("%w: %s is archived", ErrReportNotFound, code)
	}
	report := &bossReport{start: unixMilli(r.StartTime), end: unixMilli(r.EndTime)}
	if r.Region != nil {
		report.regionID, report.region = r.Region.ID, r.Region.Slug
	}
	if r.Zone != nil {
		report.zone = r.Zone.ID
	}
	for _, f := range r.Fights {
		report.fights = append(report.fights, bossFight{
			Fight:      Fight{ID: f.ID, Kill: f.Kill, Difficulty: &difficulty, StartTime: f.StartTime, EndTime: f.EndTime, FriendlyPlayers: f.FriendlyPlayers},
			inProgress: f.InProgress,
		})
	}
	return report, nil
}

func (c *Client) raiders(ctx context.Context, code string, _ time.Time) ([]Actor, error) {
	master, err := c.wholeMasterData(ctx, code)
	return master.Actors, err
}

// wholeMasterData is the report's names with none missing. A page can show a
// pull with a gap and say so; a night is kept for the day, gap and all.
func (c *Client) wholeMasterData(ctx context.Context, code string) (masterData, error) {
	master, incomplete, err := c.fetchMasterData(ctx, code)
	if err == nil && len(incomplete) > 0 {
		err = fmt.Errorf("%w: the report's names arrived incomplete", ErrUpstream)
	}
	return master, err
}

// nightReport is the events of several pulls of one report.
type nightReport struct {
	Casts     eventPage  `json:"casts"`
	BossCasts eventPage  `json:"bossCasts"`
	Health    healthPage `json:"health"`
	Deaths    eventPage  `json:"deaths"`
	Fights    []struct {
		ID int `json:"id"`
		fightPhases
	} `json:"fights"`
	Phases []encounterPhases `json:"phases"`
}

func (c *Client) nightPulls(ctx context.Context, pulls []PullAt, know knowledge.Knowledge) ([]*NightPull, error) {
	if len(pulls) == 0 {
		return nil, nil
	}
	master, err := c.wholeMasterData(ctx, pulls[0].Code)
	if err != nil {
		return nil, err
	}
	events, err := c.nightEvents(ctx, pulls, master.bossIDs(), know)
	if err != nil {
		return nil, err
	}
	damage, errs := fetchEach(ctx, pulls, c.pullDamage)
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	night := make([]*NightPull, len(pulls))
	for i, at := range pulls {
		night[i] = buildNightPull(events, *damage[i], master, at, know)
	}
	return night, nil
}

// nightEvents reads every stream of a night to its end.
func (c *Client) nightEvents(ctx context.Context, pulls []PullAt, bosses []int, know knowledge.Knowledge) (*nightReport, error) {
	start, end := pulls[0].fight.StartTime, pulls[0].fight.EndTime
	ids := make([]int, len(pulls))
	for i, p := range pulls {
		ids[i] = p.FightID
		start, end = min(start, p.fight.StartTime), max(end, p.fight.EndTime)
	}
	vars := map[string]any{
		"code": pulls[0].Code, "ids": ids, "source": pulls[0].ActorID, "end": end,
		"castsFrom": start, "bossCastsFrom": start, "healthFrom": start, "deathsFrom": start,
		"withCasts": true, "withBossCasts": len(bosses) > 0, "withHealth": false, "withDeaths": true,
	}
	if expr, ok := sourceFilter(bosses); ok {
		vars["bosses"] = expr
	}
	if id := know.Coaching.ShowsHealth.ID; id != 0 {
		vars["withHealth"] = true
		filterVariable(vars, "health", []int{id})
	}

	var night *nightReport
	for range maxEventPages {
		var data struct {
			ReportData struct {
				Report *nightReport `json:"report"`
			} `json:"reportData"`
		}
		err := c.query(ctx, nightEventsOp, vars, &data)
		page := data.ReportData.Report
		switch {
		case archived(err):
			return nil, fmt.Errorf("%w: %s is archived", ErrReportNotFound, pulls[0].Code)
		case page == nil:
			return nil, notFound(err, pulls[0].Code)
		case err != nil:
			return nil, err
		}
		if night == nil {
			night = page
		} else {
			night.Casts.Data = append(night.Casts.Data, page.Casts.Data...)
			night.BossCasts.Data = append(night.BossCasts.Data, page.BossCasts.Data...)
			night.Health.Data = append(night.Health.Data, page.Health.Data...)
			night.Deaths.Data = append(night.Deaths.Data, page.Deaths.Data...)
		}
		// The next request asks only for the streams that had more.
		more := false
		for _, s := range []struct {
			with, from string
			next       *float64
		}{
			{"withCasts", "castsFrom", page.Casts.NextPageTimestamp},
			{"withBossCasts", "bossCastsFrom", page.BossCasts.NextPageTimestamp},
			{"withHealth", "healthFrom", page.Health.NextPageTimestamp},
			{"withDeaths", "deathsFrom", page.Deaths.NextPageTimestamp},
		} {
			vars[s.with] = s.next != nil
			if s.next == nil {
				continue
			}
			if *s.next <= vars[s.from].(float64) {
				return nil, fmt.Errorf("%w: a night's events do not advance", ErrUpstream)
			}
			vars[s.from], more = *s.next, true
		}
		if !more {
			return night, nil
		}
	}
	// Half a night would read as a player who stopped pressing.
	return nil, fmt.Errorf("%w: a night's events did not end after %d pages", ErrUpstream, maxEventPages)
}

func (c *Client) pullDamage(ctx context.Context, p PullAt) (*dpsGraphResponse, error) {
	var data struct {
		ReportData struct {
			Report *struct {
				Damage dpsGraphResponse `json:"damage"`
			} `json:"report"`
		} `json:"reportData"`
	}
	err := c.query(ctx, pullDamageOp, castVars(p.Code, p.fight, p.ActorID, p.fight.StartTime), &data)
	if data.ReportData.Report == nil {
		return nil, notFound(err, p.Code)
	}
	if err != nil {
		return nil, err
	}
	return &data.ReportData.Report.Damage, nil
}

// buildNightPull picks one pull's events out of its night and builds it the
// way a better player's kill is built.
func buildNightPull(night *nightReport, damage dpsGraphResponse, master masterData, at PullAt, know knowledge.Knowledge) *NightPull {
	report := &pullReport{
		Casts:      eventPage{Data: ofFight(night.Casts.Data, at.FightID)},
		BossCasts:  eventPage{Data: ofFight(night.BossCasts.Data, at.FightID)},
		Damage:     damage,
		Phases:     night.Phases,
		MasterData: master,
	}
	for _, e := range night.Health.Data {
		if e.Fight == at.FightID {
			report.Health.Data = append(report.Health.Data, e)
		}
	}
	pull := &NightPull{BossPull: *buildBossPull(report, at.fight, know), At: at}
	pull.Ref = refOf(at.Code, at.FightID, at.ActorID, at.fight.StartTime, at.fight.EndTime)
	for _, f := range night.Fights {
		if f.ID == at.FightID {
			pull.Stages = phasesOf(f.fightPhases, night.Phases, at.fight)
		}
	}
	pull.Killed = at.Killed
	pull.DiedAt, pull.LostAt = lostAt(ofFight(night.Deaths.Data, at.FightID), at)
	return pull
}

func ofFight(events []event, id int) []event {
	var own []event
	for _, e := range events {
		if e.Fight == id {
			own = append(own, e)
		}
	}
	return own
}

// lostAt is when the player first died, and when the pull was lost. Over 162
// wipes a pull went on for another 17 seconds after a quarter of the raid had
// died, and the player's time not casting doubled in them. A raider counts
// from their first death: one brought back is still a battle resurrection
// spent.
func lostAt(deaths []event, at PullAt) (died, lost time.Duration) {
	dead := map[int]bool{}
	for _, e := range sortedByTime(deaths) {
		if dead[e.TargetID] || !slices.Contains(at.raiders, e.TargetID) {
			continue
		}
		dead[e.TargetID] = true
		// Never zero, which would say it did not happen.
		offset := max(time.Millisecond, time.Duration(e.Timestamp-at.fight.StartTime)*time.Millisecond)
		if e.TargetID == at.ActorID {
			died = offset
		}
		if lost == 0 && (e.TargetID == at.ActorID || 4*len(dead) >= len(at.raiders)) {
			lost = offset
		}
	}
	switch {
	case at.Killed:
		lost = 0
	case lost == 0:
		lost = at.Duration()
	}
	return died, lost
}
