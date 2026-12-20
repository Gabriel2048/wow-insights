package analyst

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"wowinsight/internal/fixture"
	"wowinsight/internal/warcraftlogs"
)

// claude is a stand-in for the Anthropic API that plays scripted answers, one
// a request, as the real one streams them. It keeps every body it was sent,
// so that a test can search what went out: the one way to check that no name
// ever did.
type claude struct {
	t  *testing.T
	mu sync.Mutex
	// turns are its answers, in order.
	turns []turn
	// sent is every body it received, files included; requests are the
	// message requests alone, decoded.
	sent     [][]byte
	requests []map[string]any
	files    int
}

// turn is one answer: a message, a failure, or a stream that breaks.
type turn struct {
	status int
	body   string
	broken bool
	msg    *reply
}

// reply is a message the fake answers with.
type reply struct {
	blocks []map[string]any
	stop   string
}

func (c *claude) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		body = b
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, body)
	if strings.HasSuffix(r.URL.Path, "/files") {
		c.files++
		return respond(r, http.StatusOK, "application/json", fmt.Sprintf(`{"id":"file_%d","type":"file","filename":"f","mime_type":"application/json","size_bytes":%d,"created_at":"2026-12-20T00:00:00Z","downloadable":false}`, c.files, len(body))), nil
	}
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		c.t.Errorf("a request that is not JSON: %v", err)
	}
	c.requests = append(c.requests, req)
	if len(c.turns) == 0 {
		c.t.Errorf("request %d has no scripted answer", len(c.requests))
		return respond(r, http.StatusBadRequest, "application/json", `{"type":"error","error":{"type":"invalid_request_error","message":"no more answers"}}`), nil
	}
	next := c.turns[0]
	c.turns = c.turns[1:]
	switch {
	case next.status != 0:
		return respond(r, next.status, "application/json", next.body), nil
	case next.broken:
		res := respond(r, http.StatusOK, "text/event-stream", "")
		res.Body = io.NopCloser(io.MultiReader(strings.NewReader(event("message_start", map[string]any{"type": "message_start", "message": message(len(c.requests), nil, "")})), brokenReader{}))
		return res, nil
	}
	return respond(r, http.StatusOK, "text/event-stream", stream(len(c.requests), next.msg)), nil
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func respond(r *http.Request, status int, kind, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Status: http.StatusText(status),
		Header:  http.Header{"Content-Type": []string{kind}},
		Body:    io.NopCloser(strings.NewReader(body)),
		Request: r,
	}
}

func message(n int, content []map[string]any, stop string) map[string]any {
	m := map[string]any{
		"id": fmt.Sprintf("msg_%d", n), "type": "message", "role": "assistant", "model": model,
		"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 1000, "output_tokens": 100, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0},
	}
	if content != nil {
		m["content"] = content
	}
	if stop != "" {
		m["stop_reason"] = stop
	}
	return m
}

func event(name string, v any) string {
	b, _ := json.Marshal(v)
	return "event: " + name + "\ndata: " + string(b) + "\n\n"
}

// stream is a message as server-sent events: each block whole at its start,
// as Accumulate reads it.
func stream(n int, r *reply) string {
	var b strings.Builder
	b.WriteString(event("message_start", map[string]any{"type": "message_start", "message": message(n, nil, "")}))
	for i, block := range r.blocks {
		b.WriteString(event("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": block}))
		b.WriteString(event("content_block_stop", map[string]any{"type": "content_block_stop", "index": i}))
	}
	b.WriteString(event("message_delta", map[string]any{"type": "message_delta",
		"delta": map[string]any{"stop_reason": r.stop, "stop_sequence": nil, "container": map[string]any{"id": "container_1", "expires_at": "2026-12-21T00:00:00Z"}},
		"usage": map[string]any{"output_tokens": 100}}))
	b.WriteString(event("message_stop", map[string]any{"type": "message_stop"}))
	return b.String()
}

// The blocks a scripted answer is made of.

func thinks(s string) map[string]any {
	return map[string]any{"type": "thinking", "thinking": s, "signature": "sig"}
}

func says(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func script(id, code string) map[string]any {
	return map[string]any{"type": "server_tool_use", "id": id, "name": "code_execution", "input": map[string]any{"code": code}}
}

// fromScript is a call of one of our functions from the script id.
func fromScript(id, name, scriptID string, input any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input,
		"caller": map[string]any{"type": "code_execution_20260120", "tool_id": scriptID}}
}

// direct is a call the model makes itself.
func direct(id, name string, input any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input, "caller": map[string]any{"type": "direct"}}
}

func answers(stop string, blocks ...map[string]any) turn {
	return turn{msg: &reply{blocks: blocks, stop: stop}}
}

// recordedLogs is a Warcraft Logs client over the committed recording. The
// recording holds the kill of The Coiled Altar, heroic (fight 29), its night,
// better players' kills and every lookup of that pull.
func recordedLogs(t *testing.T) *warcraftlogs.Client {
	t.Helper()
	if _, err := os.Stat("../../testdata/masterdata.json"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("no recording in CI: %v", err)
		}
		t.Skipf("no recording: %v (record one with go run ./cmd/dev/record)", err)
	}
	replay, err := fixture.Open("../../testdata")
	if err != nil {
		t.Fatal(err)
	}
	return warcraftlogs.New("id", "secret", warcraftlogs.WithTransport(replay))
}

// recordedNight is the Night the recording answers: the recorded player's
// pulls of The Coiled Altar, heroic.
func recordedNight() Ask {
	return Ask{Kind: Night, Encounter: 3429, Difficulty: warcraftlogs.DifficultyHeroic, Class: "Mage", Spec: "Fire", Code: fixture.FakeCode, Actor: 5}
}

// coachOver is a coach over logs and the fake, with bounds small enough for a
// test and no waiting between tries.
func coachOver(t *testing.T, logs logs, fake *claude, opts ...Option) *Coach {
	t.Helper()
	// The SDK's own retries are off, so that each scripted answer is one
	// request of ours.
	noRetries := func(c *Coach) { c.retries = 0 }
	c := New("test-key-never-written", logs, nil, slog.New(slog.DiscardHandler), append([]Option{WithTransport(fake), noRetries}, opts...)...)
	c.backoff = time.Millisecond
	return c
}

// sentText is everything the fake received, as one string.
func (c *claude) sentText() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(bytes.Join(c.sent, []byte("\n")))
}

// resultText is a tool result's text.
func resultText(b map[string]any) string {
	switch c := b["content"].(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, x := range c {
			if m, ok := x.(map[string]any); ok {
				s, _ := m["text"].(string)
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "")
	}
	return ""
}
