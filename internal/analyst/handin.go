package analyst

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Answer is what the player sees: a plan before the first pull, or findings
// about their own pulls.
type Answer struct {
	Headline string `json:"headline"`

	// For a Night.
	Findings     []Finding `json:"findings,omitempty"`
	AlreadyRight []string  `json:"already_right,omitempty"`
	Question     string    `json:"question,omitempty"`

	// For a Plan.
	Moments  []Moment   `json:"moments,omitempty"`
	Together []Together `json:"together,omitempty"`
	More     []More     `json:"more,omitempty"`

	DontKnow []string `json:"dont_know"`
}

// Finding is one thing to change.
type Finding struct {
	Title    string `json:"title"`
	Change   string `json:"change"`
	When     string `json:"when"`
	Why      string `json:"why"`
	HowOften string `json:"how_often"`
	// Pattern is what the pattern says about the player: one of patterns.
	Pattern string `json:"kind"`
	// Misread is what they seem to believe, worded as a guess, and ShownBy
	// what in their pulls shows it. Empty unless Pattern is misreads.
	Misread string `json:"misread"`
	ShownBy string `json:"misread_shown_by"`
	// Worth is what it is worth over a whole pull, in percent of the
	// player's damage, and Measured where that number comes from: one of
	// measures.
	Worth     float64 `json:"worth_percent"`
	Measured  string  `json:"measured_with"`
	WorkedOut string  `json:"worked_out"`
	Sure      string  `json:"sure"`
	// DependsOnAnswer marks a finding the player's answer to Question
	// decides.
	DependsOnAnswer bool   `json:"depends_on_answer"`
	Picture         string `json:"picture"`
}

// Estimate reports whether the worth is the coach's own estimate rather than
// a number of our code's.
func (f Finding) Estimate() bool { return f.Measured == ownEstimate }

// Moment is one use of the big cooldown in a plan.
type Moment struct {
	When     string `json:"when"`
	Do       string `json:"do"`
	WatchFor string `json:"watch_for"`
	Why      string `json:"why"`
	WhyIs    string `json:"why_is"`
	SeenIn   string `json:"seen_in"`
	Picture  string `json:"picture"`
}

// Together is what goes with the big cooldown.
type Together struct {
	What   string `json:"what"`
	Do     string `json:"do"`
	Why    string `json:"why"`
	SeenIn string `json:"seen_in"`
}

// More is anything else that matters on the boss.
type More struct {
	Title  string `json:"title"`
	Text   string `json:"text"`
	SeenIn string `json:"seen_in"`
}

// What a pattern says about the player.
const (
	misreads = "misreads the fight"
	slips    = "knows it, but slips"
	stopped  = "stopped doing it right"
	cantTell = "can't tell"
)

var patterns = []string{misreads, slips, stopped, cantTell}

// Where a worth comes from: three functions of ours, the coach's own
// estimate, or nothing.
const (
	byReplay    = "replay"
	byCompare   = "compare"
	byQuiet     = "quiet"
	ownEstimate = "my own estimate"
	notMeasured = "not measured"
)

var measures = []string{byReplay, byCompare, byQuiet, ownEstimate, notMeasured}

// How sure a worth is.
const (
	shown     = "shown in your pulls"
	likely    = "likely"
	notProven = "not proven"
)

// form is what an answer looks like.
func (l *Look) form() json.RawMessage {
	picture := field{"picture", text("The id of the picture that shows it, from draw. Empty for none")}
	dont := field{"dont_know", many(text("One thing you looked into and could not settle"), "What you can't tell. Empty when there is nothing")}
	if l.Ask.Kind == Plan {
		return obj(field{"headline", text("The plan in one or two sentences")},
			field{"moments", many(obj(
				field{"when", text("When, as the player would recognize it, with the time")}, field{"do", text("What to press and what to hit")},
				field{"watch_for", text("What they see on screen at that moment")}, field{"why", text("The reason, or that you don't know it")},
				field{"why_is", one("Whether the kills or the game's own text show the reason", "shown", "not known")},
				field{"seen_in", text("In how many kills, such as 11 of 12")}, picture), "Every use of the big cooldown, in order")},
			field{"together", many(obj(field{"what", text("The spell, potion or item")}, field{"do", text("When to use it")}, field{"why", text("The reason, or that you don't know it")}, field{"seen_in", text("In how many kills or uses")}), "What goes with the big cooldown")},
			field{"more", many(obj(field{"title", text("In a few words")}, field{"text", text("What it is and what the player does with it")}, field{"seen_in", text("In how many kills")}), "Anything else that matters on this boss, most important first. Empty when there is nothing")},
			dont)
	}
	return obj(field{"headline", text("What matters most, in one or two sentences. When nothing is worth changing, say so")},
		field{"findings", many(obj(
			field{"title", text("What to change, in a few words")}, field{"change", text("What to do instead of what they do now")},
			field{"when", text("When, as the player would recognize it, with the time")}, field{"why", text("The reason, or that you don't know it")},
			field{"how_often", text("In how many of their pulls and on which nights, and how often better players do it")},
			field{"kind", one("What the pattern says about the player: they do it every time and go by something that isn't so; they get it right in some pulls, so they know it and slip; they used to do it right and stopped; or you can't tell", patterns...)},
			field{"misread", text("What they seem to believe that makes them play it this way, worded as your guess (\"you seem to...\"), then what is really so. Empty unless they misread the fight")},
			field{"misread_shown_by", text("What in their pulls shows that guess, such as what lines_up_with says their press follows. Empty unless they misread the fight")},
			field{"worth_percent", num("What it is worth over a whole pull, in percent of the player's damage, averaged over their pulls that got that far. 0 when it isn't proven")},
			field{"measured_with", one("Where worth_percent comes from: a number replay, compare or quiet gave, as it is; your own estimate, which the player is told is yours; or nothing", measures...)},
			field{"worked_out", text("How that was worked out, in a sentence or two that a player can follow")},
			field{"sure", one("Whether their own pulls show what it is worth", shown, likely, notProven)},
			field{"depends_on_answer", yes("True when the player's answer to your question decides whether this is a mistake at all")}, picture), "What to change, the most costly first. Empty when there is nothing")},
		field{"already_right", many(text("One thing they do right"), "What not to change")},
		field{"question", text("The one thing to ask the player, if their answer would change your advice. Empty otherwise")},
		dont)
}

// ours matches what only the model and we know: pull ids, file and function
// names, our field names and picture ids.
var ours = regexp.MustCompile(`\b(me|kill)-\d+\b|\b\w+\.(json|md)\b|\b(lost_at|died_at|boss_casts|not_casting|boss_health|earlier_patch|side_by_side|lines_up_with|hits_taken|damage_by_spell|spell_text|hand_in|worth_percent|measured_with|misread_shown_by|depends_on_answer|plan_adds_percent_of_damage)\b|\bpicture-\d+\b`)

var pullNumber = regexp.MustCompile(`(?i)\bpulls? #?(\d+)`)

var killNumber = regexp.MustCompile(`(?i)\bkill #?\d+`)

// guessWords are what makes a sentence a guess rather than a fact.
var guessWords = regexp.MustCompile(`(?i)\b(seem|seems|seemed|appear|appears|likely|probably|perhaps|maybe|might|may|guess|looks? like|as if|my read|I think|suggests?)\b`)

// foreign lists what in a text the player can't know: our names for things,
// and a pull number no night has, which is one of ours as well.
func (l *Look) foreign(text string) []string {
	var bad []string
	for _, m := range ours.FindAllString(text, 5) {
		bad = append(bad, fmt.Sprintf("The player doesn't know what %q is; say it in their words.", m))
	}
	if m := killNumber.FindString(text); m != "" {
		bad = append(bad, fmt.Sprintf("%q is our number; say \"the best kill\" or \"one better player\".", m))
	}
	most := 0
	for _, p := range l.ws.mine {
		most = max(most, p.n)
	}
	for _, m := range pullNumber.FindAllStringSubmatch(text, -1) {
		if n, _ := strconv.Atoi(m[1]); most > 0 && n > most {
			bad = append(bad, fmt.Sprintf("No night has a pull %d. Say which night, and which pull of that night, as \"night\" and \"pull\" in the files have it.", n))
		}
	}
	return bad
}

// fromUs reports whether a worth is one our functions gave in this look, as
// it was given or rounded to one decimal.
func (l *Look) fromUs(v float64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.ContainsFunc(l.worths, func(w float64) bool {
		return math.Abs(v-w) <= 0.051 || math.Abs(math.Abs(v)-math.Abs(w)) <= 0.051
	})
}

// fewestForAHabit is how few of the player's pulls can show a habit.
const fewestForAHabit = 2

// mostlyDealing is how much of the player's extra quiet time must fall where
// better players deal damage for quiet's worth to stand as a misplay. Below
// it, most of the time is where everybody deals little, which is what a
// mechanic or a job looks like: on Entombed Sentinels the pauses while both
// bosses take 99% less damage had 0.18 to 0.42, and every quiet finding that
// held up on four bosses had 0.65 or more.
const mostlyDealing = 0.5

// quietWhereEverybodyIs reports whether a worth quiet gave is mostly quiet
// time where better players deal little too.
func (l *Look) quietWhereEverybodyIs(v float64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, q := range l.quiets {
		if math.Abs(v-q.worth) <= 0.051 {
			return q.dealing < mostlyDealing
		}
	}
	return false
}

// handIn is the only way an answer reaches the player. It refuses one that is
// incomplete, that talks about our files, that says a number is ours when no
// function of ours gave it, or that calls a misreading without a reason, and
// says why, so that the model can correct it. What it says is otherwise the
// model's business.
func (l *Look) handIn(_ context.Context, in Answer) (any, error) {
	var bad []string
	need := func(where string, fields ...[2]string) {
		for _, f := range fields {
			if strings.TrimSpace(f[1]) == "" {
				bad = append(bad, where+" has no "+f[0]+".")
			}
		}
	}
	l.mu.Lock()
	drawn := make([]string, 0, len(l.Pictures))
	for _, p := range l.Pictures {
		drawn = append(drawn, p.ID)
	}
	l.mu.Unlock()
	picture := func(where, id string) {
		if id != "" && !slices.Contains(drawn, id) {
			bad = append(bad, fmt.Sprintf("%s names %q, which was not drawn.", where, id))
		}
	}
	need("The answer", [2]string{"headline", in.Headline})
	if l.Ask.Kind == Night {
		bad = append(bad, l.checkFindings(in, need, picture)...)
	} else {
		if len(in.Moments) == 0 {
			bad = append(bad, "The plan has no moments.")
		}
		for i, m := range in.Moments {
			w := fmt.Sprintf("Moment %d", i+1)
			need(w, [2]string{"when", m.When}, [2]string{"do", m.Do}, [2]string{"watch_for", m.WatchFor}, [2]string{"why", m.Why}, [2]string{"seen_in", m.SeenIn})
			picture(w, m.Picture)
		}
	}
	// The picture field is the one place an id belongs, and the field names
	// of the worth are ours to read, so they are left out of the search.
	seen := in
	seen.Findings, seen.Moments = nil, nil
	for _, f := range in.Findings {
		f.Picture, f.Measured, f.Sure, f.Pattern = "", "", "", ""
		seen.Findings = append(seen.Findings, f)
	}
	for _, m := range in.Moments {
		m.Picture = ""
		seen.Moments = append(seen.Moments, m)
	}
	words, _ := json.Marshal(seen)
	unkeyed := regexp.MustCompile(`"[a-z_]+":`).ReplaceAll(words, []byte(" "))
	bad = append(bad, l.foreign(string(unkeyed))...)
	if len(bad) > 0 {
		l.mu.Lock()
		l.Refused++
		l.mu.Unlock()
		l.journal.refused(bad)
		return nil, errors.New("Not handed in. " + strings.Join(bad, " "))
	}
	l.mu.Lock()
	l.Answer = &in
	l.mu.Unlock()
	return "Handed in. The player sees it now.", nil
}

// checkFindings holds a Night's findings to the rules of #121.
func (l *Look) checkFindings(in Answer, need func(string, ...[2]string), picture func(string, string)) []string {
	var bad []string
	ask := false
	for i, f := range in.Findings {
		w := fmt.Sprintf("Finding %d", i+1)
		need(w, [2]string{"title", f.Title}, [2]string{"change", f.Change}, [2]string{"when", f.When}, [2]string{"why", f.Why}, [2]string{"how_often", f.HowOften}, [2]string{"worked_out", f.WorkedOut})
		picture(w, f.Picture)
		ask = ask || f.DependsOnAnswer
		if f.Pattern == misreads {
			switch {
			case strings.TrimSpace(f.Misread) == "" || strings.TrimSpace(f.ShownBy) == "":
				bad = append(bad, w+" says they misread the fight, but not what they seem to believe and what in their pulls shows it.")
			case !guessWords.MatchString(f.Misread):
				bad = append(bad, w+" states what they misread as a fact. It is your guess: word it as one, such as \"you seem to...\".")
			}
		}
		if f.Pattern != cantTell && len(l.ws.mine) < fewestForAHabit {
			bad = append(bad, fmt.Sprintf("%s calls it a habit, but there is only one pull of theirs, which can't show one. Make its kind %q.", w, cantTell))
		}
		switch {
		case (f.Sure == notProven || f.Measured == notMeasured) && f.Worth != 0:
			bad = append(bad, w+" is not proven or not measured, but has a worth; make it 0.")
		case (f.Measured == byReplay || f.Measured == byCompare || f.Measured == byQuiet) && !l.fromUs(f.Worth):
			bad = append(bad, fmt.Sprintf("%s says %s gave %g%%, but no function of ours gave that in this look. Use its number as it gave it, or call the worth your own estimate.", w, f.Measured, f.Worth))
		case f.Measured == ownEstimate && f.Sure == shown:
			bad = append(bad, w+" rests on your own estimate, so it is likely at best, not shown.")
		case f.Measured == byQuiet && !f.DependsOnAnswer && l.quietWhereEverybodyIs(f.Worth):
			bad = append(bad, w+" is time casting nothing mostly where better players deal little too, which is what a mechanic or a job looks like. Ask the player before you call it a misplay: make it depend on their answer, and say the cost is small rather than a mistake.")
		}
		if i > 0 && f.Worth > in.Findings[i-1].Worth {
			bad = append(bad, w+" is worth more than the one before it; put the most costly first.")
		}
	}
	if len(in.Findings) == 0 && len(in.AlreadyRight) == 0 {
		bad = append(bad, "With no findings, already_right has to say what they do right.")
	}
	if ask && strings.TrimSpace(in.Question) == "" {
		bad = append(bad, "A finding depends on the player's answer, but there is no question.")
	}
	return bad
}

// Markdown is the answer as a player reads it, for the terminal and the
// debug log. The page draws its own (#123).
func (a *Answer) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**\n", a.Headline)
	if a.Question != "" {
		fmt.Fprintf(&b, "\n> %s\n", a.Question)
	}
	for i, f := range a.Findings {
		fmt.Fprintf(&b, "\n%d. **%s** — %s\n   - When: %s\n   - Why: %s\n   - How often: %s\n", i+1, f.Title, f.Change, f.When, f.Why, f.HowOften)
		if f.Misread != "" {
			fmt.Fprintf(&b, "   - What you seem to misread: %s (%s)\n", f.Misread, f.ShownBy)
		}
		fmt.Fprintf(&b, "   - Worth: %s. %s\n", f.WorthText(), f.WorkedOut)
		if f.DependsOnAnswer {
			b.WriteString("   - Depends on your answer to the question above.\n")
		}
		if f.Picture != "" {
			fmt.Fprintf(&b, "   - Picture: %s\n", f.Picture)
		}
	}
	for i, m := range a.Moments {
		fmt.Fprintf(&b, "\n%d. **%s** — %s\n   - Watch for: %s\n   - Why: %s (%s)\n   - Seen in: %s\n", i+1, m.When, m.Do, m.WatchFor, m.Why, m.WhyIs, m.SeenIn)
		if m.Picture != "" {
			fmt.Fprintf(&b, "   - Picture: %s\n", m.Picture)
		}
	}
	if len(a.Together) > 0 {
		b.WriteString("\n**With it**\n")
		for _, t := range a.Together {
			fmt.Fprintf(&b, "- %s: %s. %s (%s)\n", t.What, t.Do, t.Why, t.SeenIn)
		}
	}
	if len(a.More) > 0 {
		b.WriteString("\n**Also**\n")
		for _, m := range a.More {
			fmt.Fprintf(&b, "- %s: %s (%s)\n", m.Title, m.Text, m.SeenIn)
		}
	}
	if len(a.AlreadyRight) > 0 {
		b.WriteString("\n**Already right**\n")
		for _, s := range a.AlreadyRight {
			fmt.Fprintf(&b, "- %s\n", s)
		}
	}
	if len(a.DontKnow) > 0 {
		b.WriteString("\n**What I can't tell**\n")
		for _, s := range a.DontKnow {
			fmt.Fprintf(&b, "- %s\n", s)
		}
	}
	return b.String()
}

// WorthText is a finding's worth as the player reads it: a number from our
// code, the coach's own estimate marked as such, or not proven.
func (f Finding) WorthText() string {
	switch {
	case f.Measured == notMeasured || f.Worth == 0:
		return "not proven"
	case f.Estimate():
		return fmt.Sprintf("about %g%% of your damage, the coach's own estimate", f.Worth)
	}
	return fmt.Sprintf("%g%% of your damage (%s, from %s)", f.Worth, f.Sure, f.Measured)
}
