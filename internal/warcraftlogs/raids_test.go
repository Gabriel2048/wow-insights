package warcraftlogs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

// zones is what Warcraft Logs lists in the middle of a season: the raid people
// are in, last season's, the next one already there and closed, its test realm
// open, single bosses with a zone of their own, dungeons, and whole raids timed
// as one boss, which have the highest numbers of all.
const zones = `{"data":{"rateLimitData":{"limitPerHour":3600,"pointsSpentThisHour":5,"pointsResetIn":900},"worldData":{"expansions":[{"zones":[
	{"id":55,"name":"Mythic+ Season 2","frozen":false,"encounters":[{"id":12993,"name":"A Dungeon"},{"id":12994,"name":"Another"}],"difficulties":[{"id":10}]},
	{"id":509,"name":"Complete Raids (A / B)","frozen":false,"encounters":[{"id":3175,"name":"A"},{"id":3198,"name":"B"}],"difficulties":[{"id":5},{"id":4}]},
	{"id":46,"name":"Last Season","frozen":true,"encounters":[{"id":3306,"name":"Old Boss"},{"id":3178,"name":"Old Pair"}],"difficulties":[{"id":5},{"id":4}]},
	{"id":60,"name":"Next Season (PTR)","frozen":false,"encounters":[{"id":53540,"name":"New Boss"},{"id":53541,"name":"Newer Boss"}],"difficulties":[{"id":5},{"id":4}]},
	{"id":59,"name":"Next Season","frozen":true,"encounters":[{"id":3540,"name":"New Boss"},{"id":3541,"name":"Newer Boss"}],"difficulties":[{"id":5},{"id":4}]},
	{"id":56,"name":"A Lone Boss","frozen":false,"encounters":[{"id":3159,"name":"Lone Boss"}],"difficulties":[{"id":5},{"id":4}]},
	{"id":53,"name":"This Season","frozen":false,"encounters":[{"id":3470,"name":"First Boss"},{"id":3445,"name":"Second Boss"}],"difficulties":[{"id":5},{"id":4}]}
]}]}}}`

func listedRaids(t *testing.T) []Raid {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"t","expires_in":3600}`))
	})
	mux.HandleFunc("POST /api", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(zones)) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	raids, err := New("id", "secret", WithBaseURL(srv.URL+"/oauth/token", srv.URL+"/api")).Raids(context.Background())
	if err != nil {
		t.Fatalf("Raids() returned error: %v", err)
	}
	return raids
}

// The front page has to follow a new season by itself.
func TestTheCurrentRaidIsTheOnePeopleAreIn(t *testing.T) {
	raids := listedRaids(t)
	if raid, ok := CurrentRaid(raids); !ok || raid.Name != "This Season" {
		t.Errorf("the current raid is %q, want This Season", raid.Name)
	}
	// The day the next one opens, nothing but its rankings changes.
	for i := range raids {
		if raids[i].Name == "Next Season" {
			raids[i].Frozen = false
		}
	}
	if raid, _ := CurrentRaid(raids); raid.Name != "Next Season" {
		t.Errorf("the current raid is %q after the next one opened", raid.Name)
	}
	if _, ok := CurrentRaid(nil); ok {
		t.Error("found a current raid in an empty list")
	}
}

// A plan can be opened for a boss of any season, and it needs its name.
func TestABossOfAnotherSeasonIsFound(t *testing.T) {
	raids := listedRaids(t)
	if b, ok := FindBoss(raids, 3178); !ok || b.Name != "Old Pair" {
		t.Errorf("encounter 3178 is %q, want Old Pair", b.Name)
	}
	for id, what := range map[int]string{12993: "a dungeon's boss", 3175: "a whole raid", 53540: "a test realm's boss", 1: "nothing"} {
		if b, ok := FindBoss(raids, id); ok {
			t.Errorf("%s is listed as the raid boss %q", what, b.Name)
		}
	}
}

func TestTheRaidsAreAskedForOnceADay(t *testing.T) {
	src := &fakeSource{}
	cache := NewCache(src)
	for range 3 {
		if _, err := cache.Raids(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if got := src.raidLists.Load(); got != 1 {
		t.Errorf("three visits asked for the raids %d times, want once", got)
	}
}

// In the first days of a raid the eighth kill, which makes a plan possible, can
// be minutes old. It joins within the hour, and the kills already read cost
// nothing again.
func TestANewKillJoinsThePlanAfterAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ranked := 7
		src := &fakeSource{ranked: func(int) (rankedPage, error) { return rankedPage{rows: rankedKills("Peer", ranked)}, nil }}
		cache := NewCache(src)
		read := func() int {
			set, err := cache.Kills(context.Background(), killQuery(), fire)
			if err != nil {
				t.Fatal(err)
			}
			return len(set.Kills)
		}
		read()
		ranked = 8
		if got := read(); got != 7 {
			t.Errorf("%d kills a moment later, want the 7 that are kept", got)
		}
		pulls := src.killPulls.Load()
		time.Sleep(time.Hour + time.Minute)
		if got := read(); got != 8 {
			t.Errorf("%d kills an hour later, want the new one among them", got)
		}
		if got := src.killPulls.Load() - pulls; got != 1 {
			t.Errorf("read %d kills an hour later, want only the new one", got)
		}
	})
}
