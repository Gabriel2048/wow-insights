// Package wowhead reads what the game says a spell or an item does, from
// Wowhead's tooltip service at nether.wowhead.com/tooltip: the service Wowhead
// offers other sites, and the one the fight page already loads in the browser.
//
// The coach must not rely on what a model remembers of the game. Bosses are new
// each season and spells change between patches, so a reason given to a player
// rests on the game's own text, read today.
//
// **It never opens a page of wowhead.com.** Wowhead's robots.txt forbids that to
// AI agents, and an app that fetches on a model's behalf is the same thing. The
// only host and path this package asks for are the tooltip service's, and it
// follows no redirect, so not even a moved resource can lead it elsewhere.
//
// The service is not ours and can change or go down. Every failure is an error
// the caller can go on without, within twenty seconds: a look carries on
// without the text and says so.
package wowhead

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// host is the tooltip service, and the only host this package asks.
	host = "nether.wowhead.com"
	// spacing is the least time between two requests. The service is made for
	// other sites' visitors, not for being read in bulk.
	spacing = 400 * time.Millisecond
	// deadline bounds one call, the wait for its turn included.
	deadline = 20 * time.Second
	// maxBody caps a response. A tooltip is one or two kilobytes.
	maxBody = 1 << 20
	// userAgent says who is calling, as the Warcraft Logs client does.
	userAgent = "wowinsight (+https://github.com/Gabriel2048/wow-insights)"
)

// Difficulty is the raid difficulty a spell's numbers are for. A boss ability
// deals different damage on heroic and Mythic, and the service gives the text
// for one of them.
type Difficulty int

// The difficulties the coach looks at. The zero value asks for none, and the
// service answers with its default.
const (
	Heroic Difficulty = 15
	Mythic Difficulty = 16
)

// Text is what the game says about one spell or item, as plain text.
type Text struct {
	ID   int
	Name string
	// Text is the tooltip, one line per line of it, the name left out. A
	// table's cells are lines of their own.
	Text string
	// Buff is what the effect says while it is on someone, and empty when the
	// tooltip has none: a potion's buff says what it does for how long, which
	// the tooltip of the potion does not always.
	Buff string
	// Mentions are the other spells the text links to, in order and each once:
	// a boss ability's text often names what it launches, and that is where
	// the damage is.
	Mentions []int
}

// The two things a caller can act on. Error() carries neither the service's
// words nor a URL; the detail is on *Error.
var (
	// ErrNotFound is a spell or item the service has no text for.
	ErrNotFound = errors.New("the tooltip service has no text for it")
	// ErrUnavailable is the service down, slow, or answering in a shape this
	// package does not read. The caller goes on without the text.
	ErrUnavailable = errors.New("the tooltip service could not be read")
)

// Error is a failed read, with what was asked and why it failed. errors.Is
// finds both its sentinel and its cause, so a caller can tell a deadline of its
// own from the service being slow.
type Error struct {
	Kind string // "spell" or "item"
	ID   int
	// Status is the HTTP status, or 0 when no response came.
	Status int
	// Err is ErrNotFound or ErrUnavailable.
	Err error
	// Cause is the transport's or the decoder's error, if any.
	Cause error
}

func (e *Error) Error() string { return fmt.Sprintf("%s %d: %v", e.Kind, e.ID, e.Err) }

// Unwrap gives both the sentinel and the cause to errors.Is and errors.As.
func (e *Error) Unwrap() []error {
	if e.Cause == nil {
		return []error{e.Err}
	}
	return []error{e.Err, e.Cause}
}

// Option configures a Client.
type Option func(*Client)

// WithTransport replaces the transport under the client: what tests hang
// recorded texts on, so they need no network. A nil transport is ignored.
func WithTransport(rt http.RoundTripper) Option {
	return func(c *Client) {
		if rt != nil {
			c.http.Transport = rt
		}
	}
}

// Client reads texts and keeps every one it read, or learned does not exist,
// for the life of the process. One is safe for concurrent use, and its
// requests go one at a time, at least 400 ms apart.
//
// The memory is not bounded and need not be: what a process can ask for is the
// spells and items of the game, a few kilobytes each.
type Client struct {
	http *http.Client

	mu    sync.Mutex
	known map[key]answer

	// turn is held by the one request on the wire. A channel rather than a
	// mutex, so a caller whose deadline passes while it waits gives up.
	turn chan struct{}
	// last is when the last request went out. Guarded by turn.
	last time.Time

	// deadline bounds one call, the wait for its turn included.
	deadline time.Duration
	// now and sleep are the clock, replaced in tests.
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

type key struct {
	kind  string
	id    int
	query string
}

// answer is a text, or the knowledge that there is none. A failure to reach
// the service is never kept: it may answer the next time.
type answer struct {
	text Text
	err  error
}

// New returns a Client for the tooltip service.
func New(opts ...Option) *Client {
	c := &Client{
		http: &http.Client{
			// Following a redirect could lead to a page of wowhead.com. A
			// redirect is an answer this package does not read.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		known:    map[key]answer{},
		turn:     make(chan struct{}, 1),
		deadline: deadline,
		now:      time.Now,
		sleep:    sleepCtx,
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Spell is what a spell says, with its numbers for the difficulty.
func (c *Client) Spell(ctx context.Context, id int, d Difficulty) (Text, error) {
	q := url.Values{"locale": {"0"}}
	if d != 0 {
		q.Set("dd", strconv.Itoa(int(d)))
	}
	return c.read(ctx, key{"spell", id, q.Encode()})
}

// Item is what an item says, with its numbers at the item level it was worn
// at: a trinket's effect grows with it. An item level of zero or less asks for
// the item's own.
func (c *Client) Item(ctx context.Context, id, itemLevel int) (Text, error) {
	q := url.Values{"locale": {"0"}}
	if itemLevel > 0 {
		q.Set("ilvl", strconv.Itoa(itemLevel))
	}
	return c.read(ctx, key{"item", id, q.Encode()})
}

func (c *Client) read(ctx context.Context, k key) (Text, error) {
	if a, ok := c.lookup(k); ok {
		return a.text, a.err
	}
	if k.id <= 0 {
		return Text{}, &Error{Kind: k.kind, ID: k.id, Err: ErrNotFound}
	}
	ctx, cancel := context.WithTimeout(ctx, c.deadline)
	defer cancel()

	select {
	case c.turn <- struct{}{}:
	case <-ctx.Done():
		return Text{}, &Error{Kind: k.kind, ID: k.id, Err: ErrUnavailable, Cause: ctx.Err()}
	}
	defer func() { <-c.turn }()
	// Somebody may have read it while this call waited for its turn.
	if a, ok := c.lookup(k); ok {
		return a.text, a.err
	}

	// Once more after a dropped connection or a busy server, which happened in
	// the proof of concept; never after an answer that will not change.
	var a answer
	for range 2 {
		var again bool
		a, again = c.fetch(ctx, k)
		if !again || ctx.Err() != nil {
			break
		}
	}
	if a.err == nil || errors.Is(a.err, ErrNotFound) {
		c.mu.Lock()
		c.known[k] = a
		c.mu.Unlock()
	}
	return a.text, a.err
}

func (c *Client) lookup(k key) (answer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.known[k]
	return a, ok
}

// fetch makes one request, after the spacing, and says whether another is
// worth making.
func (c *Client) fetch(ctx context.Context, k key) (a answer, again bool) {
	fail := func(status int, sentinel, cause error) answer {
		return answer{err: &Error{Kind: k.kind, ID: k.id, Status: status, Err: sentinel, Cause: cause}}
	}
	if wait := c.last.Add(spacing).Sub(c.now()); wait > 0 {
		if err := c.sleep(ctx, wait); err != nil {
			return fail(0, ErrUnavailable, err), false
		}
	}
	c.last = c.now()

	u := url.URL{Scheme: "https", Host: host, Path: "/tooltip/" + k.kind + "/" + strconv.Itoa(k.id), RawQuery: k.query}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fail(0, ErrUnavailable, err), false
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return fail(0, ErrUnavailable, err), true
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	switch {
	case err != nil:
		return fail(res.StatusCode, ErrUnavailable, err), true
	case res.StatusCode == http.StatusNotFound:
		return fail(res.StatusCode, ErrNotFound, nil), false
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500:
		return fail(res.StatusCode, ErrUnavailable, nil), true
	case res.StatusCode != http.StatusOK:
		return fail(res.StatusCode, ErrUnavailable, nil), false
	case len(body) > maxBody:
		return fail(res.StatusCode, ErrUnavailable, errors.New("response too large")), false
	}

	var raw struct {
		Name    string `json:"name"`
		Tooltip string `json:"tooltip"`
		Buff    string `json:"buff"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return fail(res.StatusCode, ErrUnavailable, err), false
	}
	if raw.Name == "" || raw.Tooltip == "" {
		return fail(res.StatusCode, ErrNotFound, nil), false
	}
	return answer{text: Text{
		ID:       k.id,
		Name:     raw.Name,
		Text:     plain(raw.Tooltip, raw.Name),
		Buff:     plain(raw.Buff, raw.Name),
		Mentions: mentions(raw.Tooltip+raw.Buff, k.id),
	}}, false
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var (
	comments  = regexp.MustCompile(`(?s)<!--.*?-->`)
	lineEnds  = regexp.MustCompile(`(?i)<br\s*/?>|</(td|th|tr|div|table|p|li)>`)
	tags      = regexp.MustCompile(`<[^>]*>`)
	blanks    = regexp.MustCompile(`\s+`)
	remaining = regexp.MustCompile(`^\d+ (seconds?|minutes?|sec|min) remaining$`)
	spellLink = regexp.MustCompile(`/spell=(\d+)`)
)

// plain turns a tooltip's HTML into its lines of text. The service hides
// markers in comments (<!--ilvl-->272): they go first, and the number they
// mark stays. The name heads every tooltip and is on Text already; a buff's
// countdown is the moment the tooltip was drawn, not the game's text.
func plain(markup, name string) string {
	s := lineEnds.ReplaceAllString(comments.ReplaceAllString(markup, ""), "\n")
	var lines []string
	for l := range strings.SplitSeq(tags.ReplaceAllString(s, ""), "\n") {
		l = strings.TrimSpace(blanks.ReplaceAllString(html.UnescapeString(l), " "))
		if l == "" || l == name || remaining.MatchString(l) {
			continue
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}

// mentions are the spells a text links to, its own id aside.
func mentions(markup string, own int) []int {
	var ids []int
	for _, m := range spellLink.FindAllStringSubmatch(markup, -1) {
		id, err := strconv.Atoi(m[1])
		if err != nil || id == own || slices.Contains(ids, id) {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}
