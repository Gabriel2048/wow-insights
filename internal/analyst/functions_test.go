package analyst

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// recordedLook is a Night over the recording, read and ready for its
// functions to be called.
func recordedLook(t *testing.T) *Look {
	t.Helper()
	l := coachOver(t, recordedLogs(t), &claude{t: t}).NewLook(recordedNight())
	if err := l.read(context.Background()); err != nil {
		t.Fatalf("read: %v", err)
	}
	return l
}

// callIt calls one function as Claude's script would, and returns its answer
// as the script reads it.
func callIt(t *testing.T, l *Look, name string, in any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range l.kit() {
		if f.name == name {
			v, err := f.run(context.Background(), raw)
			if err != nil {
				return "", err
			}
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			return string(b), nil
		}
	}
	t.Fatalf("there is no function %s", name)
	return "", nil
}

// Every function answers over the recorded kill of The Coiled Altar, with
// what a player would recognise in it: they were hit, they had Combustion
// ready, Fireball did damage, the raid had Bloodlust. And no answer names a
// raider of the recording.
func TestEveryFunctionAnswersOverTheRecordedPull(t *testing.T) {
	l := recordedLook(t)
	kills := []string{"kill-1", "kill-2", "kill-3", "kill-4"}
	calls := []struct {
		name string
		in   any
		want string
	}{
		{"side_by_side", map[string]any{"a": []string{"me-1"}, "b": kills}, `"the_cooldown":"Combustion"`},
		{"waits", map[string]any{"pulls": []string{"me-1"}, "spell": "Combustion"}, `"waited"`},
		{"lines_up_with", map[string]any{"pulls": kills, "spell": "Combustion", "nth": 2}, `"follows"`},
		{"replay", map[string]any{"spell": "Combustion"}, `"valued_by":"stretches with a use`},
		{"quiet", map[string]any{}, `"enough"`},
		{"compare", map[string]any{"a": []any{map[string]any{"id": "me-1", "at": 0}}, "b": []any{map[string]any{"id": "kill-1", "at": 0}, map[string]any{"id": "kill-2", "at": 0}}, "from": 0, "to": 60}, `"unfair_because"`},
		{"hits_taken", map[string]any{"pulls": []string{"me-1"}}, `"hits":[[`},
		{"auras", map[string]any{"pulls": []string{"me-1"}, "what": auraKinds[3]}, `"auras":[[`},
		{"positions", map[string]any{"pulls": []string{"me-1"}, "from": 30, "to": 60}, `"the player"`},
		{"damage_by_spell", map[string]any{"pulls": []string{"me-1"}}, `"spell":"Fireball"`},
		{"raid", map[string]any{"pulls": []string{"me-1"}}, `"bloodlust":[[`},
		{"builds", map[string]any{"pulls": []string{"me-1"}}, `"talents":[`},
		{"draw", map[string]any{"title": "Your Combustions", "pull": "me-1", "from": 0, "to": 120,
			"boss": []any{}, "rows": []any{map[string]any{"label": "You", "pulls": []string{"me-1"}, "spell": "", "at": []any{}, "late": []any{1}}}, "note": "Where you pressed."}, `"picture":"picture-1"`},
	}
	roster := recordedRoster(t)
	for _, c := range calls {
		out, err := callIt(t, l, c.name, c.in)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !strings.Contains(out, c.want) {
			t.Errorf("%s answered %.300s; want it to hold %s", c.name, out, c.want)
		}
		for _, name := range roster {
			if containsWord(strings.ToLower(out), strings.ToLower(name)) {
				t.Errorf("%s answered with %q, a raider of the recording", c.name, name)
			}
		}
	}
}

// A function given what it can't use says so in words the model can act on:
// an id that is no pull, a kill where the player's own pulls are wanted, and
// the player's pulls in a look that has none.
func TestAFunctionSaysWhatIsWrongWithItsInput(t *testing.T) {
	l := recordedLook(t)
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"waits", map[string]any{"pulls": []string{"me-9"}, "spell": "Combustion"}, `there is no pull "me-9"`},
		{"replay", map[string]any{"pulls": []string{"kill-1"}, "spell": "Combustion"}, "kill-1 is a better player's kill"},
		{"waits", map[string]any{"pulls": []string{"me-1"}, "spel": "Combustion"}, "the input doesn't fit"},
		{"positions", map[string]any{"pulls": []string{"me-1"}, "from": 0, "to": 400}, "at most 240 seconds later"},
	}
	for _, c := range cases {
		if _, err := callIt(t, l, c.name, c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s with %v gave %v; want %q", c.name, c.in, err, c.want)
		}
	}
	l.ws.mine = nil
	if _, err := callIt(t, l, "quiet", map[string]any{}); err == nil || !strings.Contains(err.Error(), "no pulls of the player's") {
		t.Errorf("quiet in a plan gave %v; want it to say there are no pulls of the player's", err)
	}
}

// What a fix is worth is only ever a number one of our functions gave: replay
// notes the worth it gives, for hand_in to hold the answer to.
func TestAWorthOurFunctionsGaveCanBeHandedIn(t *testing.T) {
	l := recordedLook(t)
	l.worths = nil
	// The recording has one pull of the player's, too few for a worth; the
	// same pull twice is enough for replay to give one.
	twice := *l.ws.mine[0]
	twice.id = "me-2"
	l.ws.mine = append(l.ws.mine, &twice)
	l.ws.byID["me-2"] = &twice
	out, err := callIt(t, l, "replay", map[string]any{"spell": "Combustion", "first": 5})
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Enough  bool     `json:"enough"`
		Percent *float64 `json:"plan_adds_percent_of_damage"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if !r.Enough || r.Percent == nil {
		t.Skipf("replay found too little to measure in the recording (%s); nothing to hold an answer to", out)
	}
	if !l.fromUs(*r.Percent) || l.fromUs(*r.Percent+1) {
		t.Errorf("worths %v after replay gave %g; want that number, and only it, to count as ours", l.worths, *r.Percent)
	}
}

// The instructions and the functions stay in step: every function is named in
// the instructions, and every function the instructions name exists. A
// function renamed in one place and not the other would leave the coach
// calling something that is not there.
func TestTheInstructionsNameEveryFunction(t *testing.T) {
	l := &Look{Ask: Ask{Kind: Night}}
	var names []string
	for _, f := range l.kit() {
		names = append(names, f.name)
		if !strings.Contains(analystText, "`"+f.name+"`") {
			t.Errorf("the instructions never mention `%s`", f.name)
		}
		var schema map[string]any
		if err := json.Unmarshal(f.in, &schema); err != nil {
			t.Errorf("%s's schema is not JSON: %v", f.name, err)
		}
	}
	called := regexp.MustCompile("`([a-z]+(?:_[a-z]+)+)`")
	for _, m := range called.FindAllStringSubmatch(analystText, -1) {
		if !slices.Contains(names, m[1]) && !strings.Contains(readmeText+ownFields, "`"+m[1]+"`") {
			t.Errorf("the instructions name `%s`, which is neither a function nor a field of the files", m[1])
		}
	}
}

// A schema keeps its fields in the order they are written, since that is the
// order the model fills them in: a Go map would sort them.
func TestASchemaKeepsItsOrder(t *testing.T) {
	l := &Look{Ask: Ask{Kind: Night}}
	form := string(l.form())
	order := []string{`"headline"`, `"findings"`, `"title"`, `"change"`, `"kind"`, `"misread"`, `"worth_percent"`, `"measured_with"`, `"already_right"`, `"question"`, `"dont_know"`}
	at := -1
	for _, k := range order {
		i := strings.Index(form, k)
		if i < at {
			t.Errorf("%s comes before what was written ahead of it", k)
		}
		at = i
	}
}
