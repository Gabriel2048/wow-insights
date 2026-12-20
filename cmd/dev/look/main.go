// Command look runs the coach for a boss from the terminal, without the page,
// several times if asked, and prints the answers under each other: what came
// first, and what it was worth. It is how a change to the coach's
// instructions is judged, and how the cases on #100 are run.
//
//	go run ./cmd/dev/look -plan -encounter 3455 -difficulty 5
//	go run ./cmd/dev/look -report <url or code> -player 12 -encounter 3455 -difficulty 5 -runs 3
//	go run ./cmd/dev/look -recorded testdata -report ExampleReport123 -player 5 -encounter 3429 -difficulty 4
//
// -plan is the plan before a first pull, from better players' kills alone.
// Without it, the look is at the player's own latest nights, found from the
// report they are in and their actor id there, as the page will find them.
// -recorded testdata reads Warcraft Logs from the committed recording instead of the
// network, and costs no points.
//
// It needs ANTHROPIC_API_KEY in .env, and the Warcraft Logs credentials unless
// -recorded. **It spends money**: about two dollars a look. COACH_DEBUG=1, in
// .env or in front of the command, writes each look down under DATA_DIR and
// says each step here.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"wowinsight/internal/analyst"
	"wowinsight/internal/config"
	"wowinsight/internal/fixture"
	"wowinsight/internal/warcraftlogs"
	"wowinsight/internal/wowhead"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr, logger); err != nil {
		logger.Error("exiting", "err", err)
		os.Exit(1)
	}
}

// ran is one look, for the table at the end.
type ran struct {
	first, worth string
	dollars      float64
	took         time.Duration
	ended        string
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, logger *slog.Logger) error {
	fs := flag.NewFlagSet("look", flag.ContinueOnError)
	fs.SetOutput(stderr)
	plan := fs.Bool("plan", false, "the plan before a first pull, from better players' kills alone")
	encounter := fs.Int("encounter", 0, "the boss, as Warcraft Logs numbers it")
	difficulty := fs.Int("difficulty", warcraftlogs.DifficultyMythic, "4 for heroic, 5 for Mythic")
	report := fs.String("report", "", "a report URL or code the player is in, for a look at their own nights")
	player := fs.Int("player", 0, "the player's actor id in that report")
	class := fs.String("class", "Mage", "the player's class, as Warcraft Logs spells it")
	spec := fs.String("spec", "Fire", "the player's spec, as Warcraft Logs spells it")
	runs := fs.Int("runs", 1, "how many times to run the same look")
	recorded := fs.String("recorded", "", "read Warcraft Logs from this recording, such as testdata, instead of the network")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	ask := analyst.Ask{Kind: analyst.Night, Encounter: *encounter, Difficulty: *difficulty, Class: *class, Spec: *spec, Actor: *player}
	if *plan {
		ask.Kind = analyst.Plan
	} else {
		code, err := warcraftlogs.ParseReportCode(*report)
		if err != nil || *player == 0 {
			return errors.New("a look at the player's nights needs -report and -player; -plan needs neither")
		}
		ask.Code = code
	}
	if *encounter == 0 || *runs < 1 {
		return errors.New("-encounter names the boss, and -runs is at least 1")
	}

	cfg, err := config.Load(".env")
	if err != nil {
		return err
	}
	var logs *warcraftlogs.Cache
	if *recorded != "" {
		replay, err := fixture.Open(*recorded)
		if err != nil {
			return err
		}
		logs = warcraftlogs.NewCache(warcraftlogs.New("recorded", "recorded", warcraftlogs.WithTransport(replay)))
	} else {
		if err := cfg.Validate(); err != nil {
			return err
		}
		logs = warcraftlogs.NewCache(warcraftlogs.New(cfg.ClientID, cfg.ClientSecret))
	}
	var opts []analyst.Option
	if cfg.CoachDebug {
		opts = append(opts, analyst.WithDebug(cfg.DataDir))
	}
	coach := analyst.New(cfg.AnthropicKey, logs, wowhead.New(), logger, opts...)

	var table []ran
	for i := range *runs {
		l := coach.NewLook(ask)
		err := l.Run(ctx)
		r := ran{dollars: l.Dollars, took: l.Took, ended: "handed in", first: "-", worth: "-"}
		fmt.Fprintf(stdout, "\n## Run %d of %d · %.1f minutes · $%.2f · %d requests, %d scripts, %d calls, %d refusals\n\n",
			i+1, *runs, l.Took.Minutes(), l.Dollars, l.Requests, l.Scripts, l.Calls, l.Refused)
		if l.Folder != "" {
			fmt.Fprintf(stdout, "Written down in %s\n\n", l.Folder)
		}
		if err != nil {
			r.ended = err.Error()
			fmt.Fprintf(stdout, "It ended without an answer: %v\n", err)
		}
		if a := l.Answer; a != nil {
			fmt.Fprintln(stdout, a.Markdown())
			switch {
			case len(a.Findings) > 0:
				r.first, r.worth = a.Findings[0].Title, a.Findings[0].WorthText()
			case len(a.Moments) > 0:
				r.first, r.worth = a.Moments[0].When+": "+a.Moments[0].Do, a.Moments[0].SeenIn
			}
		}
		table = append(table, r)
		if errors.Is(err, context.Canceled) || errors.Is(err, analyst.ErrNoKey) {
			break
		}
	}
	if len(table) > 1 {
		fmt.Fprintln(stdout, "\n## The runs side by side\n\n| Run | What came first | What it was worth | Cost | Minutes | How it ended |\n| --- | --- | --- | --- | --- | --- |")
		for i, r := range table {
			fmt.Fprintf(stdout, "| %d | %s | %s | $%.2f | %.1f | %s |\n", i+1, cell(r.first), cell(r.worth), r.dollars, r.took.Minutes(), cell(r.ended))
		}
	}
	return nil
}

func cell(s string) string { return strings.ReplaceAll(s, "|", "/") }
