package fixture

import (
	"strings"
	"testing"
)

// A ranked kill names the guild that made it and the guild's realm, in the
// fight's own rankings. Both were committed for real once. The guild here is
// named like a spell, which has to keep its name.
func TestTheGuildBehindAKillIsRedacted(t *testing.T) {
	body := `{"data":{"reportData":{"report":{"code":"` + subjectCode + `",
		"rankings":{"data":[{"fightID":29,"guild":{"id":1,"name":"Cindermark","server":{"id":2,"name":"Far Hollow","region":"EU"}}}]},
		"masterData":{"abilities":[{"gameID":1,"name":"Cindermark"}],"actors":[]}}}}}`
	r := redactorFor(t, body)
	out, err := r.apply([]byte(body))
	if err != nil {
		t.Fatalf("apply() returned error: %v", err)
	}
	if got := strings.Count(string(out), "Cindermark"); got != 1 {
		t.Errorf("the guild's name is there %d times, want once, as the spell: %s", got, out)
	}
	if strings.Contains(string(out), "Far Hollow") {
		t.Errorf("the guild's realm survived: %s", out)
	}
	tree, err := decode([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if r.verify(tree) == nil {
		t.Error("a recording with a real guild in it would be accepted")
	}
}

// The roster spells a realm as one word and the rankings as the game does, and
// the same raider has to come out on the same realm in both.
func TestARealmSpeltTwoWaysIsRedactedInBoth(t *testing.T) {
	body := `{"data":{"reportData":{"report":{"code":"` + subjectCode + `",
		"rankings":{"data":[{"roles":{"dps":{"characters":[{"name":"Vexmira","server":{"id":2,"name":"Far Hollow","region":"EU"}}]}}}]},
		"masterData":{"abilities":[],"actors":[{"name":"Vexmira","subType":"Mage","server":"FarHollow"}]}}}}}`
	out, err := redactorFor(t, body).apply([]byte(body))
	if err != nil {
		t.Fatalf("apply() returned error: %v", err)
	}
	if strings.Contains(string(out), "Hollow") || strings.Count(string(out), `"`+FakeRealm+`"`) != 2 {
		t.Errorf("want %s in the roster and in the rankings: %s", FakeRealm, out)
	}
}
