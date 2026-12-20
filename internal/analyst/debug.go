package analyst

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// Debug mode writes each look down as it happens, for the owner and their
// coding agent to see how the coach reacts to a change in its instructions:
//
//   - log.md, readable from top to bottom and followed live with tail -f: the
//     instructions and functions as sent, the files, every request with what
//     it cost, what Claude thinks (a summary: the API gives no more), every
//     script and what it printed, every call of our functions with its input
//     and answer, what hand_in refused and why, and the answer.
//   - wire.jsonl, every request and response in full, for when log.md cut
//     something short.
//   - one line a step on the logger, which cmd/dev/look prints as text.
//
// The key is never written: it travels in a header, and neither file holds a
// header. Without debug mode a look leaves one line: the boss, the minutes,
// the cost, and how it ended.

// journal is one look's debug writing. A nil journal writes nothing, so the
// look calls it without asking whether debug mode is on.
type journal struct {
	log  *slog.Logger
	dir  string
	mu   sync.Mutex
	md   *os.File
	wire *os.File
}

// logCut is how much of a function's answer log.md shows before it points to
// wire.jsonl.
const logCut = 3000

// openJournal makes the look's folder, readable only by its owner.
func openJournal(root string, a Ask, at time.Time, log *slog.Logger) (*journal, error) {
	dir := filepath.Join(root, "looks", fmt.Sprintf("%d-%d", a.Encounter, a.Difficulty), at.Format("2006-01-02-150405"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("debug folder: %w", err)
	}
	md, err := os.OpenFile(filepath.Join(dir, "log.md"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("debug log: %w", err)
	}
	wire, err := os.OpenFile(filepath.Join(dir, "wire.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = md.Close()
		return nil, fmt.Errorf("debug wire: %w", err)
	}
	return &journal{log: log, dir: dir, md: md, wire: wire}, nil
}

func (j *journal) close() {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	_ = j.md.Close()
	_ = j.wire.Close()
}

// write appends to log.md. A failure to write the debug log never fails the
// look.
func (j *journal) write(format string, a ...any) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	_, _ = fmt.Fprintf(j.md, format, a...)
}

func (j *journal) step(what string) {
	if j == nil {
		return
	}
	j.log.Info("coach: " + what)
}

// begin writes what the look was sent before anything else.
func (j *journal) begin(l *Look, kit []tool, files []file) {
	if j == nil {
		return
	}
	kind := "your pulls"
	if l.Ask.Kind == Plan {
		kind = "the plan before the first pull"
	}
	j.write("# %s, %s: %s\n\n%s · %s, effort %s\n\n## What it was sent before anything else\n\n",
		l.ws.bossName, difficultyName(l.Ask.Difficulty), kind, l.Began.Format("2006-01-02 15:04"), model, effort)
	j.write("<details><summary>The instructions (%d characters)</summary>\n\n%s\n</details>\n\n", len(l.system), l.system)
	j.write("<details><summary>The functions (%d)</summary>\n\n", len(kit))
	for _, t := range kit {
		j.write("### `%s`\n\n%s\n\n```json\n%s\n```\n\n", t.name, t.about, t.in)
	}
	j.write("</details>\n\n## The files\n\n")
	for _, f := range files {
		if strings.HasSuffix(f.name, ".md") {
			j.write("<details><summary>%s</summary>\n\n%s\n</details>\n\n", f.name, f.body)
			continue
		}
		j.write("- `%s`, %s\n", f.name, size(len(f.body)))
	}
	j.write("\n## Sent\n\n> %s\n\n", strings.ReplaceAll(l.ask(), "\n", "\n> "))
}

// response writes one request: what it cost and everything in it.
func (j *journal) response(n int, m anthropic.BetaMessage, took time.Duration, dollars float64) {
	if j == nil {
		return
	}
	u := m.Usage
	j.write("## Request %d · %s · %s tokens written, %s read again, %s new · $%.3f\n\n",
		n, took.Round(time.Second), count(u.OutputTokens), count(u.CacheReadInputTokens), count(u.InputTokens+u.CacheCreationInputTokens), dollars)
	for _, b := range m.Content {
		switch b.Type {
		case "thinking":
			if s := strings.TrimSpace(b.Thinking); s != "" {
				j.write("**It thinks:** %s\n\n", s)
			}
		case "text":
			if s := strings.TrimSpace(b.Text); s != "" {
				j.write("**It says:** %s\n\n", s)
			}
		case "server_tool_use":
			var in struct {
				Code    string `json:"code"`
				Command string `json:"command"`
			}
			_ = json.Unmarshal(b.Input, &in)
			j.write("**Its script:**\n\n```python\n%s\n```\n\n", strings.TrimSpace(in.Code+in.Command))
		case "tool_use":
			j.write("**It calls `%s`** %s\n\n", b.Name, clip(string(b.Input), logCut))
		default:
			if strings.HasSuffix(b.Type, "_tool_result") {
				var out struct {
					Content struct {
						Stdout    string `json:"stdout"`
						Stderr    string `json:"stderr"`
						ErrorCode string `json:"error_code"`
					} `json:"content"`
				}
				_ = json.Unmarshal([]byte(b.RawJSON()), &out)
				c := out.Content
				j.write("**The script printed** (%s):\n\n```\n%s\n```\n\n", size(len(c.Stdout)), clip(c.Stdout, logCut))
				if c.Stderr != "" || c.ErrorCode != "" {
					j.write("**And on stderr:**\n\n```\n%s\n```\n\n", clip(strings.TrimSpace(c.Stderr+" "+c.ErrorCode), logCut))
				}
			}
		}
	}
	if m.StopReason != anthropic.BetaStopReasonToolUse {
		j.write("*It stopped: %s.*\n\n", m.StopReason)
	}
}

// called writes one call of a function of ours and its answer.
func (j *journal) called(name string, in json.RawMessage, out string, failed bool, took time.Duration) {
	if j == nil {
		return
	}
	verb := "answered"
	if failed {
		verb = "refused"
	}
	j.write("**`%s` %s** in %s, to %s\n\n%s: `%s`\n\n", name, verb, took.Round(10*time.Millisecond), clip(string(in), 600), size(len(out)), clip(out, logCut))
}

func (j *journal) refused(why []string) {
	if j == nil {
		return
	}
	j.write("**hand_in refused it:**\n\n")
	for _, w := range why {
		j.write("- %s\n", w)
	}
	j.write("\n")
}

func (j *journal) said(what string) {
	j.write("## Sent\n\n> %s\n\n", strings.ReplaceAll(what, "\n", "\n> "))
}

// end writes how the look ended, and the answer.
func (j *journal) end(l *Look, err error) {
	if j == nil {
		return
	}
	how := "handed in"
	if err != nil {
		how = "ended without an answer: " + err.Error()
	}
	j.write("## The end\n\n%s, after %s, %d requests, %d scripts, %d function calls from them, %d refusals of hand_in · $%.2f\n\n",
		how, l.Took.Round(time.Second), l.Requests, l.Scripts, l.Calls, l.Refused, l.Dollars)
	if l.Answer != nil {
		j.write("%s\n", l.Answer.Markdown())
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("\n… %d more characters, all of them in wire.jsonl", len(s)-n)
}

func size(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f KB", float64(n)/1024)
}

func count(n int64) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	return fmt.Sprintf("%dk", (n+500)/1000)
}

// --- wire.jsonl ---

type journalKey struct{}

// withJournal puts the look's journal on its context, where the transport
// finds it.
func withJournal(ctx context.Context, j *journal) context.Context {
	if j == nil {
		return ctx
	}
	return context.WithValue(ctx, journalKey{}, j)
}

// journaled writes every request and response of a look in debug mode to its
// wire.jsonl, and passes everything else through untouched. Headers are never
// written, so the key is not either.
type journaled struct{ next http.RoundTripper }

type wireLine struct {
	At       time.Time       `json:"at"`
	Method   string          `json:"method"`
	Path     string          `json:"path"`
	Request  json.RawMessage `json:"request,omitempty"`
	Sent     string          `json:"sent,omitempty"`
	Status   int             `json:"status,omitempty"`
	Response string          `json:"response,omitempty"`
	Error    string          `json:"error,omitempty"`
}

func (t journaled) RoundTrip(r *http.Request) (*http.Response, error) {
	j, _ := r.Context().Value(journalKey{}).(*journal)
	if j == nil {
		return t.next.RoundTrip(r)
	}
	line := wireLine{At: time.Now(), Method: r.Method, Path: r.URL.Path}
	if r.Body != nil && r.GetBody != nil {
		if body, err := r.GetBody(); err == nil {
			b, _ := io.ReadAll(body)
			_ = body.Close()
			if json.Valid(b) {
				line.Request = b
			} else {
				line.Sent = string(b)
			}
		}
	}
	res, err := t.next.RoundTrip(r)
	if err != nil {
		line.Error = err.Error()
		j.wireLine(line)
		return res, err
	}
	line.Status = res.StatusCode
	res.Body = &teeBody{ReadCloser: res.Body, done: func(b []byte) { line.Response = string(b); j.wireLine(line) }}
	return res, nil
}

func (j *journal) wireLine(l wireLine) {
	b, err := json.Marshal(l)
	if err != nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	_, _ = j.wire.Write(append(b, '\n'))
}

// teeBody keeps what is read through it, and hands it over once, when the
// body is closed.
type teeBody struct {
	io.ReadCloser
	buf  bytes.Buffer
	once sync.Once
	done func([]byte)
}

func (t *teeBody) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	t.buf.Write(p[:n])
	return n, err
}

func (t *teeBody) Close() error {
	t.once.Do(func() { t.done(t.buf.Bytes()) })
	return t.ReadCloser.Close()
}
