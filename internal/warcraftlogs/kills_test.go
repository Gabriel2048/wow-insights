package warcraftlogs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"wowinsight/internal/knowledge"
)

func killQuery() KillQuery {
	return KillQuery{Encounter: 3429, Difficulty: 5, Class: "Mage", Spec: "Fire", Size: 12, Player: "Testmage"}
}

// rankedKills returns n rows of a rankings page, their names starting with
// prefix, so that two pages can hold different players.
func rankedKills(prefix string, n int) []rankedPeer {
	rows := make([]rankedPeer, 0, n)
	for i := 1; i <= n; i++ {
		rows = append(rows, rankedPeer{rank: i, ref: peerRef{Code: fmt.Sprintf("%sReport%d", prefix, i), Fight: 7, Name: fmt.Sprintf("%s%d", prefix, i)}})
	}
	return rows
}

func ranks(set *KillSet) []int {
	var out []int
	for _, k := range set.Kills {
		out = append(out, k.Rank)
	}
	return out
}

// **No kill that leaves this package can say whose it is.** The strings in one
// are the game's: spells, NPCs and stages. Each is listed here with what it
// holds, so a new string field — the only way a name, a realm, a guild or a
// report code could travel — fails until somebody has answered for it.
func TestNothingInAKillCanCarryAName(t *testing.T) {
	game := map[string]string{
		"Cast.Name":           "a spell",
		"Cast.Proc":           "an aura, from the knowledge tables",
		"Cast.ProcExpired":    "an aura, from the knowledge tables",
		"Cast.Target":         "an NPC, found in the report's NPC table",
		"BossCast.Name":       "a spell",
		"BossCast.Source":     "an NPC, found in the report's NPC table",
		"Phase.Name":          "a stage of the encounter",
		"TargetDamage.Target": "an NPC, found in the report's NPC table",
		"HealthPoint.Target":  "a boss, found in the report's NPC table",
		"Pause.Reason":        "one of this package's own constants",
		// The one that is not the game's (#118). It is unexported, so nothing
		// outside this package can read it; JSON leaves it out, and String and
		// GoString print "a pull" in its place.
		"PullRef.code": "a report code the lookups go back to, readable only in this package",
	}
	seen := map[reflect.Type]bool{}
	var walk func(ty reflect.Type, at string)
	walk = func(ty reflect.Type, at string) {
		switch ty.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			walk(ty.Elem(), at)
		case reflect.Struct:
			if seen[ty] {
				return
			}
			seen[ty] = true
			for f := range ty.Fields() {
				walk(f.Type, ty.Name()+"."+f.Name)
			}
		case reflect.String:
			if game[at] == "" {
				t.Errorf("%s is a string nobody has answered for; a better player's name, realm, guild or report code could travel in it", at)
			}
		case reflect.Map, reflect.Interface, reflect.Func, reflect.Chan:
			t.Errorf("%s is a %s, which could hold anything", at, ty.Kind())
		}
	}
	walk(reflect.TypeFor[KillSet](), "KillSet")
	if !seen[reflect.TypeFor[BossPull]()] {
		t.Fatal("the walk never reached BossPull")
	}
}

// A player good enough to be on the page would otherwise be told to play like
// themselves. Any kill of theirs is left out, whichever report it is in and
// however the name is written.
func TestThePlayersOwnKillIsNeverAmongThem(t *testing.T) {
	rows := rankedKills("Peer", 14)
	rows[2].ref.Name = "TESTMAGE"
	src := &fakeSource{
		ranked: func(int) (rankedPage, error) { return rankedPage{rows: rows}, nil },
		kill: func(r rankedPeer) (*BossPull, error) {
			if strings.EqualFold(r.ref.Name, "Testmage") {
				t.Error("the player's own kill was asked for")
			}
			return &BossPull{}, nil
		},
	}
	set, err := readKills(context.Background(), src, killQuery(), fire)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ranks(set), []int{1, 2, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13}; !slices.Equal(got, want) {
		t.Errorf("ranks %v, want %v: the best twelve who are not the player, best first", got, want)
	}
}

// A private or archived report is nobody's fault. It is counted, and the next
// player down takes its place, so a plan is still made from as many as it can.
func TestAnUnreadableKillIsCountedAndReplaced(t *testing.T) {
	src := &fakeSource{
		ranked: func(int) (rankedPage, error) { return rankedPage{rows: rankedKills("Peer", 20)}, nil },
		kill: func(r rankedPeer) (*BossPull, error) {
			switch r.rank {
			case 2:
				return nil, fmt.Errorf("%w: private", ErrReportNotFound)
			case 13:
				return nil, errPeerMissing
			}
			return &BossPull{}, nil
		},
	}
	set, err := readKills(context.Background(), src, killQuery(), fire)
	if err != nil {
		t.Fatalf("an unreadable kill failed the rest: %v", err)
	}
	if got, want := ranks(set), []int{1, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 14}; !slices.Equal(got, want) {
		t.Errorf("ranks %v, want %v", got, want)
	}
	if set.Skipped != 2 {
		t.Errorf("skipped %d, want 2", set.Skipped)
	}
}

// A page of nothing but private reports must not be read to its end: each
// refusal costs a point of a budget everybody shares.
func TestReplacingUnreadableKillsIsBounded(t *testing.T) {
	src := &fakeSource{
		ranked: func(int) (rankedPage, error) { return rankedPage{rows: rankedKills("Peer", 100)}, nil },
		kill:   func(rankedPeer) (*BossPull, error) { return nil, ErrReportNotFound },
	}
	set, err := readKills(context.Background(), src, killQuery(), fire)
	if err != nil {
		t.Fatal(err)
	}
	if got := src.killPulls.Load(); got != 24 || set.Skipped != 24 {
		t.Errorf("asked for %d kills and skipped %d, want 24: twice as many as wanted, then stop", got, set.Skipped)
	}
}

// Anything else going wrong is not about one kill — the budget, or the API
// being down — and a plan from whatever arrived first would look like a plan.
func TestAnyOtherFailureFailsTheKills(t *testing.T) {
	src := &fakeSource{
		ranked: func(int) (rankedPage, error) { return rankedPage{rows: rankedKills("Peer", 12)}, nil },
		kill: func(r rankedPeer) (*BossPull, error) {
			if r.rank == 5 {
				return nil, ErrRateLimited
			}
			return &BossPull{}, nil
		},
	}
	if _, err := readKills(context.Background(), src, killQuery(), fire); !errors.Is(err, ErrRateLimited) {
		t.Errorf("err = %v, want the rate limit to surface", err)
	}
}

// On patch day the rankings start again from nothing, and a raider opening a
// boss that week still gets a plan, from the rankings before. Those kills say
// so, and come after the current ones.
func TestTheRankingsBeforeAreAskedWhenTheNewestHaveFewKills(t *testing.T) {
	pages := map[int]rankedPage{
		0: {rows: rankedKills("New", 7), before: 1},
		1: {rows: append([]rankedPeer{{rank: 1, ref: peerRef{Code: "Other", Fight: 2, Name: "new3"}}}, rankedKills("Old", 12)...)},
	}
	src := &fakeSource{ranked: func(p int) (rankedPage, error) { return pages[p], nil }}
	set, err := readKills(context.Background(), src, killQuery(), fire)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Kills) != 12 {
		t.Fatalf("%d kills, want 12", len(set.Kills))
	}
	for i, k := range set.Kills {
		if k.EarlierPatch != (i >= 7) {
			t.Errorf("kill %d: EarlierPatch = %v; the seven current ones come first", i+1, k.EarlierPatch)
		}
	}
	if got, want := ranks(set)[7:], []int{1, 2, 3, 4, 5}; !slices.Equal(got, want) {
		t.Errorf("earlier ranks %v, want %v", got, want)
	}
	if got := src.killPulls.Load(); got != 12 {
		t.Errorf("read %d kills for 12: somebody on both rankings was read twice", got)
	}
}

// Eight current kills are enough for a plan, and last patch's would only
// dilute them.
func TestTheRankingsBeforeAreLeftAloneWhenThereAreEnough(t *testing.T) {
	src := &fakeSource{ranked: func(p int) (rankedPage, error) {
		if p != 0 {
			t.Errorf("partition %d was asked for", p)
		}
		return rankedPage{rows: rankedKills("New", 8), before: 1}, nil
	}}
	set, err := readKills(context.Background(), src, killQuery(), fire)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Kills) != 8 {
		t.Errorf("%d kills, want the 8 there are", len(set.Kills))
	}
}

// The default partition is the current one, and it is not always the last: a
// finished season in the real list has partitions after its default.
func TestThePartitionBefore(t *testing.T) {
	for _, tc := range []struct {
		name string
		all  []partition
		want int
	}{
		{"two patches in", []partition{{ID: 1}, {ID: 2, Default: true}}, 1},
		{"later ones that are not current", []partition{{ID: 1}, {ID: 2}, {ID: 3, Default: true}, {ID: 4}}, 2},
		{"the first patch", []partition{{ID: 1, Default: true}, {ID: 2}}, 0},
		{"none listed", nil, 0},
	} {
		if got := partitionBefore(tc.all); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}

// The second player to open a boss in a day pays nothing, whoever they are —
// and nor does a private report, which would otherwise be asked for again on
// every visit to hear the same refusal.
func TestAskingAgainTheSameDayCostsNothing(t *testing.T) {
	src := &fakeSource{
		ranked: func(int) (rankedPage, error) { return rankedPage{rows: rankedKills("Peer", 20)}, nil },
		kill: func(r rankedPeer) (*BossPull, error) {
			switch r.rank {
			case 3:
				return nil, ErrReportNotFound
			case 4:
				return nil, errPeerMissing
			}
			return &BossPull{}, nil
		},
	}
	cache := NewCache(src)
	first, err := cache.Kills(context.Background(), killQuery(), fire)
	if err != nil {
		t.Fatal(err)
	}
	pages, pulls := src.killPages.Load(), src.killPulls.Load()
	someoneElse := killQuery()
	someoneElse.Player = "Testmage2"
	again, err := cache.Kills(context.Background(), someoneElse, fire)
	if err != nil {
		t.Fatal(err)
	}
	if p, k := src.killPages.Load()-pages, src.killPulls.Load()-pulls; p != 0 || k != 0 {
		t.Errorf("the second look asked for %d rankings pages and %d kills, want none", p, k)
	}
	if !reflect.DeepEqual(first, again) {
		t.Error("the second look is a different answer")
	}

	// Other facts about the spec read other things from the same kill.
	edited := fire
	edited.Coaching.ShowsHealth.ID++
	if _, err := cache.Kills(context.Background(), killQuery(), edited); err != nil {
		t.Fatal(err)
	}
	if src.killPulls.Load() == pulls {
		t.Error("kills read under old facts were served for new ones")
	}
}

// killAPI answers the two operations as the real API does, with one kill in
// which a raid-mate turns up everywhere one can: a spell cast on them, and
// damage done to them while they were mind-controlled.
type killAPI struct {
	rankings string
	kill     string
	vars     map[string]any // the last Kill request's
}

const (
	mateName = "Vexmira"
	peerName = "Sallowfen"
)

func (a *killAPI) start(t *testing.T) *Client {
	t.Helper()
	if a.rankings == "" {
		a.rankings = `{"data":{"worldData":{"encounter":{"zone":{"partitions":[{"id":1,"default":false},{"id":2,"default":true}]},
			"characterRankings":{"rankings":[{"name":"` + peerName + `","amount":300000,"bracketData":324,"duration":60000,"startTime":1000100000,
			"server":{"name":"Grimspire"},"guild":{"name":"Ashen Covenant"},"report":{"code":"PeerReportOne","fightID":7,"startTime":1000000000}}]}}}}}`
	}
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
		if p, asked := body.Variables["partition"]; asked {
			if p != 1.0 {
				t.Errorf("partition %v was asked for, want 1, the one before the default", p)
			}
			_, _ = w.Write([]byte(`{"data":{"worldData":{"encounter":{"characterRankings":{"rankings":[]}}}}}`))
			return
		}
		if body.OperationName == "Rankings" {
			_, _ = w.Write([]byte(a.rankings))
			return
		}
		a.vars = body.Variables
		_, _ = w.Write([]byte(a.kill))
	}))
	t.Cleanup(srv.Close)
	return New("id", "secret", WithBaseURL(srv.URL+"/token", srv.URL+"/api"))
}

// aKill is a one-minute kill, 100 seconds into its report, of two stages.
func aKill() string {
	return `{"data":{"reportData":{"report":{
	"casts":{"data":[
		{"timestamp":101000,"type":"begincast","sourceID":5,"targetID":-1,"abilityGameID":133},
		{"timestamp":102000,"type":"cast","sourceID":5,"targetID":30,"abilityGameID":133},
		{"timestamp":103000,"type":"cast","sourceID":5,"targetID":31,"abilityGameID":108853},
		{"timestamp":104000,"type":"cast","sourceID":5,"targetID":8,"abilityGameID":475}],"nextPageTimestamp":null},
	"bossCasts":{"data":[
		{"timestamp":110000,"type":"cast","sourceID":30,"targetID":8,"abilityGameID":900},
		{"timestamp":111000,"type":"cast","sourceID":31,"targetID":8,"abilityGameID":901}],"nextPageTimestamp":null},
	"damage":{"data":{"series":[
		{"name":"Zul'jan","id":30,"type":"Boss","pointStart":100000,"pointInterval":30000,"data":[100,200]},
		{"name":"Soulcoiler","id":31,"type":"NPC","pointStart":100000,"pointInterval":30000,"data":[10,0]},
		{"name":"Soulcoiler","id":32,"type":"NPC","pointStart":100000,"pointInterval":30000,"data":[0,30]},
		{"name":"` + mateName + `","id":8,"type":"Priest","pointStart":100000,"pointInterval":30000,"data":[5,5]},
		{"name":"Total","id":"Total","type":"Total","pointStart":100000,"pointInterval":30000,"data":[115,235]}]}},
	"health":{"data":[
		{"timestamp":102500,"type":"damage","sourceID":5,"targetID":30,"abilityGameID":11366,"resourceActor":2,"hitPoints":890,"maxHitPoints":1000},
		{"timestamp":103500,"type":"damage","sourceID":5,"targetID":30,"abilityGameID":11366,"resourceActor":1,"hitPoints":50,"maxHitPoints":100},
		{"timestamp":104500,"type":"damage","sourceID":5,"targetID":31,"abilityGameID":11366,"resourceActor":2,"hitPoints":1,"maxHitPoints":100}],"nextPageTimestamp":null},
	"fights":[{"encounterID":3429,"startTime":100000,"endTime":160000,"phaseTransitions":[{"id":1,"startTime":100000},{"id":2,"startTime":130000}]}],
	"phases":[{"encounterID":3429,"phases":[{"id":1,"name":"Stage One","isIntermission":false},{"id":2,"name":"Intermission","isIntermission":true}]}],
	"masterData":{"abilities":[{"gameID":133,"name":"Fireball"},{"gameID":900,"name":"Bloodrite"}],
		"npcs":[{"id":-1,"name":"Environment","subType":"Boss","gameID":0},{"id":30,"name":"Zul'jan","subType":"Boss","gameID":1},
			{"id":31,"name":"Soulcoiler","subType":"NPC","gameID":2},{"id":32,"name":"Soulcoiler","subType":"NPC","gameID":2}]}
	}}}}`
}

// One kill, end to end through the real client: what a plan reads is there,
// positioned from the pull.
func TestAKillIsReadWithEverythingAPlanNeeds(t *testing.T) {
	api := &killAPI{kill: aKill()}
	set, err := api.start(t).Kills(context.Background(), killQuery(), fire)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Kills) != 1 {
		t.Fatalf("%d kills, %d skipped; want 1 and none", len(set.Kills), set.Skipped)
	}
	k := set.Kills[0]
	if k.Duration != time.Minute || !k.Killed || k.LostAt != 0 || k.Rank != 1 {
		t.Errorf("duration %v, killed %v, lost at %v, rank %d; want a one-minute kill ranked first", k.Duration, k.Killed, k.LostAt, k.Rank)
	}
	if len(k.Casts) != 3 {
		t.Fatalf("%d casts, want 3", len(k.Casts))
	}
	fireball, fireBlast, onAlly := k.Casts[0], k.Casts[1], k.Casts[2]
	if fireball.Offset != time.Second || fireball.Target != "Zul'jan" || !fireball.TargetIsBoss {
		t.Errorf("Fireball at %v on %q (boss %v); want 1s on Zul'jan: the begincast names nobody, the cast that lands does", fireball.Offset, fireball.Target, fireball.TargetIsBoss)
	}
	if fireBlast.Target != "Soulcoiler" || fireBlast.TargetIsBoss {
		t.Errorf("Fire Blast on %q (boss %v), want the add", fireBlast.Target, fireBlast.TargetIsBoss)
	}
	if onAlly.Target != "" {
		t.Error("a spell cast on a raid-mate has a target")
	}
	if len(k.BossCasts) != 1 || k.BossCasts[0].Name != "Bloodrite" || k.BossCasts[0].Offset != 10*time.Second {
		t.Errorf("boss casts %+v, want Bloodrite at 10s and not the add's", k.BossCasts)
	}
	if len(k.Stages) != 2 || k.Stages[1].Start != 30*time.Second || !k.Stages[1].IsIntermission {
		t.Errorf("stages %+v, want an intermission from 30s", k.Stages)
	}
	if len(k.Damage) != 2 || k.Damage[0].Target != "Zul'jan" || !k.Damage[0].IsBoss || k.Damage[1].Target != "Soulcoiler" {
		t.Fatalf("damage %+v, want the boss, then the adds as one target", k.Damage)
	}
	if adds := k.Damage[1].DPS.Points; len(adds) != 2 || adds[0].DPS != 10 || adds[1].DPS != 30 {
		t.Errorf("damage to the adds %+v, want both of them added up", adds)
	}
	if len(k.Health) != 1 || k.Health[0].Offset != 2500*time.Millisecond || math.Abs(k.Health[0].Percent-89) > 1e-9 {
		t.Errorf("health %+v, want the boss at 89%% after 2.5s: not the caster's own health, and not an add's", k.Health)
	}
}

// The other half of the promise the types make: with a raid-mate in every
// place the log can put one, nobody's name, realm, guild or report is in what
// comes out.
func TestAReadKillNamesNobody(t *testing.T) {
	api := &killAPI{kill: aKill()}
	set, err := api.start(t).Kills(context.Background(), killQuery(), fire)
	if err != nil || len(set.Kills) != 1 {
		t.Fatalf("no kill to look at: %v", err)
	}
	out, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	for _, real := range []string{mateName, peerName, "Grimspire", "Ashen Covenant", "PeerReportOne"} {
		if strings.Contains(string(out), real) {
			t.Errorf("a kill carries %q", real)
		}
	}
}

// Without its own times the graph covers the whole report, a point every 45
// seconds. The health is asked for only of a spec that says which spell shows
// it: an events field with no filter returns every hit in the raid.
func TestWhatAKillIsAskedFor(t *testing.T) {
	api := &killAPI{kill: aKill()}
	c := api.start(t)
	if _, err := c.Kills(context.Background(), killQuery(), fire); err != nil {
		t.Fatal(err)
	}
	if api.vars["start"] != 100000.0 || api.vars["end"] != 160000.0 {
		t.Errorf("the damage is asked for from %v to %v, want the pull's 100000 to 160000", api.vars["start"], api.vars["end"])
	}
	if api.vars["withHealth"] != true || api.vars["health"] != `source.name = "`+peerName+`" and ability.id = 11366` {
		t.Errorf("health: %v, %v", api.vars["withHealth"], api.vars["health"])
	}
	set, err := c.Kills(context.Background(), killQuery(), knowledge.Knowledge{})
	if err != nil || len(set.Kills) != 1 {
		t.Fatalf("a spec nobody has authored cannot read kills: %v", err)
	}
	if _, filtered := api.vars["health"]; api.vars["withHealth"] != false || filtered {
		t.Errorf("a spec with no facts asked for health: %v, %v", api.vars["withHealth"], api.vars["health"])
	}
}

// The ways one kill can be there and still be no use. Each is skipped: the
// alternative is reading half of it as a player who stopped pressing.
func TestAKillThatCannotBeTrustedIsSkipped(t *testing.T) {
	// The API's own words, from a real archived report: the report arrives,
	// and the error sits on the events inside it.
	archivedKill := `{"errors":[{"message":"This report has been archived. Subscribing users can access the report content via the /user API endpoint.","path":["reportData","report","casts"]}],
		"data":{"reportData":{"report":{"casts":null,"fights":[{"startTime":100000,"endTime":160000}],"masterData":{"npcs":[]}}}}}`
	private := `{"errors":[{"message":"You do not have permission to view this report.","path":["reportData","report"]}],"data":{"reportData":{"report":null}}}`
	for name, kill := range map[string]string{
		"archived":                 archivedKill,
		"private":                  private,
		"without the player in it": `{"data":{"reportData":{"report":{"casts":{"data":[]},"fights":[{"startTime":100000,"endTime":160000}]}}}}`,
		"cut at one page":          strings.Replace(aKill(), `"nextPageTimestamp":null`, `"nextPageTimestamp":104001`, 1),
		"with two raiders of that name": strings.Replace(aKill(),
			`"timestamp":103000,"type":"cast","sourceID":5`, `"timestamp":103000,"type":"cast","sourceID":6`, 1),
	} {
		api := &killAPI{kill: kill}
		set, err := api.start(t).Kills(context.Background(), killQuery(), fire)
		if err != nil {
			t.Errorf("a kill %s failed the rest: %v", name, err)
			continue
		}
		if len(set.Kills) != 0 || set.Skipped != 1 {
			t.Errorf("a kill %s: %d read and %d skipped, want it skipped", name, len(set.Kills), set.Skipped)
		}
	}
}

// Kills are the dearest thing this app asks for, so they stop first when the
// hour's points are nearly gone.
func TestTheBudgetGuardCoversKills(t *testing.T) {
	api := &killAPI{kill: aKill()}
	c := api.start(t)
	c.noteBudget(RateLimit{LimitPerHour: 3600, PointsSpentThisHour: 3500, PointsResetIn: 900})
	if _, err := c.killPull(context.Background(), rankedKills("Peer", 1)[0], fire); !errors.Is(err, ErrBudgetExhausted) {
		t.Errorf("err = %v, want the guard to refuse", err)
	}
	if api.vars != nil {
		t.Error("the refused query still reached the API")
	}
}
