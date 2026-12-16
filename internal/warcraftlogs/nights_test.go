package warcraftlogs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"wowinsight/internal/knowledge"
)

// evening is when the raid in these tests starts, days before or after the
// first one.
func evening(day int) time.Time {
	return time.Date(2026, 11, 1, 19, 0, 0, 0, time.UTC).AddDate(0, 0, day)
}

// fakeNights is a season of reports, in which the player is Testmage of
// Testrealm. It notes what it was asked.
type fakeNights struct {
	found   []reportSpan // what the character search answers
	reports map[string]*bossReport
	rosters map[string][]Actor
	errs    map[string]error // by report code, or "search"

	mu     sync.Mutex
	opened []string // the reports looked into
	read   [][]int  // the fights of each nightPulls call
}

func newFakeNights() *fakeNights {
	return &fakeNights{reports: map[string]*bossReport{}, rosters: map[string][]Actor{}, errs: map[string]error{}}
}

// add puts a report into the season: its logger ran for the given time, and
// the pulls are minutes into it, about five minutes long each. The player's actor id
// differs between reports, as it does.
func (f *fakeNights) add(code string, start time.Time, ran time.Duration, pullsAt ...int) *bossReport {
	actor := 10 + len(f.reports)
	r := &bossReport{start: start, end: start.Add(ran), zone: 53, regionID: 2, region: "EU"}
	for i, m := range pullsAt {
		from := float64(m) * 60000
		r.fights = append(r.fights, bossFight{Fight: Fight{ID: i + 1, StartTime: from, EndTime: from + 300000 + float64(m)*1000, FriendlyPlayers: []int{actor, 99}}})
	}
	f.reports[code] = r
	f.rosters[code] = []Actor{{ID: 99, Name: "Testmage", Server: "Testrealm2"}, {ID: actor, Name: "Testmage", Server: "Testrealm"}}
	f.found = append(f.found, reportSpan{code: code, start: start, end: r.end, zone: 53})
	return r
}

func (f *fakeNights) query(code string) NightsQuery {
	return NightsQuery{Code: code, ActorID: f.rosters[code][1].ID, Encounter: 3421, Difficulty: 5}
}

func (f *fakeNights) realms(context.Context, int) ([]realm, error) {
	return []realm{{"Testrealm2", "testrealm-2"}, {"Testrealm", "testrealm"}}, nil
}

func (f *fakeNights) characterReports(_ context.Context, who character) ([]reportSpan, error) {
	if who != (character{"Testmage", "testrealm", "EU"}) {
		return nil, fmt.Errorf("searched for %+v", who)
	}
	return slices.Clone(f.found), f.errs["search"]
}

func (f *fakeNights) bossFights(_ context.Context, code string, _, _ int) (*bossReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, code)
	if err := f.errs[code]; err != nil {
		return nil, err
	}
	if f.reports[code] == nil {
		return nil, ErrReportNotFound
	}
	return f.reports[code], nil
}

func (f *fakeNights) raiders(_ context.Context, code string, _ time.Time) ([]Actor, error) {
	return f.rosters[code], nil
}

func (f *fakeNights) nightPulls(_ context.Context, pulls []PullAt, _ knowledge.Knowledge) ([]*NightPull, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []int
	var out []*NightPull
	for _, p := range pulls {
		ids = append(ids, p.FightID)
		out = append(out, &NightPull{At: p})
	}
	f.read = append(f.read, ids)
	return out, nil
}

func mustFind(t *testing.T, src nightSource, q NightsQuery) *Nights {
	t.Helper()
	n, err := findNights(context.Background(), src, q)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// where lists a night's pulls as report/fight.
func where(n Night) []string {
	var out []string
	for _, p := range n.Pulls {
		out = append(out, fmt.Sprintf("%s/%d", p.Code, p.FightID))
	}
	return out
}

// T10: a raider pastes tonight's report and sees their other evenings on the
// boss, whoever logged them, newest first and no more than four.
func TestOneReportFindsTheOtherNights(t *testing.T) {
	f := newFakeNights()
	for day := range 6 {
		f.add(fmt.Sprintf("night%d", day), evening(day), 3*time.Hour, 10, 20)
	}
	n := mustFind(t, f, f.query("night5"))
	if !n.Searched || len(n.Nights) != KeepNights {
		t.Fatalf("searched %v, %d nights; want %d", n.Searched, len(n.Nights), KeepNights)
	}
	for i, night := range n.Nights {
		code := fmt.Sprintf("night%d", 5-i)
		if got, want := where(night), []string{code + "/1", code + "/2"}; !slices.Equal(got, want) {
			t.Errorf("night %d is %v, want %v", i, got, want)
		}
		if id := night.Pulls[0].ActorID; id != f.rosters[code][1].ID {
			t.Errorf("in %s the player is actor %d, want %d: the namesake from another realm is somebody else", code, id, f.rosters[code][1].ID)
		}
	}
}

// On seven real pulls of one boss two raiders' logs began 17 to 21 seconds
// apart. Counted twice, a single mistake would look like a habit.
func TestAPullTwoRaidersLoggedCountsOnce(t *testing.T) {
	f := newFakeNights()
	f.add("mine", evening(0), 2*time.Hour, 10, 20)
	// Their logger ran on after the player's stopped, and its clock is behind.
	f.add("theirs", evening(0).Add(-21*time.Second), 3*time.Hour, 10, 20, 130)
	n := mustFind(t, f, f.query("mine"))
	if len(n.Nights) != 1 {
		t.Fatalf("%d nights, want one evening", len(n.Nights))
	}
	if got, want := where(n.Nights[0]), []string{"mine/1", "mine/2", "theirs/3"}; !slices.Equal(got, want) {
		t.Errorf("pulls %v, want %v: each once, from the report the player opened where it has them", got, want)
	}
}

// Two short pulls in a row, seen by two clocks, can overlap by a few seconds.
// They are still two pulls.
func TestTwoPullsInARowAreNotOne(t *testing.T) {
	at := func(code string, start, length time.Duration) PullAt {
		return PullAt{Code: code, Start: evening(0).Add(start), fight: Fight{EndTime: float64(length.Milliseconds())}}
	}
	n := nightsOf([]PullAt{at("a", 0, time.Minute), at("b", 50*time.Second, 62*time.Second)}, nil)
	if len(n) != 1 || len(n[0].Pulls) != 2 {
		t.Errorf("%+v, want one night of two pulls", n)
	}
}

// A logger switched on halfway through a pull has every time in it wrong.
func TestTheWholeLogOfAPullIsTheOneRead(t *testing.T) {
	whole := PullAt{Code: "theirs", Start: evening(0), fight: Fight{EndTime: 300000}}
	late := PullAt{Code: "mine", Start: evening(0).Add(time.Minute), fight: Fight{EndTime: 240000}}
	n := nightsOf([]PullAt{late, whole}, []string{"mine"})
	if len(n) != 1 || len(n[0].Pulls) != 1 || n[0].Pulls[0].Code != "theirs" {
		t.Errorf("%+v, want the one whole log", n)
	}
}

// Tonight's report is open while the raid is pulling. A pull still going on
// has no end to judge, one of a few seconds was a reset, and one the player
// sat out is not theirs.
func TestOnlyFinishedPullsThePlayerWasInCount(t *testing.T) {
	f := newFakeNights()
	r := f.add("tonight", evening(0), 2*time.Hour, 10, 20, 30, 40, 50)
	r.fights[1].inProgress = true
	r.fights[2].EndTime = r.fights[2].StartTime + 29999
	r.fights[3].FriendlyPlayers = []int{99}
	n := mustFind(t, f, f.query("tonight"))
	if len(n.Nights) != 1 || !slices.Equal(where(n.Nights[0]), []string{"tonight/1", "tonight/5"}) {
		t.Errorf("%+v, want pulls 1 and 5 only", n.Nights)
	}
}

// A raid that goes on past midnight is one night.
func TestANightIsAnEveningNotADate(t *testing.T) {
	f := newFakeNights()
	f.add("late", evening(0).Add(4*time.Hour), 3*time.Hour, 10, 100) // 23:10 and 00:40
	if n := mustFind(t, f, f.query("late")); len(n.Nights) != 1 {
		t.Errorf("%d nights, want 1", len(n.Nights))
	}
}

// Each report looked into costs a point, and most evenings are spent on other
// bosses. A log that ran inside one without the boss is not asked, unless the
// longer one could not be read.
func TestALogInsideOneWithoutTheBossIsNotAsked(t *testing.T) {
	season := func() *fakeNights {
		f := newFakeNights()
		f.add("opened", evening(7), 3*time.Hour, 10)
		f.add("inner", evening(0).Add(time.Hour), time.Hour, 10)
		f.add("outer", evening(0), 3*time.Hour)
		return f
	}
	f := season()
	mustFind(t, f, f.query("opened"))
	if slices.Contains(f.opened, "inner") {
		t.Errorf("looked into %v; the inner one ran while the outer saw no such boss", f.opened)
	}

	f = season()
	f.errs["outer"] = ErrReportNotFound
	n := mustFind(t, f, f.query("opened"))
	if len(n.Nights) != 2 || n.Nights[1].Pulls[0].Code != "inner" || n.Skipped != 1 {
		t.Errorf("%+v; a private log must be counted, and the one inside it read instead", n)
	}
}

// On a real evening a log that ran for four hours had one pull of two, and a
// shorter one inside it had the other.
func TestAPullTheLongestLogMissedIsFound(t *testing.T) {
	f := newFakeNights()
	f.add("opened", evening(7), 3*time.Hour, 10)
	f.add("inner", evening(0).Add(time.Hour), time.Hour, 20)
	f.add("outer", evening(0), 3*time.Hour, 10)
	n := mustFind(t, f, f.query("opened"))
	if len(n.Nights) != 2 || !slices.Equal(where(n.Nights[1]), []string{"outer/1", "inner/1"}) {
		t.Errorf("%+v, want both pulls of the first evening", n.Nights)
	}
}

// One raider's computer was half an hour ahead, so their log of a pull overlaps
// nobody else's. Its length still gives it away.
func TestAPullLoggedWithAWrongClockCountsOnce(t *testing.T) {
	at := func(code string, start time.Duration, ms float64) PullAt {
		return PullAt{Code: code, Start: evening(0).Add(start), fight: Fight{EndTime: ms}}
	}
	n := nightsOf([]PullAt{
		at("a", 0, 390385), at("a", 510*time.Second, 395916),
		at("b", 30*time.Minute, 390421), at("b", 30*time.Minute+510*time.Second, 395973),
	}, nil)
	if len(n) != 1 || len(n[0].Pulls) != 2 {
		t.Errorf("%+v, want one night of two pulls", n)
	}
}

// Dungeon reports cannot have the boss, and nothing older than the fourth
// night is worth a point.
func TestTheSearchStopsWhenItHasEnough(t *testing.T) {
	f := newFakeNights()
	for day := range 20 {
		f.add(fmt.Sprintf("night%d", day), evening(day), 3*time.Hour, 10)
	}
	f.found[18].zone = 55
	mustFind(t, f, f.query("night19"))
	if slices.Contains(f.opened, "night18") {
		t.Error("looked into a report of another zone")
	}
	if len(f.opened) > 1+KeepNights+peerConcurrency {
		t.Errorf("looked into %d reports for %d nights", len(f.opened), KeepNights)
	}
}

// The search lists a hundred reports, and Warcraft Logs may not know a report
// is the player's. One they paste is used, however old, and so is the opened.
func TestAReportCanBeAddedByHand(t *testing.T) {
	f := newFakeNights()
	for day := range 8 {
		f.add(fmt.Sprintf("night%d", day), evening(day), 3*time.Hour, 10)
	}
	f.found = f.found[2:] // the two oldest are the ones it misses
	q := f.query("night1")
	q.Added = []string{"night0", "nowhere"}
	n := mustFind(t, f, q)
	var got []string
	for _, night := range n.Nights {
		got = append(got, night.Pulls[0].Code)
	}
	if want := []string{"night7", "night6", "night1", "night0"}; !slices.Equal(got, want) {
		t.Errorf("nights %v, want %v", got, want)
	}
	if !slices.Equal(n.Unusable, []string{"nowhere"}) {
		t.Errorf("unusable %v, want the one that gave nothing", n.Unusable)
	}
}

// A hidden character still gets tonight, and the page can say to add the rest.
func TestAHiddenCharacterStillHasTheOpenedReport(t *testing.T) {
	f := newFakeNights()
	f.add("night0", evening(0), 3*time.Hour, 10)
	f.add("night1", evening(1), 3*time.Hour, 10)
	f.errs["search"] = errNoCharacter
	n := mustFind(t, f, f.query("night1"))
	if n.Searched || len(n.Nights) != 1 {
		t.Errorf("searched %v, %d nights; want the opened one alone, and to say so", n.Searched, len(n.Nights))
	}
}

// A spent budget halfway through the search is not "no other nights".
func TestAnotherFailureFailsTheSearch(t *testing.T) {
	f := newFakeNights()
	f.add("night0", evening(0), 3*time.Hour, 10)
	f.add("night1", evening(1), 3*time.Hour, 10)
	f.errs["night0"] = ErrRateLimited
	if _, err := findNights(context.Background(), f, f.query("night1")); !errors.Is(err, ErrRateLimited) {
		t.Errorf("err = %v, want the rate limit", err)
	}
}

// Reading a night again costs nothing, and when tonight's report has grown
// only its new pulls are read: the refresh in a raid break (T12) rests on it.
func TestOnlyPullsNobodyHasReadAreRead(t *testing.T) {
	f := newFakeNights()
	f.add("tonight", evening(0), 3*time.Hour, 10, 20)
	cache := NewCache(&fakeSource{nightSource: f})
	ctx := context.Background()
	read := func() []NightPull {
		t.Helper()
		n, err := cache.Nights(ctx, f.query("tonight"))
		if err != nil {
			t.Fatal(err)
		}
		pulls, err := cache.NightPulls(ctx, n.Nights[0], fire)
		if err != nil {
			t.Fatal(err)
		}
		return pulls
	}
	read()
	opened := len(f.opened)
	if read(); len(f.read) != 1 || len(f.opened) != opened {
		t.Fatalf("a second look read %v and looked into %d reports, want nothing new", f.read[1:], len(f.opened)-opened)
	}

	id := f.rosters["tonight"][1].ID
	grown := *f.reports["tonight"]
	grown.fights = append(slices.Clone(grown.fights), bossFight{Fight: Fight{ID: 3, StartTime: 1800000, EndTime: 2100000, FriendlyPlayers: []int{id}}})
	f.reports["tonight"] = &grown
	cache.bossReports = newStore[bossReportKey, *bossReport](maxBossReports) // its minute is up
	pulls := read()
	if want := [][]int{{1, 2}, {3}}; !reflect.DeepEqual(f.read, want) {
		t.Errorf("read %v, want %v", f.read, want)
	}
	for i, p := range pulls {
		if p.At.FightID != i+1 {
			t.Errorf("pull %d is fight %d; want the order they were played in", i+1, p.At.FightID)
		}
	}
}

// A finished report is kept for the day: a search reads dozens of them. One
// that may still be growing is not.
func TestAReportStillGrowingIsNotKept(t *testing.T) {
	c := NewCache(&fakeSource{})
	if got := c.reportKept(time.Now().Add(-time.Hour)); got != reportTTL {
		t.Errorf("a report from an hour ago is kept %v, want %v", got, reportTTL)
	}
	if got := c.reportKept(time.Now().Add(-48 * time.Hour)); got != nightTTL {
		t.Errorf("an old report is kept %v, want %v", got, nightTTL)
	}
}

// After a fifth of 20 raiders had died, 162 real wipes went on for another 17
// seconds in which nobody's presses mean anything.
func TestWhenAPullWasLost(t *testing.T) {
	const me = 1
	raid := make([]int, 20)
	for i := range raid {
		raid[i] = i + 1
	}
	dies := func(who int, sec float64) event {
		return event{Timestamp: 1000 + sec*1000, Type: "death", TargetID: who}
	}
	for _, tc := range []struct {
		name       string
		killed     bool
		deaths     []event
		died, lost time.Duration
	}{
		{"the player died first", false, []event{dies(me, 40), dies(2, 50)}, 40 * time.Second, 40 * time.Second},
		{"a quarter of the raid was dead", false, []event{dies(2, 10), dies(3, 20), dies(4, 30), dies(5, 60), dies(6, 70), dies(me, 80)}, 80 * time.Second, 70 * time.Second},
		{"one raider dying twice is one raider", false, []event{dies(2, 10), dies(2, 20), dies(2, 30), dies(2, 40), dies(2, 50)}, 0, 100 * time.Second},
		{"a pet is not a raider", false, []event{dies(101, 1), dies(102, 2), dies(103, 3), dies(104, 4), dies(105, 5)}, 0, 100 * time.Second},
		{"nobody died", false, nil, 0, 100 * time.Second},
		{"a kill was not lost", true, []event{dies(me, 40)}, 40 * time.Second, 0},
	} {
		at := PullAt{ActorID: me, Killed: tc.killed, raiders: raid, fight: Fight{StartTime: 1000, EndTime: 101000}}
		if died, lost := lostAt(tc.deaths, at); died != tc.died || lost != tc.lost {
			t.Errorf("%s: died %v, lost %v; want %v and %v", tc.name, died, lost, tc.died, tc.lost)
		}
	}
}

// nightAPI answers as the real API does, for a player from a realm whose name
// is not in Latin letters: one report of two pulls, whose casts take two pages.
type nightAPI struct {
	mu       sync.Mutex
	vars     map[string][]map[string]any // by operation
	archived bool
	// stuck makes every page of events point at itself.
	stuck bool
}

func (a *nightAPI) start(t *testing.T) *Client {
	t.Helper()
	a.vars = map[string][]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":3600}`))
			return
		}
		var body struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		_ = decodeJSON(r, &body)
		a.mu.Lock()
		a.vars[body.OperationName] = append(a.vars[body.OperationName], body.Variables)
		a.mu.Unlock()
		_, _ = w.Write([]byte(a.answer(body.OperationName, body.Variables)))
	}))
	t.Cleanup(srv.Close)
	return New("id", "secret", WithBaseURL(srv.URL+"/token", srv.URL+"/api"))
}

func (a *nightAPI) answer(op string, vars map[string]any) string {
	report := func(s string) string { return `{"data":{"reportData":{"report":{` + s + `}}}}` }
	switch op {
	case "BossFights":
		if a.archived {
			return report(`"startTime":1,"endTime":2,"archiveStatus":{"isArchived":true,"isAccessible":false},"fights":[{"id":4,"startTime":0,"endTime":60000}]`)
		}
		return report(`"startTime":1000000000,"endTime":1000600000,"region":{"id":2,"slug":"EU"},"zone":{"id":53},
			"archiveStatus":{"isArchived":false,"isAccessible":true},"fights":[
			{"id":4,"kill":false,"startTime":100000,"endTime":160000,"inProgress":false,"friendlyPlayers":[5,8]},
			{"id":6,"kill":true,"startTime":300000,"endTime":360000,"inProgress":false,"friendlyPlayers":[5,8]}]`)
	case "MasterData":
		return report(`"masterData":{"abilities":[{"gameID":133,"name":"Fireball"},{"gameID":900,"name":"Bloodrite"}],
			"actors":[{"id":5,"name":"Testmage","subType":"Mage","server":"ТестовыйМир"},{"id":8,"name":"Testpriest","subType":"Priest","server":"Testrealm"}],
			"npcs":[{"id":30,"name":"Zul'jan","subType":"Boss","gameID":77}]}`)
	case "Realms":
		if vars["page"] == 1.0 {
			return `{"data":{"worldData":{"region":{"servers":{"has_more_pages":true,"data":[{"normalizedName":"Testrealm","slug":"testrealm"}]}}}}}`
		}
		return `{"data":{"worldData":{"region":{"servers":{"has_more_pages":false,"data":[{"normalizedName":"ТестовыйМир","slug":"test-world"}]}}}}}`
	case "CharacterReports":
		return `{"data":{"characterData":{"character":{"recentReports":{"data":[{"code":"ExampleReport123","startTime":1000000000,"endTime":1000600000,"zone":{"id":53}},
			{"code":"ExampleReport124","startTime":1,"endTime":2,"zone":null}]}}}}}`
	case "PullDamage":
		return report(fmt.Sprintf(`"damage":{"data":{"series":[{"name":"Zul'jan","id":30,"pointStart":%v,"pointInterval":30000,"data":[%v,0]}]}}`, vars["start"], vars["id"]))
	}
	// NightEvents: a stream not asked for is not in the answer.
	const tail = `"fights":[{"id":4,"encounterID":3421,"phaseTransitions":[{"id":1,"startTime":100000}]},
		{"id":6,"encounterID":3421,"phaseTransitions":[{"id":1,"startTime":300000},{"id":2,"startTime":330000}]}],
		"phases":[{"encounterID":3421,"phases":[{"id":1,"name":"Stage One"},{"id":2,"name":"Stage Two"}]}]`
	if a.stuck {
		return report(fmt.Sprintf(`"casts":{"data":[],"nextPageTimestamp":%v},`, vars["castsFrom"]) + tail)
	}
	if vars["castsFrom"] != 100000.0 {
		return report(`"casts":{"data":[{"timestamp":305000,"type":"cast","sourceID":5,"targetID":30,"abilityGameID":133,"fight":6}],"nextPageTimestamp":null},` + tail)
	}
	return report(`"casts":{"data":[{"timestamp":102000,"type":"cast","sourceID":5,"targetID":30,"abilityGameID":133,"fight":4},
			{"timestamp":302000,"type":"cast","sourceID":5,"targetID":30,"abilityGameID":133,"fight":6}],"nextPageTimestamp":305000},
		"bossCasts":{"data":[{"timestamp":110000,"type":"cast","sourceID":30,"abilityGameID":900,"fight":4}],"nextPageTimestamp":null},
		"health":{"data":[{"timestamp":303000,"type":"damage","sourceID":5,"targetID":30,"abilityGameID":11366,"fight":6,"resourceActor":2,"hitPoints":89,"maxHitPoints":100}],"nextPageTimestamp":null},
		"deaths":{"data":[{"timestamp":140000,"type":"death","targetID":5,"fight":4}],"nextPageTimestamp":null},` + tail)
}

func (a *nightAPI) read(t *testing.T) ([]NightPull, error) {
	t.Helper()
	c := a.start(t)
	n, err := c.Nights(context.Background(), NightsQuery{Code: "ExampleReport123", ActorID: 5, Encounter: 3421, Difficulty: 5})
	if err != nil {
		t.Fatal(err)
	}
	if !n.Searched || len(n.Nights) != 1 {
		t.Fatalf("%+v, want one night, found by a search", n)
	}
	return c.NightPulls(context.Background(), n.Nights[0], fire)
}

// A player on a Russian realm is searched for by its slug, which is on the
// second page of the list.
func TestARealmInAnotherAlphabetIsFound(t *testing.T) {
	api := &nightAPI{}
	if _, err := api.read(t); err != nil {
		t.Fatal(err)
	}
	asked := api.vars["CharacterReports"]
	if len(asked) != 1 || asked[0]["realm"] != "test-world" || asked[0]["region"] != "EU" {
		t.Errorf("searched with %v, want realm test-world in EU", asked)
	}
}

// 24 real pulls had 10,014 casts against a page of 10,000: the last pull of a
// night would have lost its end. A later page asks only for what had more.
func TestANightIsReadToItsEndAndSplitIntoPulls(t *testing.T) {
	api := &nightAPI{}
	pulls, err := api.read(t)
	if err != nil {
		t.Fatal(err)
	}
	if len(pulls) != 2 {
		t.Fatalf("%d pulls, want 2", len(pulls))
	}
	wipe, kill := pulls[0], pulls[1]
	if len(wipe.Casts) != 1 || len(kill.Casts) != 2 || kill.Casts[1].Offset != 5*time.Second {
		t.Errorf("casts %+v and %+v; want one, and two with the second page's at 5s", wipe.Casts, kill.Casts)
	}
	if wipe.Killed || wipe.LostAt != 40*time.Second || wipe.DiedAt != 40*time.Second || !kill.Killed || kill.LostAt != 0 {
		t.Errorf("wipe lost at %v, kill at %v; want 40s, when the player died, and never", wipe.LostAt, kill.LostAt)
	}
	if len(wipe.BossCasts) != 1 || len(kill.BossCasts) != 0 || len(wipe.Health) != 0 || len(kill.Health) != 1 {
		t.Error("an event is in a pull it did not happen in")
	}
	if len(wipe.Stages) != 1 || len(kill.Stages) != 2 || kill.Stages[1].Name != "Stage Two" || kill.Stages[1].Start != 30*time.Second {
		t.Errorf("stages %+v and %+v, want each pull's own", wipe.Stages, kill.Stages)
	}
	if len(kill.Damage) != 1 || kill.Damage[0].DPS.Points[0].DPS != 6 {
		t.Errorf("damage %+v, want fight 6's", kill.Damage)
	}

	asked := api.vars["NightEvents"]
	if len(asked) != 2 {
		t.Fatalf("%d requests for events, want 2", len(asked))
	}
	second := asked[1]
	if second["withCasts"] != true || second["withBossCasts"] != false || second["withHealth"] != false || second["withDeaths"] != false {
		t.Errorf("the second page asked for %v, want the casts alone", second)
	}
	if second["castsFrom"] != 305000.0 || second["end"] != 360000.0 {
		t.Errorf("the second page is from %v to %v; without both it comes back short", second["castsFrom"], second["end"])
	}
}

// A cursor that does not move must end in an error, not in half a night.
func TestEventsThatDoNotAdvanceAreAnError(t *testing.T) {
	api := &nightAPI{stuck: true}
	if _, err := api.read(t); !errors.Is(err, ErrUpstream) {
		t.Errorf("err = %v, want an upstream failure", err)
	}
}

// An archived report still lists its pulls, and refuses everything in them. It
// is skipped like a private one, not found out about a night later.
func TestAnArchivedReportCannotBeRead(t *testing.T) {
	api := &nightAPI{archived: true}
	if _, err := api.start(t).bossFights(context.Background(), "ExampleReport123", 3421, 5); !errors.Is(err, ErrReportNotFound) {
		t.Errorf("err = %v, want the report not to be there", err)
	}
}

// What leaves the package has report codes, for the links back, and must not
// gain a name.
func TestANightCarriesNoNames(t *testing.T) {
	for _, ty := range []reflect.Type{reflect.TypeFor[Nights](), reflect.TypeFor[Night](), reflect.TypeFor[PullAt](), reflect.TypeFor[NightPull]()} {
		for f := range ty.Fields() {
			if f.Type.Kind() == reflect.String && f.Name != "Code" {
				t.Errorf("%s.%s is a string nobody has answered for", ty.Name(), f.Name)
			}
		}
	}
}
