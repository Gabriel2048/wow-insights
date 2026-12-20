package analyst

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// Run does the look, and ends when an answer is handed in or the look gives
// up. It returns one of the sentinels in errors.go, or Warcraft Logs' own
// error when the pulls could not be read.
func (l *Look) Run(ctx context.Context) (err error) {
	c := l.c
	l.Began = c.now()
	if !c.hasKey {
		return ErrNoKey
	}
	_, most := l.limits()
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	if c.debug != "" {
		j, err := openJournal(c.debug, l.Ask, l.Began, c.log)
		if err != nil {
			c.log.Warn("coach: debug mode cannot write", "err", err)
		} else {
			l.journal, l.Folder = j, j.dir
			ctx = withJournal(ctx, j)
		}
	}
	defer func() {
		// The look's own bound ran out, wherever it was: that is the coach
		// giving up, not Warcraft Logs failing.
		if err != nil && !errors.Is(err, ErrGaveUp) && errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil {
			err = fmt.Errorf("%w: it ran out of time: %w", ErrGaveUp, err)
		}
		l.Took = c.now().Sub(l.Began)
		l.journal.end(l, err)
		l.journal.close()
		how := "handed in"
		if err != nil {
			how = err.Error()
		}
		c.log.Info("coach: a look ended", "encounter", l.Ask.Encounter, "difficulty", l.Ask.Difficulty,
			"minutes", fmt.Sprintf("%.1f", l.Took.Minutes()), "dollars", fmt.Sprintf("%.2f", l.Dollars),
			"requests", l.Requests, "ended", how)
	}()

	if err := l.read(ctx); err != nil {
		return err
	}
	texts, missing := l.abilityTexts(ctx)
	files, err := l.files(texts, missing)
	if err != nil {
		return err
	}
	kit := l.kit()
	l.system, l.tools = analystText, request(kit)
	l.journal.begin(l, kit, files)

	l.step("Handing Claude the pulls")
	blocks := []anthropic.BetaContentBlockParamUnion{anthropic.NewBetaTextBlock(l.ask())}
	for _, f := range files {
		id, err := l.upload(ctx, f)
		if err != nil {
			return err
		}
		blocks = append(blocks, anthropic.BetaContentBlockParamUnion{OfContainerUpload: &anthropic.BetaContainerUploadBlockParam{FileID: id}})
	}
	l.messages = append(l.messages, anthropic.NewBetaUserMessage(blocks...))
	return l.work(ctx, kit)
}

// upload puts a file where the workspace can read it, once it has been
// checked for names. It expires by itself after a day: a look needs it for
// half an hour at most, and nothing of the player's should linger there.
func (l *Look) upload(ctx context.Context, f file) (string, error) {
	if l.ws.roster.holds(f.body) {
		return "", fmt.Errorf("%w: in %s", ErrWouldLeak, f.name)
	}
	kind := "application/json"
	if strings.HasSuffix(f.name, ".md") {
		kind = "text/markdown"
	}
	up, err := l.c.api.Beta.Files.Upload(ctx, anthropic.BetaFileUploadParams{File: anthropic.File(strings.NewReader(string(f.body)), f.name, kind), ExpiresInSeconds: anthropic.Int(fileLife)})
	if err != nil {
		return "", wireError(err)
	}
	return up.ID, nil
}

// work goes back and forth until the answer is handed in.
func (l *Look) work(ctx context.Context, kit []tool) error {
	most, _ := l.limits()
	nudges := 0
	for l.Requests < most {
		m, err := l.send(ctx)
		if err != nil {
			return err
		}
		l.messages = append(l.messages, m.ToParam())
		if m.Container.ID != "" {
			l.container = m.Container.ID
		}
		switch m.StopReason {
		case anthropic.BetaStopReasonPauseTurn:
			// A long script ran out of its turn; the same request goes on.
			continue
		case anthropic.BetaStopReasonToolUse:
			results, handed := l.answer(ctx, kit, m)
			if handed {
				l.pending = results
				return nil
			}
			l.messages = append(l.messages, anthropic.NewBetaUserMessage(results...))
		case anthropic.BetaStopReasonRefusal:
			return fmt.Errorf("%w (%s)", ErrDeclined, m.StopDetails.Category)
		case anthropic.BetaStopReasonEndTurn, anthropic.BetaStopReasonMaxTokens:
			if nudges++; nudges > maxNudges {
				return fmt.Errorf("%w: it stopped without handing in, %d times", ErrGaveUp, maxNudges+1)
			}
			next := "The player can't see that. Finish what you still want to check, then call hand_in."
			if m.StopReason == anthropic.BetaStopReasonMaxTokens {
				next = "You were cut off. Go on from where you were, and keep what you still write short; then call hand_in."
			}
			l.journal.said(next)
			l.messages = append(l.messages, anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(next)))
		default:
			return fmt.Errorf("%w: it stopped with %q", ErrGaveUp, m.StopReason)
		}
	}
	return fmt.Errorf("%w: it used all %d requests a look may take", ErrGaveUp, most)
}

// windingDown reports whether the look is near either of its bounds, when
// the model is told to hand in what it has.
func (l *Look) windingDown() bool {
	most, long := l.limits()
	return l.Requests >= most-min(windDownRequests, most/4) || l.c.now().Sub(l.Began) >= long-min(windDownTime, long/4)
}

// windDownNote is what every answer says once the look is winding down.
const windDownNote = "This look is nearly out of time and requests. Hand in what you have now, and put what you could not check under what you can't tell."

// answer runs every function the message asks for, and reports whether an
// answer was handed in.
func (l *Look) answer(ctx context.Context, kit []tool, m anthropic.BetaMessage) ([]anthropic.BetaContentBlockParamUnion, bool) {
	type asked struct {
		id, name string
		in       json.RawMessage
		fromCode bool
	}
	var calls []asked
	for _, b := range m.Content {
		if b.Type == "tool_use" {
			calls = append(calls, asked{b.ID, b.Name, b.Input, b.Caller.Type != "" && b.Caller.Type != "direct"})
		}
	}
	late := l.windingDown()
	results := make([]anthropic.BetaContentBlockParamUnion, len(calls))
	handed := false
	var wg sync.WaitGroup
	for i, call := range calls {
		k := -1
		for n, t := range kit {
			if t.name == call.name {
				k = n
			}
		}
		if k < 0 {
			results[i] = anthropic.NewBetaToolResultBlock(call.id, "Error: there is no function "+call.name, true)
			continue
		}
		t := kit[k]
		l.step(t.doing)
		run := func() (string, bool) {
			began := time.Now()
			ctx, cancel := context.WithTimeout(ctx, callTimeout)
			defer cancel()
			v, err := t.run(ctx, call.in)
			var out string
			if err == nil {
				if s, ok := v.(string); ok {
					out = s
				} else {
					b, e := json.Marshal(v)
					out, err = string(b), e
				}
			}
			if err == nil && l.ws.roster.holds([]byte(out)) {
				err = fmt.Errorf("%w: in what %s answered", ErrWouldLeak, t.name)
			}
			if err != nil {
				out = "Error: " + err.Error()
			}
			l.journal.called(t.name, call.in, out, err != nil, time.Since(began))
			return out, err != nil
		}
		if t.direct {
			out, failed := run()
			if late && t.name != "hand_in" {
				out += "\n" + windDownNote
			}
			handed = handed || (t.name == "hand_in" && !failed)
			results[i] = anthropic.NewBetaToolResultBlock(call.id, out, failed)
			continue
		}
		l.mu.Lock()
		l.Calls++
		l.mu.Unlock()
		wg.Go(func() {
			out, _ := run()
			if late {
				out += "\n" + windDownNote
			}
			// A function called from a script answers its script, which reads
			// an error as text: is_error would end the script instead.
			results[i] = anthropic.NewBetaToolResultBlock(call.id, out, false)
		})
	}
	wg.Wait()
	return results, handed
}

// params is the next request.
func (l *Look) params() anthropic.BetaMessageNewParams {
	p := anthropic.BetaMessageNewParams{
		Model:     model,
		MaxTokens: maxTokens,
		System:    []anthropic.BetaTextBlockParam{{Text: l.system}},
		// Adaptive thinking with summaries: the full text is not given out,
		// and the summary is what the page and the debug log show.
		Thinking:     anthropic.BetaThinkingConfigParamUnion{OfAdaptive: &anthropic.BetaThinkingConfigAdaptiveParam{Display: anthropic.BetaThinkingConfigAdaptiveDisplaySummarized}},
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: effort, TaskBudget: anthropic.BetaTokenTaskBudgetParam{Total: taskBudget}},
		// Everything before the last message is read again cheaply.
		CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
		Betas:        []anthropic.AnthropicBeta{anthropic.AnthropicBetaTaskBudgets2026_03_13},
		Tools:        l.tools,
		Messages:     l.messages,
	}
	if l.container != "" {
		p.Container = anthropic.BetaMessageNewParamsContainerUnion{OfString: anthropic.String(l.container)}
	}
	return p
}

// send asks for the next part of the conversation, and tries again when the
// connection breaks.
func (l *Look) send(ctx context.Context) (anthropic.BetaMessage, error) {
	p := l.params()
	body, err := json.Marshal(p)
	if err != nil {
		return anthropic.BetaMessage{}, fmt.Errorf("%w: the request could not be written: %w", ErrGaveUp, err)
	}
	if l.ws.roster.holds(body) {
		return anthropic.BetaMessage{}, fmt.Errorf("%w: in a request", ErrWouldLeak)
	}
	for try := 1; ; try++ {
		l.Requests++
		m, err := l.stream(ctx, p)
		if err == nil {
			return m, nil
		}
		if !retryable(err) || try == streamTries || ctx.Err() != nil {
			if ctx.Err() != nil {
				return m, fmt.Errorf("%w: it ran out of time: %w", ErrGaveUp, ctx.Err())
			}
			return m, wireError(err)
		}
		l.step("The connection broke, trying again")
		wait := time.Duration(1+2*(try-1)) * l.c.backoff
		select {
		case <-ctx.Done():
			return m, fmt.Errorf("%w: it ran out of time: %w", ErrGaveUp, ctx.Err())
		case <-time.After(wait):
		}
	}
}

// stream makes one request and reads its answer as it comes, saying what the
// model is doing as each part of it ends.
func (l *Look) stream(ctx context.Context, p anthropic.BetaMessageNewParams) (anthropic.BetaMessage, error) {
	began := time.Now()
	s := l.c.api.Beta.Messages.NewStreaming(ctx, p)
	defer func() { _ = s.Close() }()
	var m anthropic.BetaMessage
	for s.Next() {
		e := s.Current()
		if err := m.Accumulate(e); err != nil {
			return m, err
		}
		if e.Type != "content_block_stop" || int(e.Index) >= len(m.Content) {
			continue
		}
		switch b := m.Content[e.Index]; b.Type {
		case "thinking":
			if t := firstLine(b.Thinking); t != "" {
				l.step(t)
			}
		case "server_tool_use":
			l.mu.Lock()
			l.Scripts++
			l.mu.Unlock()
			l.step("Running a script of its own")
		}
	}
	if err := s.Err(); err != nil {
		return m, err
	}
	if m.StopReason == "" {
		return m, errors.New("the answer ended before it was whole")
	}
	cost := price(m.Usage)
	l.mu.Lock()
	l.Dollars += cost
	n := l.Requests
	l.mu.Unlock()
	l.journal.response(n, m, time.Since(began), cost)
	return m, nil
}

// firstLine is the first line of a thinking summary, for the page.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	s = strings.Trim(s, "*# ")
	if len(s) > 220 {
		if i := strings.LastIndex(s[:220], " "); i > 0 {
			s = s[:i] + " …"
		}
	}
	return s
}

// price is what a response cost, in dollars, at Opus 5.5's price for a
// million tokens: 4 in, 5 to keep for five minutes or 8 for an hour, 0.20 to
// read again, and 20 out.
func price(u anthropic.BetaUsage) float64 {
	hour := float64(u.CacheCreation.Ephemeral1hInputTokens)
	short := float64(u.CacheCreationInputTokens) - hour
	return (4*float64(u.InputTokens) + 5*short + 8*hour + .2*float64(u.CacheReadInputTokens) + 20*float64(u.OutputTokens)) / 1e6
}
