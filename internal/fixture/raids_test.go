package fixture

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The list of raids goes back years and holds hundreds of names, all of them
// the game's. A raider named like a boss must not rename the boss.
func TestTheRecordedRaidsKeepTheGamesOwnNames(t *testing.T) {
	const raids = `{"data":{"worldData":{"expansions":[{"zones":[{"id":53,"name":"Grimspire","frozen":false,
		"encounters":[{"id":3470,"name":"Vexmira"}],"difficulties":[{"id":5}]}]}]}}}`
	others := peerAPI(t)
	list := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(raids)) }))
	t.Cleanup(list.Close)
	rec := NewRecorder()
	post(t, rec, others.URL, "Report", map[string]any{"code": subjectCode})
	post(t, rec, others.URL, "Rankings", rankingsVars())
	post(t, rec, list.URL, "Raids", map[string]any{})
	dir := t.TempDir()
	if err := rec.Write(dir); err != nil {
		t.Fatalf("Write refused the list of raids: %v", err)
	}
	replay, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	served := replayed(t, replay, "Raids", map[string]any{})
	for _, name := range []string{"Grimspire", "Vexmira"} {
		if !strings.Contains(served, name) {
			t.Errorf("%q was rewritten: %s", name, served)
		}
	}
}
