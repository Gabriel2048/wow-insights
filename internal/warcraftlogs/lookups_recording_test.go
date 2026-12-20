package warcraftlogs

import (
	"context"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"wowinsight/internal/fixture"
	"wowinsight/internal/knowledge"
)

// countingWire counts the API requests that reach the recording.
type countingWire struct {
	next http.RoundTripper
	api  atomic.Int32
}

func (w *countingWire) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		w.api.Add(1)
	}
	return w.next.RoundTrip(r)
}

// recordedPullRef finds the recorded player's pull through the night it is in,
// the way the coach will: a ref is never made by hand outside this package.
func recordedPullRef(t *testing.T, c interface {
	Nights(context.Context, NightsQuery) (*Nights, error)
	NightPulls(context.Context, Night, knowledge.Knowledge) ([]NightPull, error)
}, encounter, fight int) PullRef {
	t.Helper()
	ctx := context.Background()
	found, err := c.Nights(ctx, NightsQuery{Code: fixture.FakeCode, ActorID: 5, Encounter: encounter, Difficulty: 4})
	if err != nil {
		t.Fatalf("the recorded night: %v", err)
	}
	for _, n := range found.Nights {
		pulls, err := c.NightPulls(ctx, n, fire)
		if err != nil {
			t.Fatalf("the recorded night's pulls: %v", err)
		}
		for _, p := range pulls {
			if p.At.FightID == fight {
				return p.Ref
			}
		}
	}
	t.Fatalf("fight %d is not in the recorded night", fight)
	return PullRef{}
}

// recordedLookups is a client over the committed recording, and the wire
// under it.
func recordedLookups(t *testing.T) (*Client, *countingWire) {
	t.Helper()
	if _, err := os.Stat("../../testdata/pullevents-29-damagetaken-friendlies-5-5627434.json"); err != nil {
		skipWithoutRecording(t, err)
	}
	replay, err := fixture.Open("../../testdata")
	if err != nil {
		t.Fatal(err)
	}
	wire := &countingWire{next: replay}
	return New("id", "secret", WithTransport(wire)), wire
}

// The recorded kill of The Coiled Altar, heroic, looked into from top to
// bottom. Each answer is what a player would recognise from the pull: they
// were hit, they had buffs and Bloodlust, their Ignite was on the boss, the
// boss stood somewhere, and Fireball and Pyroblast did damage.
func TestTheRecordedKillCanBeLookedInto(t *testing.T) {
	t.Parallel()
	c, _ := recordedLookups(t)
	ref := recordedPullRef(t, c, 3429, 29)
	ctx := context.Background()

	hits, err := c.HitsTaken(ctx, ref, Span{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Error("nothing hit the player in a whole raid kill")
	}
	for _, h := range hits {
		if h.To < h.From || h.Count < 1 || h.To > ref.duration() {
			t.Errorf("hit row %+v is not inside the pull", h)
		}
	}

	for kind, what := range map[AuraKind]string{
		PlayerBuffs: "the player's buffs", PlayerOnEnemies: "what the player put on enemies",
		EnemiesOnPlayer: "the debuffs on the player", EnemyAuras: "the enemies' own auras",
	} {
		a, err := c.Auras(ctx, ref, kind, Span{})
		if err != nil {
			t.Fatal(err)
		}
		if len(a) == 0 {
			t.Errorf("%s came back empty", what)
		}
		for _, x := range a {
			if x.From < 0 || x.To < x.From || x.To > ref.duration() {
				t.Errorf("%s: %+v is not inside the pull", what, x)
			}
		}
	}
	// The filter by name is the one measured guess in the lookups: it must
	// find the player's own Ignite on the boss.
	ignite, err := c.Auras(ctx, ref, PlayerOnEnemies, Span{}, "Ignite")
	if err != nil {
		t.Fatal(err)
	}
	if len(ignite) == 0 {
		t.Error("no Ignite of the player's on an enemy; the filter on the player's name finds the wrong side of the aura")
	}
	for _, a := range ignite {
		if a.By != ThePlayer {
			t.Errorf("Ignite %+v is not the player's", a)
		}
	}

	spots, err := c.Positions(ctx, ref, Span{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(spots, func(s Spot) bool { return s.Who == ThePlayer }) ||
		!slices.ContainsFunc(spots, func(s Spot) bool { return s.Who != ThePlayer }) {
		t.Errorf("positions hold %d spots, want both the player's and a boss's (a boss is read off the tanks' hits)", len(spots))
	}

	damage, err := c.DamageBySpell(ctx, ref, DamageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(damage, func(s SpellDamage) bool { return s.Spell == "Fireball" && s.Hits > 0 }) {
		t.Error("no Fireball among the player's damage")
	}
	low, err := c.DamageBySpell(ctx, ref, DamageQuery{HealthBelow: 30})
	if err != nil {
		t.Fatal(err)
	}
	if total(low) <= 0 || total(low) >= total(damage) {
		t.Errorf("damage below 30%% health = %.0f of %.0f, want some and not all", total(low), total(damage))
	}

	r, err := c.Raid(ctx, ref, "Power Infusion")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Bloodlust) == 0 {
		t.Error("no Bloodlust on the player in a raid kill")
	}

	b, err := c.Build(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if b == nil || b.ItemLevel < 100 || len(b.Talents) == 0 || len(b.Trinkets) != 2 {
		t.Errorf("build = %+v, want an item level, talents and two trinkets", b)
	}
}

// The talent table names every talent the recorded Fire Mage took, in the kill
// and the wipe: a table from the wrong season, or entries the generator
// skipped, would leave the coach with ids and no names.
func TestTheTalentTableNamesEveryRecordedTalent(t *testing.T) {
	t.Parallel()
	c, _ := recordedLookups(t)
	for _, pull := range []struct{ encounter, fight int }{{3429, 29}, {3492, 35}} {
		b, err := c.Build(context.Background(), recordedPullRef(t, c, pull.encounter, pull.fight))
		if err != nil {
			t.Fatal(err)
		}
		if b == nil || len(b.Talents) < 40 {
			t.Fatalf("fight %d: build = %+v, want a whole talent tree", pull.fight, b)
		}
		for _, tl := range b.Talents {
			if _, ok := fire.Talent(tl.ID); !ok {
				t.Errorf("fight %d: talent %d has no name in the Fire Mage table", pull.fight, tl.ID)
			}
		}
	}
}

func total(spells []SpellDamage) float64 {
	sum := 0.0
	for _, s := range spells {
		sum += s.Total
	}
	return sum
}

// No name of the recorded roster is in any answer, about the kill or the wipe:
// the roster's pseudonyms stand for real raiders, and a lookup names them by
// class.
func TestNoRecordedRaiderIsNamedByALookup(t *testing.T) {
	t.Parallel()
	c, _ := recordedLookups(t)
	report, _ := recordedKill(t)
	var roster []string
	for _, a := range report.MasterData.Actors {
		roster = append(roster, a.Name)
	}
	if len(roster) < 10 {
		t.Fatalf("the recorded roster has %d players; the check would prove little", len(roster))
	}
	for _, pull := range []struct{ encounter, fight int }{{3429, 29}, {3492, 35}} {
		text := everyAnswer(t, c, recordedPullRef(t, c, pull.encounter, pull.fight), "Power Infusion", "Bloodlust")
		for _, name := range append(roster, fixture.FakeCode, fixture.FakeRealm) {
			if strings.Contains(text, name) {
				t.Errorf("fight %d: an answer carries %q", pull.fight, name)
			}
		}
	}
}

// A second round of questions about the recorded wipe asks the recording
// nothing: every stream was read once, whole, in the first.
func TestASecondQuestionAboutTheRecordedWipeMakesNoRequest(t *testing.T) {
	t.Parallel()
	c, wire := recordedLookups(t)
	cache := NewCache(c)
	ref := recordedPullRef(t, cache, 3492, 35)
	everyAnswer(t, cache, ref, "Power Infusion")
	first := wire.api.Load()
	if _, err := cache.HitsTaken(context.Background(), ref, Span{From: sec(30), To: sec(60)}); err != nil {
		t.Fatal(err)
	}
	everyAnswer(t, cache, ref, "Bloodlust")
	if got := wire.api.Load(); got != first {
		t.Errorf("a second round asked the recording %d more times, want none", got-first)
	}
}
