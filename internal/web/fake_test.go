package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"wowinsight/internal/coach"
	"wowinsight/internal/knowledge"
	"wowinsight/internal/view"
	"wowinsight/internal/warcraftlogs"
)

// fakeWCL is the only stand-in for the Warcraft Logs client in these tests.
// Each method is a field, so adding one to logsClient costs one field and one
// nil check here and no edit anywhere else. Do not let a second fake appear.
type fakeWCL struct {
	report      func(ctx context.Context, code string) (*warcraftlogs.Report, error)
	fightDetail func(ctx context.Context, code string, fightID int) (*warcraftlogs.FightDetail, error)
	timeline    func(ctx context.Context, code string, fight warcraftlogs.Fight, sourceID int, know knowledge.Knowledge) (*warcraftlogs.Timeline, error)
	cohort      func(ctx context.Context, q warcraftlogs.CohortQuery) (*warcraftlogs.Cohort, error)
	nights      func(ctx context.Context, q warcraftlogs.NightsQuery) (*warcraftlogs.Nights, error)
	nightPulls  func(ctx context.Context, n warcraftlogs.Night, know knowledge.Knowledge) ([]warcraftlogs.NightPull, error)
	kills       func(ctx context.Context, q warcraftlogs.KillQuery, know knowledge.Knowledge) (*warcraftlogs.KillSet, error)
	raids       func(ctx context.Context) ([]warcraftlogs.Raid, error)
}

func (f fakeWCL) Kills(ctx context.Context, q warcraftlogs.KillQuery, know knowledge.Knowledge) (*warcraftlogs.KillSet, error) {
	if f.kills == nil {
		return nil, errNotStubbed
	}
	return f.kills(ctx, q, know)
}

func (f fakeWCL) Raids(ctx context.Context) ([]warcraftlogs.Raid, error) {
	if f.raids == nil {
		return nil, errNotStubbed
	}
	return f.raids(ctx)
}

func (f fakeWCL) Nights(ctx context.Context, q warcraftlogs.NightsQuery) (*warcraftlogs.Nights, error) {
	if f.nights == nil {
		return nil, errNotStubbed
	}
	return f.nights(ctx, q)
}

func (f fakeWCL) NightPulls(ctx context.Context, n warcraftlogs.Night, know knowledge.Knowledge) ([]warcraftlogs.NightPull, error) {
	if f.nightPulls == nil {
		return nil, errNotStubbed
	}
	return f.nightPulls(ctx, n, know)
}

// Cohort is unstubbed by default like the rest, and the analysis tolerates
// that by design: a comparison that could not be fetched is a check saying
// so, never a failed page.
func (f fakeWCL) Cohort(ctx context.Context, q warcraftlogs.CohortQuery) (*warcraftlogs.Cohort, error) {
	if f.cohort == nil {
		return nil, errNotStubbed
	}
	return f.cohort(ctx, q)
}

// errNotStubbed is what an unset method returns. A handler reaching for
// something the test did not set up is worth surfacing rather than papering
// over with a zero value — with one wrinkle: the fight handler tolerates a
// Timeline error by design, so an unstubbed Timeline is indistinguishable from
// the tolerated case. Tests that care assert on the rendered body instead.
var errNotStubbed = errors.New("fakeWCL: this method was not expected to be called")

func (f fakeWCL) Report(ctx context.Context, code string) (*warcraftlogs.Report, error) {
	if f.report == nil {
		return nil, errNotStubbed
	}
	return f.report(ctx, code)
}

func (f fakeWCL) FightDetail(ctx context.Context, code string, fightID int) (*warcraftlogs.FightDetail, error) {
	if f.fightDetail == nil {
		return nil, errNotStubbed
	}
	return f.fightDetail(ctx, code, fightID)
}

func (f fakeWCL) Timeline(ctx context.Context, code string, fight warcraftlogs.Fight, sourceID int, know knowledge.Knowledge) (*warcraftlogs.Timeline, error) {
	if f.timeline == nil {
		return nil, errNotStubbed
	}
	return f.timeline(ctx, code, fight, sourceID, know)
}

// newTestServer wires a server with the real templates and a discarding logger,
// so a test asserting on output is not competing with log noise.
func newTestServer(t *testing.T, wcl logsClient) *Server {
	t.Helper()
	tpl, err := ParseTemplates()
	if err != nil {
		t.Fatalf("ParseTemplates() returned error: %v", err)
	}
	return New(wcl, tpl, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// Every fixture below is a function returning a fresh value, never a
// package-level var. buildCasts, auraWindows and buildPhases sort their input
// in place, and the suite runs with -shuffle=on, so a shared fixture would be
// mutated by whichever test happened to run first.

// fullTimeline returns an analysed timeline with every lane populated, so
// that every branch of fight.html executes once it is laid out. The analysis
// carries no positions; view.Layout computes them, which is why the
// fixture need not invent any — the precast is what makes the lead-in and
// the cast bars non-zero.
func fullTimeline() *warcraftlogs.Timeline {
	sec := func(n float64) time.Duration { return time.Duration(n * float64(time.Second)) }
	return &warcraftlogs.Timeline{
		Duration: sec(300),
		Casts: []warcraftlogs.Cast{
			{
				Name: "Pyroblast", AbilityID: 11366,
				Offset: sec(-1.5), End: sec(0.4), CastTime: sec(1.9),
				Precast: true, Estimated: true, HadBegincast: true,
			},
			{
				Name: "Fireball", AbilityID: 133,
				Offset: sec(2), End: sec(4), CastTime: sec(2), HadBegincast: true,
				Gap: sec(1.6), DuringLust: true,
			},
			{
				Name: "Fire Blast", AbilityID: 108853,
				Offset: sec(3), End: sec(3), DuringCast: true, Proc: "Hot Streak!",
			},
			{
				Name: "Scorch", AbilityID: 2948,
				Offset: sec(9), End: sec(9), HadBegincast: true, Cancelled: true,
			},
			{
				Name: "Combustion", AbilityID: 190319,
				Offset: sec(12), End: sec(12), Cooldown: true,
			},
			{
				Name: "Pyroblast", AbilityID: 11366,
				Offset: sec(20), End: sec(20), RepeatsPrevious: true,
				ProcMissing: true,
			},
		},
		Lusts: []warcraftlogs.RaidWindow{
			{AbilityID: 80353, Name: "Time Warp", Source: "Testmage",
				Start: sec(2), End: sec(42), Targets: 20},
		},
		Phases: []warcraftlogs.Phase{
			{ID: 1, Name: "Stage One: The Gathering", Start: 0, End: sec(150)},
			{ID: 2, Name: "Intermission", IsIntermission: true, Start: sec(150), End: sec(300)},
		},
		BossCasts: []warcraftlogs.BossCast{
			{AbilityID: 1214148, Name: "Dread Bolt", Source: "The Coiled One", Count: 5,
				Offset: sec(30), End: sec(32)},
		},
		Cooldowns: []warcraftlogs.CooldownWindow{
			{AbilityID: 190319, Name: "Combustion", Start: sec(12), End: sec(22)},
		},
		RaidCDs: []warcraftlogs.RaidWindow{
			{AbilityID: 97463, Name: "Rallying Cry", Source: "Testwarrior",
				Start: sec(60), End: sec(70), Targets: 20},
		},
		// Two pauses and a modelled global cooldown, so every branch of the
		// pauses lane executes: one ordinary, one running to the end of the
		// pull, which the page has to say out loud because it usually means
		// the player was dead rather than idle.
		GCD: warcraftlogs.GCDModel{Modelled: true, Median: 1087 * time.Millisecond, Samples: 88},
		Pauses: []warcraftlogs.Pause{
			// This one ends exactly where the Pyroblast at 0:20 begins, which
			// is what puts it in line in the cast table: a pause ends where
			// the cast that resumed starts, and PauseBefore matches on that
			// exactly rather than on whichever cast is nearest.
			{Start: sec(14), End: sec(20), Duration: sec(6), GCD: 1087 * time.Millisecond},
			{Start: sec(290), End: sec(300), Duration: sec(10), GCD: 1071 * time.Millisecond,
				Reason: warcraftlogs.PauseToFightEnd},
		},
		DPS:   graph(1_200_000, 800_000),
		Taken: graph(90_000, 40_000),
	}
}

// unmodelledTimeline is the same pull for a specialisation nobody has
// authored: no base cast times, so no global cooldown, so no pauses. The page
// must say why rather than draw an empty lane, because "you were never idle"
// and "nothing here could tell" are different answers.
func unmodelledTimeline() *warcraftlogs.Timeline {
	t := fullTimeline()
	t.GCD = warcraftlogs.GCDModel{}
	t.Pauses = nil
	return t
}

func graph(peak, mean float64) *warcraftlogs.DPSGraph {
	return &warcraftlogs.DPSGraph{
		Peak: peak, Mean: mean, Interval: 3 * time.Second,
		Points: []warcraftlogs.DPSPoint{
			{Offset: 0, DPS: mean},
			{Offset: 3 * time.Second, DPS: peak},
		},
	}
}

// fullFightPage returns a fight page with a player selected and every lane
// present — the shape the template is asked to render most often. The axis
// is fixed at a 2s lead-in so the ruler's x-domain is a known number.
func fullFightPage() fightPageData {
	detail := fightDetail()
	player := detail.Players[0]
	return fightPageData{
		Detail:     detail,
		Fight:      view.Fight{Fight: detail.Fight},
		SelectedID: player.ActorID,
		Player:     &player,
		Timeline:   laidOut(fullTimeline()),
		View:       "timeline",
	}
}

// analysisPage is the coaching view of the same pull: the same fight and
// player, no timeline, because that page draws none.
func analysisPage() fightPageData {
	page := fullFightPage()
	page.Timeline = nil
	page.View = "analysis"
	return page
}

// checksRan is what the analysis reports having asked, whether or not any of
// it produced a finding. A page with findings shows these too: one finding
// and nothing else implies that finding is everything that was looked at.
func checksRan() []warcraftlogs.Check {
	return []warcraftlogs.Check{
		{
			RuleID: "cooldown-unused-tail", Question: "Cooldowns used again once they came back",
			Measured: "7 uses of Combustion", Asked: true,
			Evidence: []warcraftlogs.Evidence{{Label: "Combustion, used", Value: "7 times"}},
		},
		{
			RuleID: "pauses", Question: "Time not casting, beyond the global cooldown",
			Measured: "6 pauses, 32s not casting in a 7:11 pull", Asked: true,
			At:       62 * time.Second,
			Evidence: []warcraftlogs.Evidence{{Label: "global cooldown", Value: "1.09s"}},
		},
		{
			RuleID: "procs", Question: "Procs, and what was spent on them",
			Measured: "155 Hot Streak! (154 spent)", Asked: true,
		},
		{
			// The one nobody could ask. It is printed, not hidden: a question
			// that never ran must not read as one that came back clean.
			RuleID: "proc-no-aura", Question: "Hard casts with nothing behind them",
			Unasked: "nothing here knows which of this specialisation's casts need a proc behind them",
		},
	}
}

// analysisWithFindings is the coaching page with something to say.
func analysisWithFindings() fightPageData {
	page := analysisPage()
	page.Analysis = analysisDone
	page.Checks = checksRan()
	page.Findings = coach.Deterministic([]warcraftlogs.Finding{
		{
			RuleID: "cooldown-late-first-use", Severity: warcraftlogs.Major,
			Title:    "First Combustion came late",
			Detail:   "Combustion was first used 38s into the pull.",
			At:       37800 * time.Millisecond,
			Evidence: []warcraftlogs.Evidence{{Label: "first use", Value: "0:38"}},
		},
		{
			RuleID: "cooldown-drift", Severity: warcraftlogs.Minor,
			Title:    "Combustion drifted later each use",
			Detail:   "Combustion drifted 52s later across 7 uses.",
			At:       229500 * time.Millisecond,
			Evidence: []warcraftlogs.Evidence{{Label: "uses", Value: "7"}},
		},
	})
	return page
}

// analysisWithSetAside is the coaching page where the model judged one of the
// findings to have had a good reason behind it.
func analysisWithSetAside() fightPageData {
	page := analysisWithFindings()
	page.Findings[1].SetAside = true
	page.Findings[1].Why = "Combustion was held for the intermission, where damage is doubled."
	return page
}

// analysisAllClean is the coaching page on a pull where nothing was found —
// the common case, and the one that used to be unreadable.
func analysisAllClean() fightPageData {
	page := analysisPage()
	page.Analysis = analysisDone
	page.Checks = checksRan()
	return page
}

// pageWith is fullFightPage with a different analysis drawn on it.
func pageWith(t *warcraftlogs.Timeline) fightPageData {
	page := fullFightPage()
	page.Timeline = laidOut(t)
	return page
}

// laidOut draws an analysis the way the page fixture wants it drawn.
func laidOut(t *warcraftlogs.Timeline) *view.Timeline {
	return view.Layout(t, view.Options{LeadIn: 2 * time.Second, WowheadDifficulty: 15})
}

// pageWhereThePlayerDied is the same pull with the player dying at 4:50, which
// is inside the trailing pause. The deaths table is fetched with the fight and
// not the timeline, so the page is where the two meet.
func pageWhereThePlayerDied() fightPageData {
	page := fullFightPage()
	page.Timeline = view.Layout(fullTimeline(), view.Options{
		LeadIn: 2 * time.Second, WowheadDifficulty: 15, DiedAt: 290 * time.Second,
	})
	return page
}

func fightDetail() *warcraftlogs.FightDetail {
	kill, heroic := false, 4
	return &warcraftlogs.FightDetail{
		ReportCode:  "ExampleReport123",
		ReportTitle: "Fixture raid night",
		Fight: warcraftlogs.Fight{
			ID: 12, Name: "The Coiled Altar", Kill: &kill, Difficulty: &heroic,
			StartTime: 1000, EndTime: 301000, BossPercentage: 18.4,
			FriendlyPlayers: []int{7, 11},
		},
		Players: []warcraftlogs.PlayerStats{
			{ActorID: 7, Name: "Testmage", Server: "Testrealm", Class: "Mage", Spec: "Fire",
				ItemLevel: 678, Damage: 240_000_000, Healing: 0, Deaths: 0,
				DamageUptime: 250 * time.Second, FightDuration: 300 * time.Second,
				Ranking: warcraftlogs.Ranking{RankPercent: 55.4, BracketPercent: 61.2, TotalParses: 440, ItemLevel: 675}},
			{ActorID: 11, Name: "Testpriest", Server: "Testrealm", Class: "Priest", Spec: "Holy",
				ItemLevel: 675, Damage: 4_000_000, Healing: 90_000_000, Overheal: 30_000_000,
				Deaths: 1, DamageUptime: 200 * time.Second, FightDuration: 300 * time.Second},
		},
	}
}

// reportWithTwoPulls is the shape the index page renders: one kill, one wipe,
// so both outcome classes appear.
func reportWithTwoPulls() *warcraftlogs.Report {
	kill, wipe := true, false
	heroic := 4
	r := &warcraftlogs.Report{
		Code: "ExampleReport123", Title: "Fixture raid night",
		StartTime: 1_700_000_000_000, EndTime: 1_700_000_600_000,
		Fights: []warcraftlogs.Fight{
			{ID: 12, Name: "The Coiled Altar", Kill: &kill, Difficulty: &heroic,
				StartTime: 1000, EndTime: 301000},
			{ID: 19, Name: "The Coiled Altar", Kill: &wipe, Difficulty: &heroic,
				StartTime: 400000, EndTime: 560000},
		},
	}
	r.Owner.Name = "Testmage"
	r.Zone.Name = "The Venomous Abyss"
	return r
}

// serve drives one request through the whole chain of a server the test
// holds on to, which is what a test needs when the interesting behaviour
// spans two requests — a POST that starts work and a GET that observes it.
func serve(s *Server, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}
