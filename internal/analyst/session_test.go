package analyst

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// goodNight is an answer about the recorded pull that hand_in takes: one pull
// can show no habit, so the finding says it can't tell.
func goodNight() map[string]any {
	return map[string]any{
		"headline": "One pull is too little to tell what you keep doing. Your Combustions line up with better players'.",
		"findings": []any{map[string]any{
			"title": "Hold Combustion for Stage Two", "change": "Press it as Stage Two begins.", "when": "At about 2:10",
			"why": "The boss takes more damage then.", "how_often": "In your one pull, and in 10 of 12 better players' kills.",
			"kind": cantTell, "misread": "", "misread_shown_by": "",
			"worth_percent": 0, "measured_with": notMeasured, "worked_out": "One pull can't show what it is worth.",
			"sure": notProven, "depends_on_answer": false, "picture": "",
		}},
		"already_right": []any{"Your opener."},
		"question":      "",
		"dont_know":     []any{"Whether this holds over more pulls."},
	}
}

// A look over the recorded night, from the first message to the answer:
// Claude runs a script that calls two of our functions, hands in an answer
// that talks about our files, is told why it was refused, and hands in again.
// The answer is what was handed in through the function, never the output
// format, and nothing that left this process names a raider of the recording.
func TestALookHandsItsAnswerInThroughAFunction(t *testing.T) {
	bad := goodNight()
	bad["headline"] = "In me-1 your Combustion matches kills.json."
	fake := &claude{t: t, turns: []turn{
		answers("tool_use", thinks("Opening the files first."), script("s1", "print(await side_by_side(...))"),
			fromScript("c1", "side_by_side", "s1", map[string]any{"a": []string{"me-1"}, "b": []string{"kill-1", "kill-2", "kill-3"}}),
			fromScript("c2", "hits_taken", "s1", map[string]any{"pulls": []string{"me-1"}, "from": 0, "to": 60})),
		answers("tool_use", direct("h1", "hand_in", bad)),
		answers("tool_use", direct("h2", "hand_in", goodNight())),
	}}
	l := coachOver(t, recordedLogs(t), fake).NewLook(recordedNight())
	if err := l.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if l.Answer == nil || l.Answer.Headline != goodNight()["headline"] {
		t.Fatalf("the answer is %+v, want the second one handed in", l.Answer)
	}
	if l.Requests != 3 || l.Refused != 1 || l.Calls != 2 || l.Scripts != 1 {
		t.Errorf("requests %d, refused %d, calls %d, scripts %d; want 3, 1, 2, 1", l.Requests, l.Refused, l.Calls, l.Scripts)
	}
	if l.Dollars <= 0 {
		t.Errorf("the look cost $%g; every request has a price", l.Dollars)
	}

	// The refusal reached Claude, with the reasons.
	req := fake.requests[2]
	msgs := req["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)["content"].([]any)[0].(map[string]any)
	if last["is_error"] != true || !strings.Contains(resultText(last), `"me-1"`) || !strings.Contains(resultText(last), `"kills.json"`) {
		t.Errorf("the refusal sent back was %v, want an error naming me-1 and kills.json", last)
	}
	// The functions answered from a script, as text a script reads.
	first := fake.requests[1]["messages"].([]any)
	calls := first[len(first)-1].(map[string]any)["content"].([]any)
	if len(calls) != 2 || !strings.Contains(resultText(calls[0].(map[string]any)), `"the_cooldown":"Combustion"`) {
		t.Errorf("side_by_side answered %v, want the cooldown named first", calls)
	}

	// The request asks for what the design agreed: Opus 5.5 at high effort,
	// summarised adaptive thinking, and our functions callable from scripts.
	if req["model"] != "claude-opus-5-5" {
		t.Errorf("model %v, want claude-opus-5-5", req["model"])
	}
	if oc := req["output_config"].(map[string]any); oc["effort"] != "high" {
		t.Errorf("output_config %v, want effort high", oc)
	}
	if th := req["thinking"].(map[string]any); th["type"] != "adaptive" || th["display"] != "summarized" {
		t.Errorf("thinking %v, want adaptive with summaries", th)
	}
	for _, x := range req["tools"].([]any) {
		tool := x.(map[string]any)
		name, _ := tool["name"].(string)
		switch name {
		case "code_execution", "":
		case "draw", "hand_in":
			if tool["strict"] != true {
				t.Errorf("%s is not strict; what is handed in must have the form's shape", name)
			}
		default:
			if callers, _ := tool["allowed_callers"].([]any); len(callers) != 1 {
				t.Errorf("%s can be called by %v, want only from the model's scripts", name, tool["allowed_callers"])
			}
		}
	}
	if _, ok := req["output_format"]; ok {
		t.Errorf("the request asks for an output format; the answer must come through hand_in")
	}

	// Nothing sent holds a name of the recording's roster, nor its code.
	roster := append(recordedRoster(t), "ExampleReport123")
	sent := strings.ToLower(fake.sentText())
	for _, name := range roster {
		if containsWord(sent, strings.ToLower(name)) {
			t.Errorf("%q from the recording's roster was sent to Claude", name)
		}
	}
	if fake.files != 4 {
		t.Errorf("%d files were sent, want README.md, kills.json, my_pulls.json and abilities.json", fake.files)
	}
}

// recordedRoster is every name in the recorded report, read from the
// recording itself rather than through the code under test. Servers are not
// searched for: a realm can be named like a potion, see guarded.
func recordedRoster(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/masterdata.json")
	if err != nil {
		t.Fatal(err)
	}
	var md struct {
		Data struct {
			ReportData struct {
				Report struct {
					MasterData struct {
						Actors []struct{ Name string }
					}
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &md); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range md.Data.ReportData.Report.MasterData.Actors {
		out = append(out, a.Name)
	}
	if len(out) < 10 {
		t.Fatalf("the recording has %d names; the search would prove nothing", len(out))
	}
	return out
}

// A look that sees a name about to leave sends nothing more. Here a lookup's
// answer carries one, as a defect upstream would.
func TestANameAboutToLeaveStopsTheLook(t *testing.T) {
	fake := &claude{t: t, turns: []turn{
		answers("tool_use", script("s1", "..."), fromScript("c1", "side_by_side", "s1", map[string]any{"a": []string{"me-1"}, "b": []string{"kill-1"}})),
	}}
	l := coachOver(t, recordedLogs(t), fake).NewLook(recordedNight())
	ctx := context.Background()
	if err := l.read(ctx); err != nil {
		t.Fatal(err)
	}
	l.ws.roster.add("Combustion")
	files, err := l.files(nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.upload(ctx, files[1]); !errors.Is(err, ErrWouldLeak) {
		t.Errorf("uploading kills.json with Combustion on the roster gave %v, want ErrWouldLeak", err)
	}
	if fake.files != 0 {
		t.Errorf("%d files went out; a refused file must not", fake.files)
	}
}

// Each way a look can fail is a sentinel the page can say a sentence for.
// Nothing is read from Warcraft Logs and nothing is sent without a key.
func TestEachFailureIsASentinel(t *testing.T) {
	noKey := New("", nil, nil, nil).NewLook(recordedNight())
	if err := noKey.Run(context.Background()); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key gave %v, want ErrNoKey", err)
	}

	cases := []struct {
		name  string
		turns []turn
		want  error
	}{
		{"a refused key", []turn{{status: 401, body: `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`}}, ErrBadKey},
		{"no credit", []turn{{status: 400, body: `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`}}, ErrNoCredit},
		{"too busy", []turn{{status: 529, body: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}, {status: 529, body: `{}`}, {status: 529, body: `{}`}}, ErrBusy},
		{"a broken connection, three times", []turn{{broken: true}, {broken: true}, {broken: true}}, ErrBusy},
		{"declined", []turn{answers("refusal", says(""))}, ErrDeclined},
		{"never hands in", []turn{answers("end_turn", says("Done.")), answers("end_turn", says("Done.")), answers("end_turn", says("Done.")), answers("end_turn", says("Done."))}, ErrGaveUp},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &claude{t: t, turns: tc.turns}
			l := coachOver(t, recordedLogs(t), fake).NewLook(recordedNight())
			if err := l.Run(context.Background()); !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
			if len(fake.turns) != 0 {
				t.Errorf("%d scripted answers were never asked for", len(fake.turns))
			}
		})
	}
}

// A stream that breaks is tried again, and a response cut off at its length
// is asked to go on: neither ends a look that can still hand in.
func TestABrokenStreamAndACutOffGoOn(t *testing.T) {
	fake := &claude{t: t, turns: []turn{
		{broken: true},
		answers("max_tokens", thinks("Working through every pull.")),
		answers("tool_use", direct("h1", "hand_in", goodNight())),
	}}
	l := coachOver(t, recordedLogs(t), fake).NewLook(recordedNight())
	if err := l.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v (a broken stream and a cut-off are both survivable)", err)
	}
	msgs := fake.requests[2]["messages"].([]any)
	nudge := msgs[len(msgs)-1].(map[string]any)["content"].([]any)[0].(map[string]any)
	if !strings.Contains(nudge["text"].(string), "cut off") {
		t.Errorf("after a cut-off it was told %v, want to go on from where it was", nudge)
	}
}

// A look is bounded: near the end of its requests every answer tells Claude
// to hand in what it has, and past them it gives up.
func TestALookIsBounded(t *testing.T) {
	call := func(n string) turn {
		return answers("tool_use", script("s"+n, "..."), fromScript("c"+n, "waits", "s"+n, map[string]any{"pulls": []string{"me-1"}, "spell": "Combustion"}))
	}
	fake := &claude{t: t, turns: []turn{call("1"), call("2"), call("3"), call("4")}}
	c := coachOver(t, recordedLogs(t), fake)
	c.maxRequests = 4
	l := c.NewLook(recordedNight())
	if err := l.Run(context.Background()); !errors.Is(err, ErrGaveUp) {
		t.Fatalf("got %v, want ErrGaveUp after 4 requests", err)
	}
	early := resultText(lastResults(t, fake, 1)["c1"])
	late := resultText(lastResults(t, fake, 3)["c3"])
	if strings.Contains(early, windDownNote) || !strings.Contains(late, windDownNote) {
		t.Errorf("the note to hand in came early=%v late=%v; want only near the end", strings.Contains(early, windDownNote), strings.Contains(late, windDownNote))
	}

	// And by time: a clock already past the end leaves nothing to wait for.
	fake = &claude{t: t, turns: []turn{answers("end_turn", says("..."))}}
	c = coachOver(t, recordedLogs(t), fake)
	c.maxTime = time.Nanosecond
	if err := c.NewLook(recordedNight()).Run(context.Background()); !errors.Is(err, ErrGaveUp) {
		t.Errorf("a look out of time gave %v, want ErrGaveUp", err)
	}
}

// lastResults are the tool results sent in request n, from 0.
func lastResults(t *testing.T, fake *claude, n int) map[string]map[string]any {
	t.Helper()
	msgs := fake.requests[n]["messages"].([]any)
	out := map[string]map[string]any{}
	for _, x := range msgs[len(msgs)-1].(map[string]any)["content"].([]any) {
		b := x.(map[string]any)
		if id, ok := b["tool_use_id"].(string); ok {
			out[id] = b
		}
	}
	return out
}

// Debug mode writes the look down as it happens: the instructions, every
// script and what it printed, every call with its input and answer, what
// hand_in refused and why, what each request cost, and the answer. Never the
// key.
func TestDebugModeWritesEverythingButTheKey(t *testing.T) {
	bad := goodNight()
	bad["findings"].([]any)[0].(map[string]any)["picture"] = "picture-9"
	fake := &claude{t: t, turns: []turn{
		answers("tool_use", thinks("Opening the files first."), script("s1", "print(open('README.md').read())"),
			map[string]any{"type": "code_execution_tool_result", "tool_use_id": "s1",
				"content": map[string]any{"type": "code_execution_result", "stdout": "# What is in these files", "stderr": "", "return_code": 0, "content": []any{}}},
			script("s2", "await waits(...)"),
			fromScript("c1", "waits", "s2", map[string]any{"pulls": []string{"me-1"}, "spell": "Combustion"})),
		answers("tool_use", direct("h1", "hand_in", bad)),
		answers("tool_use", says("Handing it in."), direct("h2", "hand_in", goodNight())),
	}}
	dir := t.TempDir()
	l := coachOver(t, recordedLogs(t), fake, WithDebug(dir)).NewLook(recordedNight())
	if err := l.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if l.Folder == "" || !strings.HasPrefix(l.Folder, filepath.Join(dir, "looks", "3429-4")) {
		t.Fatalf("the look was written to %q, want a folder under %s/looks/3429-4", l.Folder, dir)
	}
	md, err := os.ReadFile(filepath.Join(l.Folder, "log.md"))
	if err != nil {
		t.Fatal(err)
	}
	log := string(md)
	for _, want := range []string{
		"You are a raid analyst",                 // the instructions
		"### `lines_up_with`",                    // the functions as sent
		"README.md",                              // the files
		"**It thinks:** Opening the files first", // the thinking summary
		"**Its script:**", "print(open('README.md').read())",
		"**The script printed**", "# What is in these files",
		"**`waits` answered**", `"spell":"Combustion"`, // a call, its input and its answer
		"hand_in refused it", "picture-9", // the refusal and why
		"## Request 1", "$", // what each request cost
		"**It says:** Handing it in.",
		goodNight()["headline"].(string), // the answer
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log.md does not hold %q", want)
		}
	}
	wire, err := os.ReadFile(filepath.Join(l.Folder, "wire.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(wire), "\n"); lines < 7 {
		t.Errorf("wire.jsonl has %d lines, want every request: 4 files and 3 messages", lines)
	}
	for name, b := range map[string][]byte{"log.md": md, "wire.jsonl": wire} {
		if strings.Contains(string(b), "test-key-never-written") {
			t.Errorf("%s holds the key", name)
		}
	}
	for _, f := range []string{"log.md", "wire.jsonl"} {
		info, err := os.Stat(filepath.Join(l.Folder, f))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s is %v, want readable by its owner only", f, info.Mode().Perm())
		}
	}
}
