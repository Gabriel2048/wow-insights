package analyst

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
)

// tool is one function of ours. Most are called from the model's own Python,
// so that a big answer stays out of what it has to read; draw and hand_in are
// for the player, and it calls those itself.
type tool struct {
	name, about string
	in          json.RawMessage
	// direct is a function the model calls itself rather than from a script.
	direct bool
	// doing is what the page says while it runs.
	doing string
	run   func(context.Context, json.RawMessage) (any, error)
}

// call reads a function's input into the struct it takes. A field the model
// made up is an error it can read and correct, not something to ignore.
func call[T any](f func(context.Context, T) (any, error)) func(context.Context, json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var in T
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil {
			return nil, fmt.Errorf("the input doesn't fit: %w", err)
		}
		return f(ctx, in)
	}
}

// A schema is written out by hand, because the order of its fields is the
// order the model fills them in, and a Go map would sort them.
type field struct {
	name string
	of   json.RawMessage
}

// obj is an object of the fields in order. A name ending in "?" may be left
// out; in a strict schema, as hand_in's and draw's are, every field is asked
// for, since an optional one comes last and gets lost.
func obj(fields ...field) json.RawMessage {
	var b bytes.Buffer
	need := []string{}
	b.WriteString(`{"type":"object","properties":{`)
	for i, f := range fields {
		if i > 0 {
			b.WriteByte(',')
		}
		name, optional := strings.CutSuffix(f.name, "?")
		if !optional {
			need = append(need, name)
		}
		key, _ := json.Marshal(name)
		b.Write(key)
		b.WriteByte(':')
		b.Write(f.of)
	}
	r, _ := json.Marshal(need)
	fmt.Fprintf(&b, `},"required":%s,"additionalProperties":false}`, r)
	return b.Bytes()
}

func of(kind, about string) json.RawMessage {
	b, _ := json.Marshal(struct {
		Type        string `json:"type"`
		Description string `json:"description,omitempty"`
	}{kind, about})
	return b
}

func text(about string) json.RawMessage { return of("string", about) }
func num(about string) json.RawMessage  { return of("number", about) }
func yes(about string) json.RawMessage  { return of("boolean", about) }
func whole(about string) json.RawMessage {
	return of("integer", about)
}

func one(about string, v ...string) json.RawMessage {
	b, _ := json.Marshal(struct {
		Type        string   `json:"type"`
		Enum        []string `json:"enum"`
		Description string   `json:"description"`
	}{"string", v, about})
	return b
}

func many(items json.RawMessage, about string) json.RawMessage {
	a, _ := json.Marshal(about)
	return fmt.Appendf(nil, `{"type":"array","items":%s,"description":%s}`, items, a)
}

// tools are the functions of one look. Their order never changes, since a
// conversation is only cheap to go on with while everything before it is the
// same.
func (l *Look) kit() []tool {
	pulls := many(text(""), `Pull ids, such as ["me-1", "kill-3"]`)
	mine := many(text(""), `The player's pull ids, such as ["me-1", "me-2"]. All of them when left out`)
	from, to := num("Seconds from the pull to start at; the pull itself when left out"), num("Seconds from the pull to stop at; the end when left out")
	return []tool{
		{name: "side_by_side", doing: "Putting your play next to better players'", run: call(l.sideBySide),
			about: `Puts two groups of pulls side by side: how often each spell is cast inside the big cooldown, outside it, and at a boss that is nearly dead, with time spent casting nothing, casts given up and damage per second. A good first call, with the player's pulls as a and better players' as b: it shows where the two differ in every part of their play, not why.
Returns an object. Each table has rows [spell, a, b], where a and b are the middle of the pulls on that side. "casts_in_each_use_of_the_cooldown" counts casts in one use and in the 4 seconds before it, "casts_per_minute_outside_it" is per minute, and "percent_of_casts_at_a_boss_that_low" is the share of casts at a boss under that_low_is_below, outside the cooldown. The other values are pairs [a, b].`,
			in: obj(field{"a", pulls}, field{"b", pulls}, field{"health_below?", num("What counts as nearly dead, in percent. 30 when left out")})},
		{name: "waits", doing: "Checking how long cooldowns sat ready", run: call(l.waits),
			about: `How long a spell had been ready each time it was pressed, up to when the pull was lost for the player. The cooldown is measured as the shortest gap between two uses in any pull of this look.
Returns {"cooldown", "measured", "pulls": [{"id", "uses": [{"n", "ready", "pressed", "waited"}], "ready_unused_at_end"}]}, all in seconds. A wait isn't a mistake by itself: look at what it was for.`,
			in: obj(field{"pulls", pulls}, field{"spell", text("The spell, by name")}, field{"cooldown?", num("Seconds it takes to come back, when the measured value is wrong")})},
		{name: "lines_up_with", doing: "Finding what your presses follow", run: call(l.linesUpWith),
			about: `What the same press of a spell follows in every pull: the pull itself, the spell coming back, a boss cast's start or end, a stage, or a boss going under a health. It shows what a player goes by, which is where a misreading shows.
Returns {"pulls_with_that_press", "cues": [{"follows", "after", "within", "pulls"}]}, tightest first. "after" is the middle time from the cue to the press, below zero when the press comes first; "within" is the range that holds eight in ten of them. Two cues as tight as each other both fit, and nothing here can tell which one the player goes by.`,
			in: obj(field{"pulls", pulls}, field{"spell", text("The spell, by name")}, field{"nth", whole("Which press in each pull: 1 is the first")})},
		{name: "replay", doing: "Playing your pulls again with another plan", run: call(l.replay),
			about: `Goes through the player's own pulls again with another plan for one spell and says what that plan is worth. This is the measure for anything about when or how often a cooldown is pressed, big or small, so that the same mistake gets the same number every time: use its plan_adds_percent_of_damage as it is, and give it all of the player's pulls that show how they play.
Two kinds of plan. Pressing sooner: leave hold_for out, and it counts how many more uses would have finished before the pull was lost. Holding for something, such as adds: name the boss ability in hold_for, and it weighs what one use adds there against what it adds elsewhere, and the uses that holding costs.
Returns {"cooldown", "finished", "plan_finished", "valued_by", "enough", "plan_adds_per_pull", "plan_adds_percent_of_damage", "pulls": [{"id", "pressed", "plan", "finished", "plan_finished"}]}. Pressing sooner adds "one_use_adds", in damage, and how many stretches it rests on. Holding adds "each_moment" (what the first, second, third such moment is worth with a use on it and without, in seconds of the pull's own average damage, and how much of it hits adds), "one_use_elsewhere_adds_seconds", "uses_after_the_first" and "partly_measured_in_better_players_kills": when that is true, call the worth likely, not shown. When "enough" is false there was too little to measure, and there is no worth.`,
			in: obj(field{"pulls?", mine}, field{"spell", text("The spell, by name")},
				field{"first?", num("When the plan presses it first, in seconds. Left out, when the player did")},
				field{"delay?", num("How late after it is ready the plan presses, in seconds. 1.5 when left out")},
				field{"lasts?", num("How long one use lasts, in seconds. The big cooldown's when left out")},
				field{"avoid?", many(obj(field{"ability?", text("A boss ability to stay out of, by name")}, field{"stage?", text(`Or a stage, by part of its name; "intermission" for every intermission`)}, field{"lasts?", num("Seconds from when the ability starts; as long as it really lasts when left out")}), "What the plan doesn't press into, such as a stretch where the boss can't be hurt")},
				field{"room?", num("How many seconds must be free before such a stretch to still press. A whole use when left out")},
				field{"hold_for?", text("After the first use, hold every one until this boss ability finishes, such as the cast that brings the adds")})},
		{name: "quiet", doing: "Pricing the time you cast nothing", run: call(l.quiet),
			about: `What the player's time spent casting nothing costs in a part of the pull, beyond what better players lose at the same moment. Each quiet second is lined up with the same moment in better players' kills and costs what they deal there in their own average: where everybody stops, it costs next to nothing. It is the measure for "keep casting", and says nothing about whether the time could have been spent casting.
Returns {"enough", "pulls": [a, b], "percent_of_it_casting_nothing": [a, b], "extra_quiet_seconds_a_pull", "of_it_where_better_players_deal_damage", "unpriced_seconds_a_pull", "share_where_better_players_deal_damage", "costs_per_pull", "percent_of_damage"}. "unpriced" is quiet time too few of better players' kills line up with: say so, never leave it out. When "enough" is false there was too little to measure. When "share_where_better_players_deal_damage" is under 0.5, most of the player's extra quiet time falls where better players deal little too, which is what a mechanic or a job looks like: hand_in takes such a finding only as one that depends on the player's answer.`,
			in: obj(field{"pulls?", mine}, field{"stage?", text("Only this stage, by part of its name")}, field{"intermission?", yes("Only the intermissions")},
				field{"ability?", text("Only while this boss ability is cast, by name")}, field{"lasts?", num("Seconds from when the ability starts; as long as it really lasts when left out")},
				field{"from?", num("Seconds from the pull to start at, when no stage or ability is named")}, field{"to?", num("Seconds from the pull to stop at, when no stage or ability is named")})},
		{name: "compare", doing: "Checking whether a difference is real", run: call(l.compare),
			about: `Compares damage over one stretch between two groups of pulls, and says what would make that unfair. Use it to find out whether something matters at all, and for what it is worth when it isn't about when a cooldown is pressed. Choose a stretch long enough that both sides used the big cooldown equally often in it.
Returns {"enough", "a": {"pulls", "damage", "in_seconds_of_their_own_average", "uses"}, "b": {...}, "a_minus_b", "percent_of_b", "chance_it_is_luck", "a_minus_b_in_seconds_of_their_own_average", "that_is_percent_of_a_pull_of_b", "chance_that_is_luck", "just_before", "by_night", "left_out", "unfair_because": [...]}. The chances are in percent. Between two players, use the seconds of their own average: gear and group drop out of it. Damage alone only compares a player with themselves. Read "unfair_because" before you use any of it.`,
			in: obj(field{"a", many(obj(field{"id", text("Pull id")}, field{"at", num("The moment to count from in that pull, in seconds")}), "One group: the moment in each pull, such as when the adds came out")},
				field{"b", many(obj(field{"id", text("Pull id")}, field{"at", num("The moment to count from in that pull, in seconds")}), "The other group, with the same moment in its pulls")},
				field{"from", num("Start of the stretch, in seconds from that moment; may be below zero")}, field{"to", num("End of the stretch, in seconds from that moment")},
				field{"targets?", text(`"all", "bosses", "adds", or one target by name. All when left out`)},
				field{"spell?", text("The cooldown that both sides should have used equally often. The big one when left out")})},
		{name: "spell_text", doing: "Reading what spells do", run: call(l.spellText),
			about: `What the game says about spells, talents and boss abilities, with this difficulty's numbers. Give names as they are in the files, or ids.
Returns a list of {"id", "name", "text", "while_on_someone", "mentions"}. "mentions" are the ids of other spells the text names, which you can look up too.`,
			in: obj(field{"spells", many(text(""), "1 to 40 names or ids")})},
		{name: "builds", doing: "Looking at gear and talents", run: call(l.builds),
			about: `What the player wore and which talents they took, as each pull began. Use it before you put a difference in damage down to how they play.
Returns a list of {"id", "item_level", "stats", "talents": [names], "trinkets": [{"name", "item_level", "text"}]}. Within one night it hardly changes, so one pull a night is enough.`,
			in: obj(field{"pulls", pulls})},
		{name: "damage_by_spell", doing: "Breaking down the damage by spell", run: call(l.damageBySpell),
			about: `What each of the player's spells did. Use it to see whether one spell hits harder than another, at low health for one, and where a gap in damage sits.
Returns a list of {"id", "spells": [{"spell", "hits", "ticks", "crits", "total", "targets": {name: how often}}]}, biggest total first.`,
			in: obj(field{"pulls", pulls}, field{"from?", from}, field{"to?", to}, field{"target?", text("Only this target, by name")},
				field{"health_below?", num("Only hits on a target under this much health, in percent")}, field{"health_above?", num("Only hits on a target at or over this much health, in percent")})},
		{name: "hits_taken", doing: "Looking at what hit you", run: call(l.hitsTaken),
			about: `Everything that hit the player. It shows jobs the other files can't: who soaks, who carries something, who was pulled out of their spot. Use it before you call a late press or a pause a mistake.
Returns a list of {"id", "hits": [[first, last, ability, by, how many, total], ...]}. Hits of one ability less than 3 seconds apart are one row, so something that ticks all the time is one long row.`,
			in: obj(field{"pulls", pulls}, field{"from?", from}, field{"to?", to})},
		{name: "auras", doing: "Looking at shields and effects", run: call(l.auras),
			about: `What was on somebody and for how long: shields, immunities, roots, stuns, marks. It answers questions the casts can't, such as whether a spell did to an enemy what the player hoped for.
Returns a list of {"id", "auras": [[from, to, name, on whom, by whom], ...]}. Several enemies of one name are numbered.`,
			in: obj(field{"pulls", pulls}, field{"what", one("Whose effects to list", auraKinds...)}, field{"names?", many(text(""), "Only these effects, by name. All when left out")}, field{"from?", from}, field{"to?", to})},
		{name: "positions", doing: "Working out where everyone stood", run: call(l.positions),
			about: `Where the player and the bosses stood over time, in yards on the boss room's own grid. It shows a boss that moves, is teleported away or can't be reached, and a player who had to run.
Returns a list of {"id", "spots": [[t, who, x, y], ...]}, in order of time; the player is "the player". The player's place is known when they cast, a boss's when a tank hits it, so a gap means nobody did. Spells reach 40 yards. Nothing says which way is north, so describe a place by what is there: towards the boss, away from the group, the side where the adds come in.`,
			in: obj(field{"pulls", pulls}, field{"from", num("Seconds from the pull to start at")}, field{"to", num("Seconds from the pull to stop at, at most 240 later")}, field{"every?", num("Seconds between two places of one actor. 2 when left out")})},
		{name: "raid", doing: "Looking at what the raid did", run: call(l.raid),
			about: `What the raid did around the player: when they had Bloodlust (under any of its names), when raiders died, and who cast the spells you ask for. Raiders are named by class.
Returns a list of {"id", "bloodlust": [[start, end]], "raiders_died": [[t, who]], "casts": [[t, spell, by]]}.`,
			in: obj(field{"pulls", pulls}, field{"spells?", many(text(""), "Spells to look for, by name, from anyone in the raid")})},
		{name: "draw", direct: true, doing: "Drawing", run: call(l.draw),
			about: `Draws one picture for the player: the boss on top, and up to five rows under it that show when a spell was pressed, usually the big cooldown, on one clock. Our code reads the times from the logs. Use it for a point that a clock explains, such as a press that comes before the adds do. Keep it to the stretch that matters, and label rows the way the player would: "You, 11 October", "Better players", "Do this".
Returns the picture's id, to use in hand_in, and what the player sees in it. If that isn't what you meant, draw another one; only those you hand in are shown.`,
			in: obj(field{"title", text("What the picture shows, in a few words")}, field{"pull", text("The pull whose boss is drawn, by id")},
				field{"from", num("Where the clock starts, in seconds from the pull")}, field{"to", num("Where it ends")},
				field{"boss", many(obj(field{"name", text("What to call it in the picture")}, field{"what", text("The boss ability or the stage to show, by its name in the files, or part of a stage's name")},
					field{"lasts", num("How long to draw each, in seconds from when it starts, such as for how long its adds are out. 0 for as long as it really lasts")}, field{"kind", one("What it is for the player", bandKinds...)}), "What to show of the boss. Nearly every picture needs something here, since it is the reason for the timing")},
				field{"rows", many(obj(field{"label", text("Whose row it is")}, field{"pulls", many(text(""), "Pull ids: each use is drawn at the middle of these pulls. Empty when you give the times yourself")},
					field{"spell", text("Which spell. Empty for the big cooldown. Anything else is drawn as a thin mark for each cast, which shows gaps well when pulls has one id")}, field{"at", many(num(""), "The times themselves, in seconds, for what you propose. Empty when pulls has ids")},
					field{"late", many(whole(""), "Which uses to mark as the problem: 1 is the first use in the pull. Empty for none")}), "Up to five rows, yours last")},
				field{"note", text("One sentence under the picture that says what to see in it. No counts or amounts: the picture shows them, and nobody checks them here")})},
		{name: "hand_in", direct: true, doing: "Writing it up", run: call(l.handIn), in: l.form(),
			about: `Hands your answer to the player. It is the only thing they see, so everything belongs in it. Call it once, when you are done. If it is refused, it says why: correct that and call it again.`},
	}
}

// request is the tools as the API takes them, the code execution tool first.
// The direct ones are strict, so that what is handed in has the form's shape;
// the others can only be called from a script.
func request(kit []tool) []anthropic.BetaToolUnionParam {
	out := []anthropic.BetaToolUnionParam{{OfCodeExecutionTool20260521: &anthropic.BetaCodeExecutionTool20260521Param{}}}
	for _, t := range kit {
		p := &anthropic.BetaToolParam{Name: t.name, Description: anthropic.String(t.about), InputSchema: param.Override[anthropic.BetaToolInputSchemaParam](t.in)}
		if t.direct {
			p.Strict = anthropic.Bool(true)
		} else {
			p.AllowedCallers = []string{"code_execution_20260120"}
		}
		out = append(out, anthropic.BetaToolUnionParam{OfTool: p})
	}
	return out
}
