package web

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
)

const (
	mythicPlan = "/boss/3429/5/Mage/Fire"
	heroicPlan = "/boss/3429/4/Mage/Fire"
)

func raidList() []warcraftlogs.Raid {
	return []warcraftlogs.Raid{
		{ID: 53, Name: "The Venomous Abyss", Bosses: []warcraftlogs.Boss{{ID: 3429, Name: "The Coiled Altar"}, {ID: 3421, Name: "The Twin Fangs"}}},
		{ID: 46, Name: "Last Season", Frozen: true, Bosses: []warcraftlogs.Boss{{ID: 3306, Name: "Chimaerus"}, {ID: 3178, Name: "Vaelgor"}}},
	}
}

// killsOn are kills by Fire Mages who open on a boss, press Combustion at 0:10,
// 1:12 and 2:14, each 2 seconds after a Slam, and Meteor just before.
func killsOn(target string, n int) []warcraftlogs.Kill {
	sec := func(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
	var kills []warcraftlogs.Kill
	for range n {
		var k warcraftlogs.Kill
		k.Killed, k.Duration = true, sec(240)
		for _, s := range []float64{10, 72, 134} {
			k.Casts = append(k.Casts,
				warcraftlogs.Cast{AbilityID: 190319, Name: "Combustion", Offset: sec(s), End: sec(s)},
				warcraftlogs.Cast{AbilityID: 153561, Name: "Meteor", Offset: sec(s - 2), End: sec(s - 2)})
			k.BossCasts = append(k.BossCasts, warcraftlogs.BossCast{AbilityID: 77, Name: "Slam", Offset: sec(s - 2), End: sec(s - 2)})
		}
		for s := 0.0; s < 240; s += 2 {
			k.Casts = append(k.Casts, warcraftlogs.Cast{AbilityID: 133, Name: "Fireball", Offset: sec(s), End: sec(s), Target: target, TargetIsBoss: true})
		}
		kills = append(kills, k)
	}
	return kills
}

// killsBy answers Kills from a list for each difficulty, cut to what is asked.
func killsBy(difficulty map[int][]warcraftlogs.Kill, asked *[]warcraftlogs.KillQuery) fakeWCL {
	return fakeWCL{
		raids: func(context.Context) ([]warcraftlogs.Raid, error) { return raidList(), nil },
		kills: func(_ context.Context, q warcraftlogs.KillQuery, _ knowledge.Knowledge) (*warcraftlogs.KillSet, error) {
			if asked != nil {
				*asked = append(*asked, q)
			}
			all := difficulty[q.Difficulty]
			return &warcraftlogs.KillSet{Kills: all[:min(len(all), q.Size)]}, nil
		},
	}
}

// planned starts a plan, waits for it and returns the page.
func planned(t *testing.T, s *Server, target string) string {
	t.Helper()
	if rec := serve(s, "POST", target); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != target {
		t.Fatalf("POST %s = %d to %q, want 303 back to itself", target, rec.Code, rec.Header().Get("Location"))
	}
	s.plans.wg.Wait()
	return opened(t, s, target)
}

func opened(t *testing.T, s *Server, target string) string {
	t.Helper()
	rec := serve(s, "GET", target)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", target, rec.Code)
	}
	page := strings.Join(strings.Fields(html.UnescapeString(rec.Body.String())), " ")
	for _, bad := range []string{"ZgotmplZ", "<no value>"} {
		if strings.Contains(page, bad) {
			t.Errorf("%s carries %s", target, bad)
		}
	}
	return page
}

func mustSay(t *testing.T, page string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(page, w) {
			t.Errorf("the page does not say %q", w)
		}
	}
}

// What a player does: open a boss they have never pulled, press start, read.
// Opening the page spends nothing until they do, and the next person to open it
// waits for nothing.
func TestAPlanBeforeTheFirstPull(t *testing.T) {
	var asked []warcraftlogs.KillQuery
	s := newTestServer(t, killsBy(map[int][]warcraftlogs.Kill{5: killsOn("Zul'jan", 12)}, &asked))

	mustSay(t, opened(t, s, mythicPlan), "The Coiled Altar", "Mythic", "Make the plan")
	if len(asked) != 0 {
		t.Fatal("opening the page read kills; only the button may")
	}
	page := planned(t, s, mythicPlan)
	mustSay(t, page,
		"12 best Fire Mage kills",
		"When to press Combustion", "As soon as it's back.",
		"1:12", "2 seconds after <a", "spell=77?dd=16", // what to watch for, with its tooltip
		"Zul'jan",
		"What goes with each Combustion", "What to do:", "Meteor",
		"tooltips.js")
	// The picture's marks are explained: a diamond is Meteor here, and nobody
	// in these kills drank a potion, so there is no circle to explain.
	if !strings.Contains(page, `<span class="middle"></span>Meteor</li>`) || strings.Contains(page, `<span class="middle"></span>Potion</li>`) {
		t.Error("the legend does not name the marks that are in the picture, and only those")
	}
	mustSay(t, page, "8 in 10 better players press it here", "The boss casts it")
	if strings.Contains(page, "too far apart to say when") {
		t.Error("the legend explains a mark that is not in the picture")
	}
	if !strings.Contains(page, `<table>`) || strings.Contains(page, "Make the plan") {
		t.Error("the finished page has no table, or still asks to be started")
	}
	serve(s, "POST", mythicPlan)
	s.plans.wg.Wait()
	if len(asked) != 1 {
		t.Errorf("the kills were asked for %d times, want once for everybody", len(asked))
	}
	if q := asked[0]; q.Player != "" || q.Encounter != 3429 || q.Class != "Mage" || q.Spec != "Fire" {
		t.Errorf("asked for %+v", q)
	}
}

// From twelve kills on two bosses neither start has the eight it needs. From
// twenty-four one does here, and the other says how many it has.
func TestEachStartHasItsOwnPlan(t *testing.T) {
	var kills []warcraftlogs.Kill
	fangs, scales := killsOn("Vexhul", 17), killsOn("Ithraz", 7)
	for i := range 17 {
		kills = append(kills, fangs[i])
		if i < len(scales) {
			kills = append(kills, scales[i])
		}
	}
	var asked []warcraftlogs.KillQuery
	s := newTestServer(t, killsBy(map[int][]warcraftlogs.Kill{5: kills}, &asked))
	const target = "/boss/3421/5/Mage/Fire"
	page := planned(t, s, target)
	if len(asked) != 2 || asked[0].Size != 12 || asked[1].Size != 24 {
		t.Fatalf("asked for %+v, want 12 kills and then 24", asked)
	}
	mustSay(t, page, "Which boss will you start on?", "17 of the 24", "As soon as it's back.", "?start=Ithraz")
	other := opened(t, s, target+"?start=Ithraz")
	mustSay(t, other, "There's no plan yet.", "who start on Ithraz. So far there are 7.")
	if strings.Contains(other, "7 of the 24") {
		t.Error("says where the plan comes from when there is none")
	}
}

// In the first weeks of a raid hardly anybody has killed it on Mythic. The
// numbers in the tooltips are still Mythic's, which is what the player faces.
func TestHeroicStandsInForMythic(t *testing.T) {
	s := newTestServer(t, killsBy(map[int][]warcraftlogs.Kill{5: killsOn("Zul'jan", 7), 4: killsOn("Zul'jan", 12)}, nil))
	page := planned(t, s, mythicPlan)
	mustSay(t, page, "There aren't enough Mythic kills by better players yet, so this is the plan from Heroic.", "As soon as it's back.", "spell=77?dd=16")

	s = newTestServer(t, killsBy(map[int][]warcraftlogs.Kill{5: killsOn("Zul'jan", 2), 4: killsOn("Zul'jan", 7)}, nil))
	mustSay(t, planned(t, s, mythicPlan), "There's no plan yet.", "So far there are 2.")
	heroic := planned(t, s, heroicPlan)
	mustSay(t, heroic, "There's no plan yet.", "So far there are 7.")
	if strings.Contains(heroic, "plan from") {
		t.Error("something stands in for heroic")
	}
}

func TestKillsFromBeforeThePatchAreSaid(t *testing.T) {
	kills := killsOn("Zul'jan", 10)
	for i := range 4 {
		kills[6+i].EarlierPatch = true
	}
	s := newTestServer(t, killsBy(map[int][]warcraftlogs.Kill{5: kills}, nil))
	mustSay(t, planned(t, s, mythicPlan), "4 of the 10 kills behind this plan are from before the current patch.")
}

// Nobody has written the facts of most specializations. The page says so, and
// spends nothing finding out.
func TestASpecWithoutFactsGetsASentence(t *testing.T) {
	s := newTestServer(t, killsBy(nil, nil))
	page := planned(t, s, "/boss/3429/5/Priest/Holy")
	mustSay(t, page, "There's no plan for Holy Priest yet")
	if strings.Contains(page, "<form") || len(s.plans.jobs) != 0 {
		t.Error("offers to make a plan nobody can make")
	}
}

func TestALinkThatIsNoPlan(t *testing.T) {
	s := newTestServer(t, killsBy(nil, nil))
	for target, want := range map[string]int{
		"/boss/altar/5/Mage/Fire":  http.StatusBadRequest,
		"/boss/3429/3/Mage/Fire":   http.StatusBadRequest,
		"/boss/3429/5/Mage/Water":  http.StatusBadRequest,
		"/boss/999999/5/Mage/Fire": http.StatusNotFound,
	} {
		for _, method := range []string{"GET", "POST"} {
			if rec := serve(s, method, target); rec.Code != want {
				t.Errorf("%s %s = %d, want %d", method, target, rec.Code, want)
			}
		}
	}
	if len(s.plans.jobs) != 0 {
		t.Error("a bad link started work")
	}
}

// Sixty requests leave room for one to fail. The page says what happened, and
// trying again tries again: a failure that was kept like an answer would be
// handed back for half an hour.
func TestAFailedPlanCanBeTriedAgain(t *testing.T) {
	wcl := killsBy(map[int][]warcraftlogs.Kill{5: killsOn("Zul'jan", 12)}, nil)
	works := wcl.kills
	var failing atomic.Bool
	failing.Store(true)
	wcl.kills = func(ctx context.Context, q warcraftlogs.KillQuery, k knowledge.Knowledge) (*warcraftlogs.KillSet, error) {
		if failing.Load() {
			return nil, &warcraftlogs.BudgetError{ResetIn: 12 * time.Minute}
		}
		return works(ctx, q, k)
	}
	s := newTestServer(t, wcl)
	mustSay(t, planned(t, s, mythicPlan), "The plan could not be made.", "Try again in about 12 minutes", "Try again</button>")

	failing.Store(false)
	mustSay(t, planned(t, s, mythicPlan), "As soon as it's back.")
}

// The second dozen can fail when the first is in hand. What was read is shown,
// and the page says it isn't everything.
func TestWhatCouldBeReadIsShown(t *testing.T) {
	wcl := killsBy(map[int][]warcraftlogs.Kill{5: append(killsOn("Vexhul", 9), killsOn("Ithraz", 3)...)}, nil)
	works := wcl.kills
	wcl.kills = func(ctx context.Context, q warcraftlogs.KillQuery, k knowledge.Knowledge) (*warcraftlogs.KillSet, error) {
		if q.Size > 12 {
			return nil, &warcraftlogs.APIError{Status: 503}
		}
		return works(ctx, q, k)
	}
	mustSay(t, planned(t, newTestServer(t, wcl), "/boss/3421/5/Mage/Fire"),
		"This plan is missing something.", "9 of the 12", "As soon as it's back.", "Try again</button>")
}

// A browser asks every second while the plan is made.
func TestPollingAPlanSpendsNothing(t *testing.T) {
	s := newTestServer(t, fakeWCL{raids: func(context.Context) ([]warcraftlogs.Raid, error) {
		t.Error("a poll asked Warcraft Logs something")
		return nil, errNotStubbed
	}})
	req := httptest.NewRequest("GET", mythicPlan, nil)
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":""`) {
		t.Errorf("a poll for a plan nobody started = %d %s, want idle", rec.Code, rec.Body.String())
	}
}

// The limit is there for Warcraft Logs, which does not care which page asks.
func TestPlansAndAnalysesShareTheirSlots(t *testing.T) {
	s := newTestServer(t, killsBy(nil, nil))
	for range jobSlots {
		s.jobs.slots <- struct{}{}
	}
	if rec := serve(s, "POST", mythicPlan); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a plan started beside %d running analyses: %d, want 503", jobSlots, rec.Code)
	}
}

// The way in, for whoever nobody sent a link: the bosses of the raid people are
// in, each linking to a page that exists.
func TestTheFrontPageLinksToThePlans(t *testing.T) {
	s := newTestServer(t, killsBy(nil, nil))
	page := opened(t, s, "/")
	mustSay(t, page, "The Venomous Abyss", "The Coiled Altar", "The Twin Fangs")
	if strings.Contains(page, "Chimaerus") {
		t.Error("lists a boss of last season")
	}
	links := regexp.MustCompile(`href="(/boss/[^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(links) != 4 {
		t.Fatalf("%d links, want heroic and Mythic for two bosses", len(links))
	}
	for _, l := range links {
		opened(t, s, l[1])
	}
}

// The list of bosses is an extra. Without it the form still works, and a plan
// has lost its title and nothing else.
func TestThePagesWorkWithoutTheListOfRaids(t *testing.T) {
	wcl := killsBy(map[int][]warcraftlogs.Kill{5: killsOn("Zul'jan", 12)}, nil)
	wcl.raids = func(context.Context) ([]warcraftlogs.Raid, error) { return nil, errors.New("down") }
	s := newTestServer(t, wcl)
	mustSay(t, opened(t, s, "/"), "Analyze</button>", "The list of bosses could not be loaded.")
	mustSay(t, planned(t, s, mythicPlan), "Boss 3429", "As soon as it's back.")
}

// While Warcraft Logs hangs, the front page must not.
func TestTheFrontPageDoesNotWaitLongForTheRaids(t *testing.T) {
	tpl, err := ParseTemplates()
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		s := New(fakeWCL{raids: func(context.Context) ([]warcraftlogs.Raid, error) { <-release; return nil, nil }}, tpl, quietLog())
		start := time.Now()
		mustSay(t, opened(t, s, "/"), "Analyze</button>", "could not be loaded")
		if took := time.Since(start); took > raidsWait {
			t.Errorf("the front page took %v", took)
		}
		close(release)
	})
}
