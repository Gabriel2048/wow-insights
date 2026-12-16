package fixture

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// nightAPI answers what finding and reading a night asks, for Emberly of Argent
// Dawn, whose realm is spelt three ways and who is also in a report nobody is
// recording. target is who the second line of the damage is about.
func nightAPI(t *testing.T, target, targetType string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body graphQLRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		report := func(s string) { _, _ = fmt.Fprintf(w, `{"data":{"reportData":{"report":{%s}}}}`, s) }
		switch body.OperationName {
		case "Report":
			report(`"code":"` + subjectCode + `","title":"A night","startTime":1,"endTime":2,"owner":{"name":"Oathbinder"}`)
		case "MasterData":
			report(`"masterData":{"abilities":[{"gameID":133,"name":"Fireball"}],"npcs":[{"id":30,"name":"Zul'jan","subType":"Boss","gameID":1}],
				"actors":[{"id":5,"name":"Emberly","type":"Player","subType":"Mage","server":"ArgentDawn"}]}`)
		case "BossFights":
			report(`"startTime":1,"endTime":2,"region":{"id":2,"slug":"EU"},"zone":{"id":53},"archiveStatus":{"isArchived":false,"isAccessible":true},
				"fights":[{"id":4,"kill":false,"startTime":1000,"endTime":61000,"inProgress":false,"friendlyPlayers":[5]}]`)
		case "Realms":
			_, _ = w.Write([]byte(`{"data":{"worldData":{"region":{"servers":{"has_more_pages":false,"data":[
				{"normalizedName":"ArgentDawn","slug":"argent-dawn"},{"normalizedName":"Grimspire","slug":"grimspire"}]}}}}}`))
		case "CharacterReports":
			_, _ = w.Write([]byte(`{"data":{"characterData":{"character":{"recentReports":{"data":[
				{"code":"` + peerCodeA + `","startTime":1,"endTime":2,"zone":{"id":53}},{"code":"` + subjectCode + `","startTime":1,"endTime":2,"zone":{"id":53}}]}}}}}`))
		case "NightEvents":
			report(`"casts":{"data":[{"timestamp":2000,"type":"cast","sourceID":5,"targetID":30,"abilityGameID":133,"fight":4}],"nextPageTimestamp":null},
				"bossCasts":{"data":[],"nextPageTimestamp":null},"health":{"data":[],"nextPageTimestamp":null},
				"deaths":{"data":[{"timestamp":3000,"type":"death","targetID":5,"fight":4}],"nextPageTimestamp":null},
				"fights":[{"id":4,"encounterID":3429,"phaseTransitions":[]}],"phases":[]`)
		case "PullDamage":
			report(`"damage":{"data":{"series":[{"name":"Zul'jan","id":30,"guid":9,"type":"Boss","data":[1]},
				{"name":"` + target + `","id":8,"guid":7,"type":"` + targetType + `","data":[1]}]}}`)
		default:
			t.Errorf("unexpected operation %q", body.OperationName)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// nightRequests is what the client asks for one night, in order.
func nightRequests(code, name, realm string) []graphQLRequest {
	return []graphQLRequest{
		{"Report", map[string]any{"code": code}},
		{"BossFights", map[string]any{"code": code, "encounter": 3429, "difficulty": 4}},
		{"MasterData", map[string]any{"code": code}},
		{"Realms", map[string]any{"region": 2, "page": 1}},
		{"CharacterReports", map[string]any{"name": name, "realm": realm, "region": "EU"}},
		{"NightEvents", map[string]any{"code": code, "ids": []int{4}, "source": 5, "end": 61000,
			"castsFrom": 1000, "bossCastsFrom": 1000, "healthFrom": 1000, "deathsFrom": 1000}},
		{"PullDamage", map[string]any{"code": code, "id": 4, "source": 5, "start": 1000, "end": 61000}},
	}
}

func recordNight(t *testing.T, target, targetType string) (string, error) {
	t.Helper()
	srv := nightAPI(t, target, targetType)
	rec := NewRecorder()
	for _, q := range nightRequests(subjectCode, "Emberly", "argent-dawn") {
		post(t, rec, srv.URL, q.OperationName, q.Variables)
	}
	dir := t.TempDir()
	return dir, rec.Write(dir)
}

// A recorded night names nobody, in the files or in their names: not the
// player, not their realm in any spelling, and not the other reports they are
// in. The realms left out of the list would say which were replaced, so only
// the replaced ones are kept.
func TestARecordedNightNamesNobody(t *testing.T) {
	dir, err := recordNight(t, "Soulcoiler", "NPC")
	if err != nil {
		t.Fatalf("Write refused a night it can redact: %v", err)
	}
	files := readAll(t, dir)
	if len(files) != 7 {
		t.Errorf("%d files, want one for each of the 7 requests", len(files))
	}
	for name, body := range files {
		for _, real := range []string{"Emberly", "ArgentDawn", "argent-dawn", "Grimspire", "Oathbinder", subjectCode, peerCodeA} {
			if strings.Contains(strings.ToLower(name+body), strings.ToLower(real)) {
				t.Errorf("%s carries a real value", name)
			}
		}
	}
}

// The offline app finds the night by the pseudonyms the recording gave it, and
// finds that one alone: a directory holds one report.
func TestTheReplayServesANight(t *testing.T) {
	dir, err := recordNight(t, "Soulcoiler", "NPC")
	if err != nil {
		t.Fatal(err)
	}
	replay, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range nightRequests(FakeCode, "Testmage", FakeRealm) {
		got := replayed(t, replay, q.OperationName, q.Variables)
		switch q.OperationName {
		case "CharacterReports":
			if strings.Count(got, `"code"`) != 1 || !strings.Contains(got, FakeCode) {
				t.Errorf("the search finds %s, want the recorded report alone", got)
			}
		case "Realms":
			if !strings.Contains(got, `"slug":"`+FakeRealm+`"`) {
				t.Errorf("the player's realm is not in the list: %s", got)
			}
		case "NightEvents":
			if !strings.Contains(got, `"death"`) {
				t.Errorf("the night came back without its events: %s", got)
			}
		}
	}
}

// A raid-mate hit under mind control is a line in the damage. One the roster
// does not have has no pseudonym, and is refused.
func TestANightWithAnUnknownPlayerAmongTheTargetsIsRefused(t *testing.T) {
	if _, err := recordNight(t, mindControlled, "Priest"); err == nil {
		t.Fatal("a player's name was written")
	} else if strings.Contains(err.Error(), mindControlled) {
		t.Errorf("the refusal quotes the name: %v", err)
	}
}

// Two pages of a night, and two nights, are different files, and fifty pulls
// still fit in a file name.
func TestANightsFilesAreToldApart(t *testing.T) {
	vars := func(castsFrom float64, ids ...any) map[string]any {
		return map[string]any{"ids": ids, "source": 5.0, "castsFrom": castsFrom, "bossCastsFrom": 1.0, "healthFrom": 1.0, "deathsFrom": 1.0}
	}
	first := mustKey(t, "NightEvents", vars(1, 2.0, 3.0, 4.0, 7.0))
	if first != "nightevents-5-2to4-7-1-1-1-1" {
		t.Errorf("key %s", first)
	}
	for _, other := range []map[string]any{vars(9, 2.0, 3.0, 4.0, 7.0), vars(1, 2.0, 4.0, 7.0)} {
		if mustKey(t, "NightEvents", other) == first {
			t.Errorf("%v shares a file with another request", other)
		}
	}
}
