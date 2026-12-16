package fixture

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// mindControlled is a raid-mate of the better player: in the damage graph as a
// target, and on no rankings page, so there is no rule with their name in it.
const mindControlled = "Quillara"

// killVars are a Kill request's variables. The health filter carries the name
// as well, and must not find its way into a file name.
func killVars(p peer) map[string]any {
	return map[string]any{"code": p.code, "id": p.fight, "filter": filterFor(p.name),
		"start": 1000, "end": 301000, "withHealth": true, "health": filterFor(p.name) + " and ability.id = 11366"}
}

// killBody is a better player's kill as the API sends it. Its game names hold
// another ranked player's realm and guild as ordinary words.
func killBody(target, targetType string) string {
	return `{"data":{"reportData":{"report":{
		"casts":{"data":[{"timestamp":2000,"type":"cast","sourceID":41,"targetID":30,"abilityGameID":133}],"nextPageTimestamp":null},
		"bossCasts":{"data":[],"nextPageTimestamp":null},
		"damage":{"data":{"series":[{"name":"Zul'jan","id":30,"guid":9,"type":"Boss","data":[1]},
			{"name":"` + target + `","id":8,"guid":55512345,"type":"` + targetType + `","data":[1]},{"name":"Total","id":"Total","type":"Total","data":[2]}]}},
		"health":{"data":[{"timestamp":2500,"type":"damage","sourceID":41,"targetID":30,"resourceActor":2,"hitPoints":9,"maxHitPoints":10}],"nextPageTimestamp":null},
		"fights":[{"encounterID":3429,"startTime":1000,"endTime":301000,"phaseTransitions":[]}],
		"phases":[{"encounterID":3429,"phases":[{"id":1,"name":"Stage One: Hollowmere","isIntermission":false}]}],
		"masterData":{"abilities":[{"gameID":391403,"name":"Mind Flay: Cindermark"}],"npcs":[{"id":30,"name":"Zul'jan","subType":"Boss","gameID":1}]}}}}}`
}

// recordKill records the subject's report, the rankings and one better
// player's kill.
func recordKill(t *testing.T, body string, withRankings bool) (string, error) {
	t.Helper()
	others := peerAPI(t)
	kill := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(kill.Close)
	rec := NewRecorder()
	post(t, rec, others.URL, "Report", map[string]any{"code": subjectCode})
	if withRankings {
		post(t, rec, others.URL, "Rankings", rankingsVars())
	}
	post(t, rec, kill.URL, "Kill", killVars(peers()[0]))
	dir := t.TempDir()
	return dir, rec.Write(dir)
}

// A recorded kill names nobody, in the file or in its name, and that includes
// a raid-mate who appears nowhere else in the recording.
func TestARecordedKillNamesNobody(t *testing.T) {
	dir, err := recordKill(t, killBody(mindControlled, "Priest"), true)
	if err != nil {
		t.Fatalf("Write refused a kill it can redact: %v", err)
	}
	p := peers()[0]
	for name, body := range readAll(t, dir) {
		for _, real := range []string{p.name, p.code, mindControlled, subjectCode, "55512345"} {
			if strings.Contains(strings.ToLower(name+body), strings.ToLower(real)) {
				t.Errorf("%s carries a real value", name)
			}
		}
	}
}

// A kill brings its report's whole table of spells and NPCs. A hundred ranked
// players' realms and guilds are ordinary words often enough that replacing
// them there would rename spells, and the offline plan would print it.
func TestARecordedKillKeepsTheGamesOwnNames(t *testing.T) {
	dir, err := recordKill(t, killBody(mindControlled, "Priest"), true)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range readAll(t, dir) {
		if !strings.HasPrefix(name, "kill-") {
			continue
		}
		for _, game := range []string{"Mind Flay: Cindermark", "Stage One: Hollowmere", "Zul'jan"} {
			if !strings.Contains(body, game) {
				t.Errorf("%q was rewritten: %s", game, body)
			}
		}
		return
	}
	t.Fatal("no kill was written")
}

// With no rankings page there is no pseudonym for the player, so their file
// could only be written under their real name.
func TestAKillWithoutItsRankingIsRefusedWithoutBeingNamed(t *testing.T) {
	_, err := recordKill(t, killBody("Soulcoiler", "NPC"), false)
	p := peers()[0]
	if err == nil {
		t.Fatal("a kill was written with no rankings page to redact its player against")
	}
	if strings.Contains(err.Error(), p.name) || strings.Contains(err.Error(), p.code) {
		t.Errorf("the refusal quotes a real value: %v", err)
	}
}

// The replay finds a kill by the pseudonyms its rankings page carries, though
// it is in a report that is not the recording's own.
func TestTheReplayServesAKill(t *testing.T) {
	dir, err := recordKill(t, killBody("Soulcoiler", "NPC"), true)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Data struct {
			WorldData struct {
				Encounter struct {
					CharacterRankings struct {
						Rankings []struct {
							Name   string
							Report struct{ Code string }
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(replayed(t, replay, "Rankings", rankingsVars())), &page); err != nil {
		t.Fatal(err)
	}
	row := page.Data.WorldData.Encounter.CharacterRankings.Rankings[0]
	served := replayed(t, replay, "Kill", killVars(peer{name: row.Name, code: row.Report.Code, fight: peers()[0].fight}))
	if !strings.Contains(served, `"maxHitPoints"`) {
		t.Errorf("the replay did not serve the kill: %s", served)
	}
}

// The rankings of an earlier patch are another page, not another copy of the
// current one; the current one keeps the name the committed recording has.
func TestAnEarlierPartitionIsItsOwnFile(t *testing.T) {
	now := mustKey(t, "Rankings", rankingsVars())
	if now != "rankings-3429-4-Mage-Fire-18-1" {
		t.Errorf("the current rankings are kept as %s; the committed recording would not be found", now)
	}
	vars := rankingsVars()
	vars["partition"] = 1
	if before := mustKey(t, "Rankings", vars); before == now {
		t.Error("two partitions share a file, and one would replace the other")
	}
}
