package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"wowinsight/internal/boss"
	"wowinsight/internal/knowledge"
	"wowinsight/internal/view"
	"wowinsight/internal/warcraftlogs"
)

// raidsWait is how long a page waits for the list of raids. The front page
// works without it, and must not hang on it while Warcraft Logs is down.
const raidsWait = 5 * time.Second

// planKey identifies a plan. All of it is in the URL but the version of the
// spec's facts, which is looked up in memory, so a poll costs nothing.
type planKey struct {
	encounter, difficulty int
	spec                  knowledge.SpecID
	knowledge             string
}

// bossPlan is what a plan job produces.
type bossPlan struct {
	plan boss.Plan
	// difficulty is the one the plan was made from: heroic stands in for
	// Mythic until there are enough Mythic kills.
	difficulty int
	// kills is how many were read, whichever boss they start on, and earlier
	// how many of them are from before the current patch.
	kills, earlier int
}

func (p bossPlan) ready() bool { return slices.ContainsFunc(p.plan.Jobs, boss.Job.Ready) }

// planFor is one specialisation a plan can be made for.
type planFor struct {
	knowledge.SpecID
	Title string
}

// bossPageData is what the boss template renders.
type bossPageData struct {
	// Boss and Difficulty are the player's, not the plan's.
	Boss       string
	Difficulty string
	For        planFor
	// Facts is false for a spec nobody has written down what a plan needs.
	Facts bool
	State analysisState
	// Kills is how many kills were read, and Starts the bosses better players
	// start on, when there is more than one.
	Kills  int
	Starts []startLink
	Plan   *view.BossPlan
	// Notices are what a reader must know about where the plan came from, and
	// what went wrong without stopping the page.
	Notices []string
}

// startLink is one of the bosses a player can start on.
type startLink struct {
	Name, Href string
	Current    bool
}

// planFrom reads a plan's identity out of the URL, and answers the request
// when there is none in it.
func (s *Server) planFrom(w http.ResponseWriter, r *http.Request) (planKey, bool) {
	bad := func(message string) (planKey, bool) {
		s.fail(w, r, problem{http.StatusBadRequest, message, slog.LevelInfo})
		return planKey{}, false
	}
	encounter, err := strconv.Atoi(r.PathValue("encounter"))
	if err != nil || encounter <= 0 {
		return bad("That is not a boss number.")
	}
	difficulty, err := strconv.Atoi(r.PathValue("difficulty"))
	if err != nil || (difficulty != warcraftlogs.DifficultyHeroic && difficulty != warcraftlogs.DifficultyMythic) {
		return bad("There are plans for heroic, which is 4 in the link, and Mythic, which is 5.")
	}
	spec := knowledge.SpecID{Class: r.PathValue("class"), Spec: r.PathValue("spec")}
	if !knowledge.Catalogued(spec) {
		return bad("That is not a specialization. A link to a plan ends like /Mage/Fire.")
	}
	know, _ := knowledge.Lookup(spec)
	return planKey{encounter: encounter, difficulty: difficulty, spec: spec, knowledge: know.Version()}, true
}

// bossPage is what the GET and the POST do alike: read the link and find out
// which boss it is about. It reports false when it has answered the request.
func (s *Server) bossPage(w http.ResponseWriter, r *http.Request) (planKey, bossPageData, bool) {
	key, ok := s.planFrom(w, r)
	if !ok {
		return key, bossPageData{}, false
	}
	know, _ := knowledge.Lookup(key.spec)
	data := bossPageData{
		Boss:       fmt.Sprintf("Boss %d", key.encounter),
		Difficulty: difficultyName(key.difficulty),
		For:        forSpec(key.spec),
		Facts:      know.Coaching.Authored(),
	}
	raids, err := s.raids(r.Context())
	if err != nil {
		// The page has lost its title and nothing else.
		s.logProblem(r, classify(err), "fetch raids", err)
		return key, data, true
	}
	found, ok := warcraftlogs.FindBoss(raids, key.encounter)
	if !ok {
		s.fail(w, r, problem{http.StatusNotFound, "Warcraft Logs has no raid boss with that number.", slog.LevelInfo})
		return key, data, false
	}
	data.Boss = found.Name
	return key, data, true
}

// boss renders the plan for a boss. Like every GET it starts nothing: the list
// of raids, kept for a day, is all it may ask for.
func (s *Server) boss(w http.ResponseWriter, r *http.Request) {
	if wantsJSON(r) {
		key, ok := s.planFrom(w, r)
		if !ok {
			return
		}
		state := analysisIdle
		if j, found := s.plans.lookup(key); found {
			state = j.state()
		}
		s.writeJSON(w, r, http.StatusOK, map[string]string{"state": string(state)})
		return
	}
	key, data, ok := s.bossPage(w, r)
	if !ok {
		return
	}
	if j, found := s.plans.lookup(key); found {
		data.State = j.state()
		if j.finished() {
			data.show(j.result, key, r)
			if j.err != nil {
				what := "The plan could not be made. "
				if data.Plan != nil {
					what = "This plan is missing something. "
				}
				data.Notices = append(data.Notices, what+classify(j.err).message)
			}
		}
	}
	s.render(w, r, http.StatusOK, "boss.html", data)
}

// show puts a finished job on the page: the plan for the boss the player
// starts on, and where it came from.
func (d *bossPageData) show(p bossPlan, key planKey, r *http.Request) {
	if len(p.plan.Jobs) == 0 {
		return
	}
	d.Kills = p.kills
	if key.difficulty != p.difficulty {
		d.Notices = append(d.Notices, fmt.Sprintf("There aren't enough %s kills by better players yet, so this is the plan from %s.", difficultyName(key.difficulty), difficultyName(p.difficulty)))
	}
	if p.earlier > 0 {
		d.Notices = append(d.Notices, fmt.Sprintf("%d of the %d kills behind this plan are from before the current patch.", p.earlier, p.kills))
	}
	jobs := p.plan.Jobs
	at := max(0, slices.IndexFunc(jobs, func(j boss.Job) bool { return j.Start == r.URL.Query().Get("start") }))
	if len(jobs) > 1 {
		for i, j := range jobs {
			q := r.URL.Query()
			q.Set("start", j.Start)
			d.Starts = append(d.Starts, startLink{Name: j.Start, Href: r.URL.Path + "?" + q.Encode(), Current: i == at})
		}
	}
	d.Plan = view.LayoutPlan(jobs[at], view.Fight{Fight: ofDifficulty(key.difficulty)}.WowheadDifficulty())
}

// startPlan starts the work and sends the browser back to the page that shows
// it, as startAnalysis does for a pull. A spec without facts has no work to do.
func (s *Server) startPlan(w http.ResponseWriter, r *http.Request) {
	key, data, ok := s.bossPage(w, r)
	if !ok {
		return
	}
	if data.Facts {
		if _, started, err := s.plans.start(key, newRequestID(), s.logger(r)); err != nil {
			p := classify(err)
			s.logProblem(r, p, "start plan", err, "encounter", key.encounter)
			s.fail(w, r, p)
			return
		} else if started {
			s.logger(r).Info("plan started", "encounter", key.encounter, "difficulty", key.difficulty)
		}
	}
	http.Redirect(w, r, r.URL.String(), http.StatusSeeOther)
}

// planBoss is the background job: the plan from better players' kills at the
// player's difficulty, or from heroic while Mythic has too few. What could be
// made before something failed is returned with the error.
func (s *Server) planBoss(ctx context.Context, log *slog.Logger, key planKey) (bossPlan, error) {
	own, err := s.planAt(ctx, log, key, key.difficulty)
	if err != nil || own.ready() || key.difficulty != warcraftlogs.DifficultyMythic {
		return own, err
	}
	heroic, err := s.planAt(ctx, log, key, warcraftlogs.DifficultyHeroic)
	if heroic.ready() {
		return heroic, err
	}
	return own, err
}

// planAt makes the plan from one difficulty's kills. Where better players start
// on different bosses, half of twelve is too few for either start, so it reads
// twice as many. The first twelve are already kept and cost nothing again.
func (s *Server) planAt(ctx context.Context, log *slog.Logger, key planKey, difficulty int) (bossPlan, error) {
	know, _ := knowledge.Lookup(key.spec)
	read := func(size int) (bossPlan, error) {
		set, err := s.wcl.Kills(ctx, warcraftlogs.KillQuery{
			Encounter: key.encounter, Difficulty: difficulty,
			Class: key.spec.Class, Spec: key.spec.Spec, Size: size,
		}, know)
		if err != nil {
			return bossPlan{}, err
		}
		out := bossPlan{plan: boss.BuildPlan(set.Kills, know.Coaching), difficulty: difficulty, kills: len(set.Kills)}
		for _, k := range set.Kills {
			if k.EarlierPatch {
				out.earlier++
			}
		}
		log.Info("plan made", "encounter", key.encounter, "difficulty", difficulty, "kills", out.kills, "skipped", set.Skipped, "starts", len(out.plan.Jobs))
		return out, nil
	}
	plan, err := read(warcraftlogs.DefaultKills)
	if err != nil || len(plan.plan.Jobs) < 2 {
		return plan, err
	}
	more, err := read(2 * warcraftlogs.DefaultKills)
	if err != nil {
		return plan, err
	}
	return more, nil
}

// raids asks for the list of raids and stops waiting after raidsWait. The cache
// finishes a fetch whoever is waiting, so a slow answer is there for the next
// visit.
func (s *Server) raids(ctx context.Context) ([]warcraftlogs.Raid, error) {
	ctx, cancel := context.WithTimeout(ctx, raidsWait)
	defer cancel()
	type answer struct {
		raids []warcraftlogs.Raid
		err   error
	}
	got := make(chan answer, 1)
	go func() {
		raids, err := s.wcl.Raids(ctx)
		got <- answer{raids, err}
	}()
	select {
	case a := <-got:
		return a.raids, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// currentRaid puts the bosses there are plans for on the front page.
func (s *Server) currentRaid(r *http.Request, data *pageData) {
	raids, err := s.raids(r.Context())
	if err != nil {
		p := classify(err)
		s.logProblem(r, p, "fetch raids", err)
		data.RaidProblem = "The list of bosses could not be loaded. " + p.message
		return
	}
	raid, ok := warcraftlogs.CurrentRaid(raids)
	if !ok {
		data.RaidProblem = "Warcraft Logs has no raid open right now, so there are no bosses to list."
		return
	}
	data.Raid = &raid
	for _, id := range knowledge.Coached() {
		data.Plans = append(data.Plans, forSpec(id))
	}
}

func forSpec(id knowledge.SpecID) planFor {
	return planFor{SpecID: id, Title: warcraftlogs.PlayerStats{Class: id.Class, Spec: id.Spec}.Title()}
}

// ofDifficulty is a fight of which nothing but the difficulty is known, for
// what is asked of a fight.
func ofDifficulty(id int) warcraftlogs.Fight { return warcraftlogs.Fight{Difficulty: &id} }

func difficultyName(id int) string { return ofDifficulty(id).DifficultyName() }
