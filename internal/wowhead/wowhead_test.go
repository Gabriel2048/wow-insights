package wowhead

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorded answers from testdata/, which holds real answers of the tooltip
// service, saved by hand on 2026-12-20 with curl and not edited. A file is
// named kind-id-param, the param being the difficulty or the item level. It
// fails any test that asks for anything but the tooltip service.
type recorded struct {
	t    *testing.T
	mu   sync.Mutex
	asks []*http.Request
	// at is the client's clock when each request arrived.
	at  []time.Time
	now func() time.Time
}

func (r *recorded) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.asks = append(r.asks, req)
	if r.now != nil {
		r.at = append(r.at, r.now())
	}
	r.mu.Unlock()
	if req.URL.Scheme != "https" || req.URL.Host != "nether.wowhead.com" || !strings.HasPrefix(req.URL.Path, "/tooltip/") {
		r.t.Errorf("asked for %s, which is not the tooltip service", req.URL)
	}
	parts := strings.Split(strings.TrimPrefix(req.URL.Path, "/tooltip/"), "/")
	param := cmp.Or(req.URL.Query().Get("dd"), req.URL.Query().Get("ilvl"), "0")
	body, err := os.ReadFile(fmt.Sprintf("testdata/%s-%s-%s.json", parts[0], parts[1], param))
	if err != nil {
		r.t.Errorf("%s is not recorded", req.URL)
		return reply(http.StatusNotFound, `{"error":"not recorded"}`), nil
	}
	status := http.StatusOK
	if strings.Contains(string(body), `"error"`) {
		status = http.StatusNotFound
	}
	return reply(status, string(body)), nil
}

func (r *recorded) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.asks)
}

func reply(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// fakeClock moves only when the client sleeps, so spacing is tested without
// waiting for it.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeClock) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeClock) sleep(_ context.Context, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
	return nil
}

// recordedClient is a client over the recording, on a clock of its own.
func recordedClient(t *testing.T) (*Client, *recorded) {
	t.Helper()
	clock := &fakeClock{t: time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)}
	wire := &recorded{t: t, now: clock.now}
	c := New(WithTransport(wire))
	c.now, c.sleep = clock.now, clock.sleep
	return c, wire
}

func lines(s string) []string { return strings.Split(s, "\n") }

// Fire Blast's tooltip is a table of cost, range, cast time and cooldown
// above its description. Each cell is a line of its own, the markers the
// service hides in comments are gone, and the name is not repeated.
func TestATableBecomesLinesOfText(t *testing.T) {
	c, _ := recordedClient(t)
	got, err := c.Spell(context.Background(), 108853, Mythic)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Fire Blast" || got.ID != 108853 {
		t.Errorf("got %d %q, want 108853 Fire Blast", got.ID, got.Name)
	}
	for _, want := range []string{"1% of base mana", "40 yd range", "Instant", "14 sec cooldown", "Castable while casting other spells."} {
		if !slices.Contains(lines(got.Text), want) {
			t.Errorf("no line %q in\n%s\n(each cell of the table should be a line)", want, got.Text)
		}
	}
	if !strings.Contains(got.Text, "Blasts the enemy, critically striking for") {
		t.Errorf("the description is missing from\n%s", got.Text)
	}
	if strings.ContainsAny(got.Text, "<>") || strings.Contains(got.Text, "cooldownText") {
		t.Errorf("markup is left in\n%s", got.Text)
	}
	if slices.Contains(lines(got.Text), "Fire Blast") {
		t.Errorf("the name is repeated in the text\n%s", got.Text)
	}
	if got.Buff != "" {
		t.Errorf("Buff = %q, want none: Fire Blast puts nothing on anyone", got.Buff)
	}
}

// A potion's tooltip says what drinking it does; its buff says what is on the
// player while it lasts. The countdown of when the tooltip was drawn is not
// the game's text.
func TestABuffSaysWhatItDoesWhileItIsOn(t *testing.T) {
	c, _ := recordedClient(t)
	got, err := c.Spell(context.Background(), 1236616, Mythic)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "Drink to increase your primary stat by 346 for 30 sec.") {
		t.Errorf("Text = %q, want the potion's effect with its number", got.Text)
	}
	if got.Buff != "Primary stat increased by 346." {
		t.Errorf("Buff = %q, want what is on the player, and no countdown", got.Buff)
	}
}

// Vashnik's Malignant Catalyst launches Catalytic Bile, and its text links the
// spell that does the damage. The coach follows that link.
func TestABossAbilityNamesWhatItLaunches(t *testing.T) {
	c, _ := recordedClient(t)
	got, err := c.Spell(context.Background(), 1282509, Mythic)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Mentions, []int{1282525}) {
		t.Errorf("Mentions = %v, want [1282525] (its own id left out)", got.Mentions)
	}
	if !strings.Contains(got.Text, "inflicting 320862 Nature damage to all players") {
		t.Errorf("Text = %q, want the Mythic damage", got.Text)
	}
}

// A trinket's effect grows with its item level, so it is read at the level
// the player wore it: 259 at 285, where the item's own 272 says 242.
func TestAnItemIsReadAtTheLevelItWasWorn(t *testing.T) {
	c, wire := recordedClient(t)
	got, err := c.Item(context.Background(), 251792, 285)
	if err != nil {
		t.Fatal(err)
	}
	if q := wire.asks[0].URL.Query(); q.Get("ilvl") != "285" || q.Has("dd") {
		t.Errorf("asked with %v, want the item level and no difficulty", q)
	}
	if !slices.Contains(lines(got.Text), "Item Level 285") || !strings.Contains(got.Text, "increasing your highest secondary by 259") {
		t.Errorf("Text = %q, want the numbers at item level 285", got.Text)
	}
}

// The service answers 404 for an id it does not know. That is an answer: it
// is kept, and the caller can tell it from the service being down.
func TestAnUnknownSpellIsNotFoundAndNotAskedAgain(t *testing.T) {
	c, wire := recordedClient(t)
	for range 2 {
		_, err := c.Spell(context.Background(), 999999999, Heroic)
		if !errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnavailable) {
			t.Errorf("err = %v, want ErrNotFound alone", err)
		}
	}
	if n := wire.count(); n != 1 {
		t.Errorf("%d requests, want 1: a spell that does not exist will not exist a minute later", n)
	}
	var e *Error
	if _, err := c.Spell(context.Background(), 999999999, Heroic); !errors.As(err, &e) || e.Status != http.StatusNotFound {
		t.Errorf("err = %#v, want an *Error with the status on it", err)
	}
}

// A text is read once for the life of the process, whoever asks.
func TestATextIsReadOnce(t *testing.T) {
	c, wire := recordedClient(t)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := c.Spell(context.Background(), 108853, Mythic); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := wire.count(); n != 1 {
		t.Errorf("%d requests for one text, want 1", n)
	}
	if _, err := c.Spell(context.Background(), 108853, Heroic); err != nil {
		t.Fatal(err)
	}
	if n := wire.count(); n != 2 {
		t.Errorf("%d requests, want 2: heroic numbers are another text", n)
	}
}

// The service is made for other sites' visitors. Requests go one at a time
// and at least 400 ms apart, however many callers there are.
func TestRequestsAreAtLeast400MillisecondsApart(t *testing.T) {
	c, wire := recordedClient(t)
	var wg sync.WaitGroup
	for _, id := range []int{108853, 1236616, 1282509} {
		wg.Go(func() { _, _ = c.Spell(context.Background(), id, Mythic) })
	}
	wg.Go(func() { _, _ = c.Item(context.Background(), 251792, 285) })
	wg.Wait()
	if len(wire.at) != 4 {
		t.Fatalf("%d requests, want 4", len(wire.at))
	}
	for i := 1; i < len(wire.at); i++ {
		if gap := wire.at[i].Sub(wire.at[i-1]); gap < 400*time.Millisecond {
			t.Errorf("request %d came %v after the one before, want at least 400ms", i, gap)
		}
	}
}

// failing answers every request with one status, and counts them.
type failing struct {
	status int
	mu     sync.Mutex
	n      int
}

func (f *failing) RoundTrip(*http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.n++
	f.mu.Unlock()
	return reply(f.status, `<html>Service Unavailable</html>`), nil
}

// A busy or broken service is tried once more and then given up on. That is
// not kept: it may answer the next time it is asked.
func TestADownServiceIsAnErrorTheCallerCanGoOnWithout(t *testing.T) {
	wire := &failing{status: http.StatusServiceUnavailable}
	c := New(WithTransport(wire))
	c.sleep = func(context.Context, time.Duration) error { return nil }
	_, err := c.Spell(context.Background(), 108853, Mythic)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if strings.Contains(err.Error(), "Service Unavailable") || strings.Contains(err.Error(), "http") {
		t.Errorf("Error() = %q carries the service's words or a URL", err)
	}
	if wire.n != 2 {
		t.Errorf("%d requests, want 2: one more after a 503, and no more", wire.n)
	}
	if _, err := c.Spell(context.Background(), 108853, Mythic); !errors.Is(err, ErrUnavailable) || wire.n != 4 {
		t.Errorf("err = %v after %d requests, want the service asked again", err, wire.n)
	}
}

// hanging never answers until the request is given up on.
type hanging struct{}

func (hanging) RoundTrip(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

// A service that does not answer is given up on at the deadline, which is 20
// seconds; here it is shortened so the test does not wait for it.
func TestASlowServiceIsGivenUpOnAtTheDeadline(t *testing.T) {
	if got := New().deadline; got != 20*time.Second {
		t.Errorf("deadline = %v, want 20s", got)
	}
	c := New(WithTransport(hanging{}))
	c.deadline = 50 * time.Millisecond
	start := time.Now()
	_, err := c.Spell(context.Background(), 108853, Mythic)
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want ErrUnavailable over the deadline", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %v, want about the deadline", took)
	}
}

// A caller waiting for its turn behind a slow request gives up at its own
// deadline, not at the slow request's.
func TestAWaitingCallerGivesUpAtItsDeadline(t *testing.T) {
	c := New(WithTransport(hanging{}))
	c.turn <- struct{}{} // a request is on the wire
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Spell(ctx, 108853, Mythic); !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want ErrUnavailable over the caller's deadline", err)
	}
}

// A redirect could lead to a page of wowhead.com, which is never opened. It is
// an answer this package does not read.
func TestARedirectIsNotFollowed(t *testing.T) {
	var asked []string
	wire := roundTrip(func(req *http.Request) (*http.Response, error) {
		asked = append(asked, req.URL.String())
		res := reply(http.StatusMovedPermanently, "")
		res.Header.Set("Location", "https://www.wowhead.com/spell=108853/fire-blast")
		return res, nil
	})
	c := New(WithTransport(wire))
	if _, err := c.Spell(context.Background(), 108853, Mythic); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "https://nether.wowhead.com/tooltip/spell/108853?") {
		t.Errorf("asked %v, want the tooltip service once and nothing else", asked)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An answer in a shape this package does not read means the service changed.
// It is an error, not an empty text taken for the game's.
func TestAChangedAnswerIsAnError(t *testing.T) {
	for _, body := range []string{`not json`, `{"name":"Fire Blast"}`} {
		c := New(WithTransport(roundTrip(func(*http.Request) (*http.Response, error) {
			return reply(http.StatusOK, body), nil
		})))
		if txt, err := c.Spell(context.Background(), 108853, Mythic); err == nil {
			t.Errorf("%s: got %+v and no error", body, txt)
		}
	}
}
