package analyst

import (
	_ "embed"
	"strings"
)

// The instructions, as Markdown so that they can be changed without touching
// Go. A change to analyst.md or to a function's description is a change to
// what the coach is told: run the cases on #100 again with cmd/dev/look
// before the pull request.

//go:embed prompts/analyst.md
var analystText string

//go:embed prompts/ask-plan.md
var askPlan string

//go:embed prompts/ask-night.md
var askNight string

//go:embed prompts/readme.md
var readmeText string

// ask is the look's first message.
func (l *Look) ask() string {
	text := askNight
	if l.Ask.Kind == Plan {
		text = askPlan
	}
	return strings.TrimSpace(strings.NewReplacer(
		"{boss}", l.ws.bossName, "{difficulty}", difficultyName(l.Ask.Difficulty), "{spec}", specName(l.Ask),
	).Replace(text))
}
