package warcraftlogs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// lookAPI serves one hand-written pull of Testmage (actor 5) on Ula'tek, from
// 1000 to 61000 in the report's milliseconds, with Testpriest (actor 6) in the
// raid. It counts what it is asked, stream by stream.
type lookAPI struct {
	mu       sync.Mutex
	asked    map[string]int
	requests []map[string]any
}

func (a *lookAPI) count(key string, vars map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.asked == nil {
		a.asked = map[string]int{}
	}
	a.asked[key]++
	a.requests = append(a.requests, vars)
}

func (a *lookAPI) total() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, v := range a.asked {
		n += v
	}
	return n
}

// lookStreams are the events of the hand-written pull, by kind, side and
// whether the stream is the player's own.
func lookStreams() map[string]string {
	return map[string]string{
		// Three orb hits a second or so apart are one row, the fourth comes
		// later; a raider's hit, the floor's, and a hit on somebody else.
		"DamageTaken Friendlies own": `[
			{"timestamp":2000,"type":"damage","sourceID":31,"targetID":5,"abilityGameID":402,"amount":100,"absorbed":20},
			{"timestamp":3000,"type":"damage","sourceID":31,"targetID":5,"abilityGameID":402,"amount":100},
			{"timestamp":4500,"type":"damage","sourceID":31,"targetID":5,"abilityGameID":402,"amount":100},
			{"timestamp":5000,"type":"damage","sourceID":6,"targetID":5,"abilityGameID":403,"amount":7},
			{"timestamp":7000,"type":"damage","sourceID":-1,"targetID":5,"abilityGameID":404,"amount":9},
			{"timestamp":8000,"type":"damage","sourceID":31,"targetID":6,"abilityGameID":402,"amount":100},
			{"timestamp":9000,"type":"damage","sourceID":31,"targetID":5,"abilityGameID":402,"amount":100}]`,
		// Arcane Intellect was there before the pull; Combustion is written
		// twice; Time Warp is Bloodlust.
		"Buffs Friendlies own": `[
			{"timestamp":5000,"type":"removebuff","sourceID":6,"targetID":5,"abilityGameID":1459},
			{"timestamp":11000,"type":"applybuff","sourceID":7,"targetID":5,"abilityGameID":80353},
			{"timestamp":20000,"type":"applybuff","sourceID":5,"targetID":5,"abilityGameID":190319},
			{"timestamp":20050,"type":"applybuff","sourceID":5,"targetID":5,"abilityGameID":190319},
			{"timestamp":32000,"type":"removebuff","sourceID":5,"targetID":5,"abilityGameID":190319},
			{"timestamp":51000,"type":"removebuff","sourceID":7,"targetID":5,"abilityGameID":80353}]`,
		"Debuffs Friendlies own": `[
			{"timestamp":8000,"type":"applydebuff","sourceID":30,"targetID":5,"abilityGameID":400}]`,
		"Buffs Enemies all": `[
			{"timestamp":15000,"type":"applybuff","sourceID":30,"targetID":30,"targetInstance":2,"abilityGameID":401},
			{"timestamp":25000,"type":"removebuff","sourceID":30,"targetID":30,"targetInstance":2,"abilityGameID":401}]`,
		"Debuffs Enemies all": `[
			{"timestamp":3000,"type":"applydebuff","sourceID":5,"targetID":30,"abilityGameID":12654},
			{"timestamp":3500,"type":"applydebuff","sourceID":6,"targetID":30,"abilityGameID":589},
			{"timestamp":60000,"type":"removedebuff","sourceID":5,"targetID":30,"abilityGameID":12654}]`,
		"DamageDone Friendlies own": `[
			{"timestamp":2000,"type":"damage","sourceID":5,"targetID":30,"abilityGameID":133,"amount":100,"hitType":2,"resourceActor":2,"hitPoints":90,"maxHitPoints":100},
			{"timestamp":30000,"type":"damage","sourceID":5,"targetID":30,"abilityGameID":133,"amount":100,"hitType":1,"resourceActor":2,"hitPoints":40,"maxHitPoints":100},
			{"timestamp":31000,"type":"damage","sourceID":5,"targetID":30,"abilityGameID":12654,"amount":10,"absorbed":5,"tick":true,"resourceActor":2,"hitPoints":39,"maxHitPoints":100},
			{"timestamp":40000,"type":"damage","sourceID":5,"targetID":31,"targetInstance":2,"abilityGameID":133,"amount":50,"resourceActor":1,"hitPoints":5,"maxHitPoints":5},
			{"timestamp":41000,"type":"cast","sourceID":5,"targetID":30,"abilityGameID":133}]`,
		"Casts Friendlies own": `[
			{"timestamp":2000,"type":"cast","sourceID":5,"abilityGameID":133,"resourceActor":1,"x":1000,"y":2000},
			{"timestamp":2500,"type":"cast","sourceID":5,"abilityGameID":133,"resourceActor":1,"x":1100,"y":2000},
			{"timestamp":30000,"type":"cast","sourceID":5,"abilityGameID":133,"resourceActor":1,"x":0,"y":0}]`,
		"DamageDone Friendlies all": `[
			{"timestamp":2000,"type":"damage","sourceID":8,"targetID":30,"abilityGameID":23922,"resourceActor":2,"x":3000,"y":4000},
			{"timestamp":2200,"type":"damage","sourceID":8,"targetID":31,"abilityGameID":23922,"resourceActor":2,"x":5000,"y":5000}]`,
		"Deaths Friendlies all": `[
			{"timestamp":50000,"type":"death","targetID":6},
			{"timestamp":55000,"type":"death","targetID":5}]`,
		"Casts Friendlies all": `[
			{"timestamp":21000,"type":"cast","sourceID":6,"targetID":5,"abilityGameID":10060},
			{"timestamp":22000,"type":"cast","sourceID":5,"targetID":30,"abilityGameID":133}]`,
		"CombatantInfo Friendlies own": `[
			{"timestamp":1000,"type":"combatantinfo","sourceID":5,"intellect":900,"critSpell":700,"hasteSpell":600,"mastery":500,"versatilityDamageDone":400,
			 "gear":[{"id":1,"itemLevel":600},{"id":2,"itemLevel":600},{"id":3,"itemLevel":600},{"id":4,"itemLevel":1},
			         {"id":5,"itemLevel":610},{"id":6,"itemLevel":610},{"id":7,"itemLevel":610},{"id":8,"itemLevel":610},
			         {"id":9,"itemLevel":610},{"id":10,"itemLevel":610},{"id":11,"itemLevel":610},{"id":12,"itemLevel":610},
			         {"id":13,"itemLevel":620},{"id":14,"itemLevel":630},{"id":15,"itemLevel":610},{"id":16,"itemLevel":610},
			         {"id":17,"itemLevel":610},{"id":0,"itemLevel":0},{"id":19,"itemLevel":1}],
			 "talentTree":[{"id":62100,"rank":1},{"id":62101,"rank":2}]}]`,
	}
}

func (a *lookAPI) start(t *testing.T) *Client {
	t.Helper()
	streams := lookStreams()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
	})
	mux.HandleFunc("POST /api", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		report := func(s string) { _, _ = fmt.Fprintf(w, `{"data":{"reportData":{"report":{%s}}}}`, s) }
		switch body.OperationName {
		case "MasterData":
			a.count("MasterData", body.Variables)
			report(`"masterData":{"abilities":[{"gameID":133,"name":"Fireball"},{"gameID":12654,"name":"Ignite"},
				{"gameID":402,"name":"Venom Orb"},{"gameID":403,"name":"Holy Fire"},{"gameID":404,"name":"Falling"},
				{"gameID":400,"name":"Venom"},{"gameID":401,"name":"Scaled Shield"},{"gameID":1459,"name":"Arcane Intellect"},
				{"gameID":80353,"name":"Time Warp"},{"gameID":190319,"name":"Combustion"},{"gameID":10060,"name":"Power Infusion"},
				{"gameID":589,"name":"Shadow Word: Pain"}],
				"actors":[{"id":5,"name":"Testmage","subType":"Mage","server":"Testrealm"},
				          {"id":6,"name":"Testpriest","subType":"Priest","server":"Testrealm"},
				          {"id":7,"name":"Testmage2","subType":"Mage","server":"Testrealm"},
				          {"id":8,"name":"Testwarrior","subType":"Warrior","server":"Testrealm"}],
				"npcs":[{"id":30,"name":"Ula'tek","subType":"Boss","gameID":1},{"id":31,"name":"Venomous Orb","subType":"NPC","gameID":2}]}`)
		case "PullEvents":
			v := body.Variables
			whose := "all"
			if _, own := v["source"]; own {
				whose = "own"
			}
			key := fmt.Sprintf("%v %v %s", v["kind"], v["side"], whose)
			a.count(key, v)
			data, ok := streams[key]
			if !ok {
				t.Errorf("asked for a stream the pull does not have: %s", key)
				data = "[]"
			}
			report(`"events":{"data":` + data + `,"nextPageTimestamp":null}`)
		default:
			t.Errorf("unexpected operation %q", body.OperationName)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return New("id", "secret", WithBaseURL(srv.URL+"/oauth/token", srv.URL+"/api"))
}

func lookRef() PullRef { return refOf("ExampleReport123", 4, 5, 1000, 61000) }

func sec(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// What hit the player: a pool's ticks are one row, a raider is named by class,
// and the floor is the environment. A hit on somebody else is not the player's.
func TestHitsTakenGroupsAPoolsTicksIntoOneRow(t *testing.T) {
	c := (&lookAPI{}).start(t)
	hits, err := c.HitsTaken(context.Background(), lookRef(), Span{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Hit{
		{From: sec(1), To: sec(3.5), AbilityID: 402, Ability: "Venom Orb", By: "Venomous Orb", Count: 3, Total: 320},
		{From: sec(4), To: sec(4), AbilityID: 403, Ability: "Holy Fire", By: "a raider (Priest)", Count: 1, Total: 7},
		{From: sec(6), To: sec(6), AbilityID: 404, Ability: "Falling", By: TheEnvironment, Count: 1, Total: 9},
		{From: sec(8), To: sec(8), AbilityID: 402, Ability: "Venom Orb", By: "Venomous Orb", Count: 1, Total: 100},
	}
	if !slices.Equal(hits, want) {
		t.Errorf("hits =\n%+v\nwant\n%+v\n(a pool's hits under 3 s apart are one row, and the hit on the priest is not the player's)", hits, want)
	}

	cut, err := c.HitsTaken(context.Background(), lookRef(), Span{From: sec(3), To: sec(7)})
	if err != nil {
		t.Fatal(err)
	}
	if len(cut) != 3 || cut[0].Ability != "Venom Orb" || cut[0].Count != 1 {
		t.Errorf("hits from 0:03 to 0:07 = %+v, want the orb's last hit of the first row, the priest's and the floor's", cut)
	}
}

// The four kinds of aura, each from its own stream. An aura there before the
// pull begins at zero, one still there at the end ends with it, and the log's
// doubled application is one aura.
func TestAurasSayFromWhenUntilWhen(t *testing.T) {
	c := (&lookAPI{}).start(t)
	ctx := context.Background()
	got := func(kind AuraKind, s Span, names ...string) []Aura {
		t.Helper()
		a, err := c.Auras(ctx, lookRef(), kind, s, names...)
		if err != nil {
			t.Fatalf("Auras(%d): %v", kind, err)
		}
		return a
	}

	buffs := got(PlayerBuffs, Span{})
	want := []Aura{
		{From: 0, To: sec(4), AbilityID: 1459, Ability: "Arcane Intellect", On: ThePlayer, By: "a raider (Priest)"},
		{From: sec(10), To: sec(50), AbilityID: 80353, Ability: "Time Warp", On: ThePlayer, By: "a raider (Mage)"},
		{From: sec(19), To: sec(31), AbilityID: 190319, Ability: "Combustion", On: ThePlayer, By: ThePlayer},
	}
	if !slices.Equal(buffs, want) {
		t.Errorf("the player's buffs =\n%+v\nwant\n%+v", buffs, want)
	}
	if only := got(PlayerBuffs, Span{}, "combustion"); len(only) != 1 || only[0].AbilityID != 190319 {
		t.Errorf("buffs named combustion = %+v, want Combustion alone (names are matched case aside)", only)
	}
	if late := got(PlayerBuffs, Span{From: sec(40)}); len(late) != 1 || late[0].Ability != "Time Warp" {
		t.Errorf("buffs up after 0:40 = %+v, want Time Warp alone", late)
	}

	if on := got(EnemiesOnPlayer, Span{}); len(on) != 1 || on[0].To != sec(60) || on[0].By != "Ula'tek" {
		t.Errorf("debuffs on the player = %+v, want Venom from Ula'tek until the end of the pull", on)
	}
	if shield := got(EnemyAuras, Span{}); len(shield) != 1 || shield[0].On != "Ula'tek 2" {
		t.Errorf("enemies' auras = %+v, want the shield on the second Ula'tek", shield)
	}
	if mine := got(PlayerOnEnemies, Span{}); len(mine) != 1 || mine[0].Ability != "Ignite" || mine[0].To != sec(59) {
		t.Errorf("what the player put on enemies = %+v, want Ignite alone (the priest's Shadow Word: Pain is not theirs)", mine)
	}
}

// What the player put on enemies is asked for by their name, which an actor id
// cannot say; every other stream goes by id and names nobody.
func TestOnlyWhatThePlayerPutOnEnemiesIsAskedForByName(t *testing.T) {
	api := &lookAPI{}
	c := api.start(t)
	ctx := context.Background()
	for kind := EnemyAuras; kind <= PlayerBuffs; kind++ {
		if _, err := c.Auras(ctx, lookRef(), kind, Span{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range api.requests {
		filter, _ := v["filter"].(string)
		named := strings.Contains(filter, "Testmage")
		if mine := v["kind"] == "Debuffs" && v["side"] == "Enemies"; named != mine {
			t.Errorf("request %v carries filter %q; only the player's debuffs on enemies go by name", v, filter)
		}
	}
}

// Where the player stood comes from their casts, and where a boss stood from the
// tanks' hits on it. An add the tanks hit is not a boss, and a place of 0,0 is
// one the log did not know.
func TestPositionsArePlayerAndBossesOnly(t *testing.T) {
	c := (&lookAPI{}).start(t)
	spots, err := c.Positions(context.Background(), lookRef(), Span{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []Spot{
		{At: sec(1), Who: ThePlayer, X: 10, Y: 20},
		{At: sec(1), Who: "Ula'tek", X: 30, Y: 40},
		{At: sec(1.5), Who: ThePlayer, X: 11, Y: 20},
	}
	if len(spots) != len(want) {
		t.Fatalf("spots = %+v, want %+v", spots, want)
	}
	for i := range want {
		g, w := spots[i], want[i]
		if g.At != w.At || g.Who != w.Who || math.Abs(g.X-w.X) > 1e-9 || math.Abs(g.Y-w.Y) > 1e-9 {
			t.Errorf("spot %d = %+v, want %+v (in yards)", i, g, w)
		}
	}
	thin, err := c.Positions(context.Background(), lookRef(), Span{}, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(thin) != 2 {
		t.Errorf("one spot every 2 s = %+v, want one for the player and one for the boss", thin)
	}
}

// Damage by spell counts hits, ticks and crits, and can keep only a target, or
// only a target low on health. A hit that does not say its target's health is
// left out of a question about health, rather than guessed at.
func TestDamageBySpellCanAskAboutLowHealth(t *testing.T) {
	c := (&lookAPI{}).start(t)
	ctx := context.Background()
	all, err := c.DamageBySpell(ctx, lookRef(), DamageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Spell != "Fireball" || all[0].Hits != 3 || all[0].Crits != 1 || all[0].Total != 250 {
		t.Fatalf("all damage = %+v, want Fireball first with 3 hits, 1 crit and 250", all)
	}
	if all[0].Targets["Ula'tek"] != 2 || all[0].Targets["Venomous Orb 2"] != 1 {
		t.Errorf("Fireball's targets = %v, want Ula'tek twice and the second orb once", all[0].Targets)
	}
	if all[1].Spell != "Ignite" || all[1].Ticks != 1 || all[1].Hits != 0 || all[1].Total != 15 {
		t.Errorf("Ignite = %+v, want one tick of 15, absorbed included", all[1])
	}

	low, err := c.DamageBySpell(ctx, lookRef(), DamageQuery{HealthBelow: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(low) != 2 || low[0].Total != 100 || low[1].Total != 15 {
		t.Errorf("damage below 50%% = %+v, want one Fireball and the Ignite tick (the orb hit says no health of its target)", low)
	}
	high, err := c.DamageBySpell(ctx, lookRef(), DamageQuery{HealthAbove: 50, Target: "ula'tek"})
	if err != nil {
		t.Fatal(err)
	}
	if len(high) != 1 || high[0].Hits != 1 || high[0].Crits != 1 {
		t.Errorf("damage on Ula'tek above 50%% = %+v, want the opening crit alone", high)
	}
	orb, err := c.DamageBySpell(ctx, lookRef(), DamageQuery{Target: "Venomous Orb"})
	if err != nil {
		t.Fatal(err)
	}
	if len(orb) != 1 || orb[0].Total != 50 {
		t.Errorf("damage on any Venomous Orb = %+v, want the one hit on the second", orb)
	}
}

// The raid: Bloodlust from the player's buffs, every raider's death, and the
// casts of the spells named. With none named the raid's casts are not read.
func TestRaidSaysLustDeathsAndWhoCastWhat(t *testing.T) {
	api := &lookAPI{}
	c := api.start(t)
	ctx := context.Background()
	got, err := c.Raid(ctx, lookRef())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Bloodlust, []Span{{From: sec(10), To: sec(50)}}) {
		t.Errorf("Bloodlust = %+v, want Time Warp from 0:10 to 0:50", got.Bloodlust)
	}
	if !slices.Equal(got.Deaths, []Death{{At: sec(49), Who: "a raider (Priest)"}, {At: sec(54), Who: ThePlayer}}) {
		t.Errorf("deaths = %+v, want the priest then the player", got.Deaths)
	}
	if len(got.Casts) != 0 || api.asked["Casts Friendlies all"] != 0 {
		t.Errorf("casts = %+v after %d reads; with no spell named the raid's casts are not read", got.Casts, api.asked["Casts Friendlies all"])
	}

	pi, err := c.Raid(ctx, lookRef(), "Power Infusion")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pi.Casts, []RaidCast{{At: sec(20), AbilityID: 10060, Spell: "Power Infusion", By: "a raider (Priest)"}}) {
		t.Errorf("casts of Power Infusion = %+v, want the priest's", pi.Casts)
	}
}

// The build: item level without the shirt and the tabard, the stats, the talent
// ids and the two trinkets.
func TestBuildReadsGearStatsAndTalents(t *testing.T) {
	c := (&lookAPI{}).start(t)
	b, err := c.Build(context.Background(), lookRef())
	if err != nil {
		t.Fatal(err)
	}
	if b == nil {
		t.Fatal("no build, though the pull has combatant info")
	}
	// 16 worn items: three at 600, eleven at 610, one at 620 and one at 630.
	if want := 610.0; math.Abs(b.ItemLevel-want) > 0.05 {
		t.Errorf("item level = %.2f, want %.1f (the shirt and the empty slots do not count)", b.ItemLevel, want)
	}
	if b.Intellect != 900 || b.Crit != 700 || b.Haste != 600 || b.Mastery != 500 || b.Versatility != 400 {
		t.Errorf("stats = %+v", b)
	}
	if !slices.Equal(b.Trinkets, []Item{{ID: 13, ItemLevel: 620}, {ID: 14, ItemLevel: 630}}) {
		t.Errorf("trinkets = %+v, want the items in slots 12 and 13", b.Trinkets)
	}
	if !slices.Equal(b.Talents, []Talent{{ID: 62100, Rank: 1}, {ID: 62101, Rank: 2}}) {
		t.Errorf("talents = %+v", b.Talents)
	}
}

// Every lookup answer, as JSON, for the check that nobody is named.
func everyAnswer(t *testing.T, ask interface {
	HitsTaken(context.Context, PullRef, Span) ([]Hit, error)
	Auras(context.Context, PullRef, AuraKind, Span, ...string) ([]Aura, error)
	Positions(context.Context, PullRef, Span, time.Duration) ([]Spot, error)
	DamageBySpell(context.Context, PullRef, DamageQuery) ([]SpellDamage, error)
	Raid(context.Context, PullRef, ...string) (*RaidEvents, error)
	Build(context.Context, PullRef) (*Build, error)
}, ref PullRef, spells ...string) string {
	t.Helper()
	ctx := context.Background()
	var answers []any
	keep := func(v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		answers = append(answers, v)
	}
	keep(ask.HitsTaken(ctx, ref, Span{}))
	for kind := EnemyAuras; kind <= PlayerBuffs; kind++ {
		keep(ask.Auras(ctx, ref, kind, Span{}))
	}
	keep(ask.Positions(ctx, ref, Span{}, 0))
	keep(ask.DamageBySpell(ctx, ref, DamageQuery{}))
	keep(ask.Raid(ctx, ref, spells...))
	keep(ask.Build(ctx, ref))
	text, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	return string(text) + fmt.Sprintf("%v %+v %#v", answers, answers, ref)
}

// No raider's name leaves the package: the player is the player and the others
// are their class, in every answer and in every way of printing one.
func TestNoLookupNamesARaider(t *testing.T) {
	c := (&lookAPI{}).start(t)
	text := everyAnswer(t, c, lookRef(), "Power Infusion")
	for _, name := range []string{"Testmage", "Testpriest", "Testwarrior", "Testrealm", "ExampleReport123"} {
		if strings.Contains(text, name) {
			t.Errorf("a lookup's answer carries %q; raiders are named by class and a pull's report is never spelt out", name)
		}
	}
	if !strings.Contains(text, ThePlayer) || !strings.Contains(text, "a raider (Priest)") {
		t.Error("the answers do not name the player and the priest the way they should, so the check above proves little")
	}
}

// A second question about the same pull costs no points: through the Cache,
// every lookup again, over other stretches, asks the API nothing more.
func TestASecondQuestionAboutAPullMakesNoRequest(t *testing.T) {
	api := &lookAPI{}
	c := NewCache(api.start(t))
	everyAnswer(t, c, lookRef(), "Power Infusion")
	first := api.total()
	for key, n := range api.asked {
		if n != 1 {
			t.Errorf("%s was read %d times for one round of questions, want once", key, n)
		}
	}

	ctx := context.Background()
	if _, err := c.HitsTaken(ctx, lookRef(), Span{From: sec(2), To: sec(5)}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DamageBySpell(ctx, lookRef(), DamageQuery{Span: Span{From: sec(20)}, HealthBelow: 30}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Auras(ctx, lookRef(), PlayerBuffs, Span{To: sec(10)}, "Time Warp"); err != nil {
		t.Fatal(err)
	}
	everyAnswer(t, c, lookRef(), "Fireball")
	if got := api.total(); got != first {
		t.Errorf("the API was asked %d more times; a second question about a pull must cost nothing", got-first)
	}
}

// The lookups' streams are told apart by kind, side and whether they are the
// player's own. A recording is keyed on exactly that, since a filter can name
// the player, so two streams alike in all three would be served each other's
// events offline.
func TestEveryStreamIsToldApartWithoutItsFilter(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range []stream{takenStream, buffsStream, debuffsStream, enemyBuffs, appliedStream, dealtStream,
		movesStream, tanksStream, deathsStream, raidCastsStream, combatantStream} {
		k := fmt.Sprint(s.kind, s.side, s.own)
		if seen[k] {
			t.Errorf("two streams are both %s", k)
		}
		seen[k] = true
	}
}

// A lookup is refused, and asks nothing, for a ref that names no pull, as for a
// BossPull built before the lookups existed.
func TestALookupNeedsAPull(t *testing.T) {
	api := &lookAPI{}
	c := api.start(t)
	if _, err := c.HitsTaken(context.Background(), PullRef{}, Span{}); err == nil {
		t.Error("a lookup with no pull answered")
	}
	if api.total() != 0 {
		t.Error("a lookup with no pull asked the API")
	}
}

// A night's pull carries the ref the lookups find it by, and printing it does
// not spell out the report.
func TestANightPullCarriesItsRef(t *testing.T) {
	at := PullAt{Code: "ExampleReport123", FightID: 4, ActorID: 5, fight: Fight{ID: 4, StartTime: 1000, EndTime: 61000}}
	pull := buildNightPull(&nightReport{}, dpsGraphResponse{}, masterData{}, at, fire)
	if pull.Ref != lookRef() {
		t.Errorf("ref = %#v, want the pull's", pull.Ref)
	}
	if text := fmt.Sprintf("%v %+v %#v", pull.Ref, pull.BossPull, pull.Ref); strings.Contains(text, "ExampleReport123") {
		t.Errorf("printing a pull spells out its report: %s", text)
	}
}

// The budget guard covers the lookups: past it, reading a pull's events is
// refused before anything is sent. A look asks about dozens of pulls, and each
// stream of one is up to five points.
func TestTheBudgetGuardCoversTheLookups(t *testing.T) {
	if !pullEventsOp.expensive() {
		t.Fatal("PullEvents is not guarded")
	}
	api := &lookAPI{}
	c := api.start(t)
	c.noteBudget(RateLimit{LimitPerHour: 3600, PointsSpentThisHour: 0.95 * 3600, PointsResetIn: 900})
	_, err := c.DamageBySpell(context.Background(), lookRef(), DamageQuery{})
	if !errors.Is(err, ErrBudgetExhausted) {
		t.Errorf("a lookup at 95%% of the hour returned %v, want the budget refusal", err)
	}
	if n := api.asked["DamageDone Friendlies own"]; n != 0 {
		t.Errorf("the refused lookup still read the pull's damage %d times", n)
	}
}
