// Package analyst is the coach for a boss: Claude as a raid analyst, with the
// pulls as files in a workspace of its own and functions of ours it can call
// from its scripts. It decides what matters on this boss and writes it.
//
// **Claude decides what to say; our code decides what a fix is worth.** That is
// the other way round from internal/coach, where the model may only reword
// findings the analysis made, and it is held up by different rules:
//
//   - The answer is handed in through a function, hand_in, never as the
//     request's output format, and hand_in refuses it with the reason when a
//     part is empty, a picture was not drawn, it uses our names for pulls and
//     files, a worth it says is ours is not a number one of our functions
//     gave in this look, or a misreading has no reason. Claude corrects it and
//     hands in again.
//   - A worth that is not from our code is the coach's own estimate, and says
//     so. A guess about what the player misreads is called a guess.
//   - Our functions measure and never judge: they map onto internal/boss and
//     the lookups of internal/warcraftlogs, and the same pulls give the same
//     numbers. Left to its own scripts the model gave 4% and 10% for one fix.
//
// **No raider's name is sent.** Nothing that leaves here is a warcraftlogs value
// marshalled whole: the files and every answer of a function are built field by
// field into types of this package, and the lookups name raiders by class. On
// top of that every file and every request is searched for the roster of the
// player's own reports before it goes, and refused if a name is in it.
//
// **The instructions are Markdown,** in prompts/, embedded at build time, so
// that they can be changed without touching Go. Debug mode (WithDebug) writes
// every look down as it happens, for the owner and their coding agent to see
// what a change to them does.
//
// A look is bounded: at most maxRequests requests and maxTime, ending with
// what it has or with ErrGaveUp. Each other way it can fail is a sentinel in
// errors.go.
package analyst

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"wowinsight/internal/knowledge"
	"wowinsight/internal/warcraftlogs"
	"wowinsight/internal/wowhead"
)

// logs is what a look needs from Warcraft Logs: better players' kills, the
// player's nights, and the lookups into one pull. *warcraftlogs.Cache has it,
// and so does a fake in tests.
type logs interface {
	Raids(ctx context.Context) ([]warcraftlogs.Raid, error)
	Kills(ctx context.Context, q warcraftlogs.KillQuery, know knowledge.Knowledge) (*warcraftlogs.KillSet, error)
	Nights(ctx context.Context, q warcraftlogs.NightsQuery) (*warcraftlogs.Nights, error)
	NightPulls(ctx context.Context, n warcraftlogs.Night, know knowledge.Knowledge) ([]warcraftlogs.NightPull, error)
	FightDetail(ctx context.Context, code string, fightID int) (*warcraftlogs.FightDetail, error)

	HitsTaken(ctx context.Context, r warcraftlogs.PullRef, s warcraftlogs.Span) ([]warcraftlogs.Hit, error)
	Auras(ctx context.Context, r warcraftlogs.PullRef, kind warcraftlogs.AuraKind, s warcraftlogs.Span, names ...string) ([]warcraftlogs.Aura, error)
	Positions(ctx context.Context, r warcraftlogs.PullRef, s warcraftlogs.Span, every time.Duration) ([]warcraftlogs.Spot, error)
	DamageBySpell(ctx context.Context, r warcraftlogs.PullRef, q warcraftlogs.DamageQuery) ([]warcraftlogs.SpellDamage, error)
	Raid(ctx context.Context, r warcraftlogs.PullRef, spells ...string) (*warcraftlogs.RaidEvents, error)
	Build(ctx context.Context, r warcraftlogs.PullRef) (*warcraftlogs.Build, error)
}

// The dials of a look.
const (
	// model is the one the proof of concept was run on. "Medium" effort got
	// the main mistake on The Twin Fangs wrong, "extra high" cost twice as
	// much and found little more.
	model  = "claude-opus-5-5"
	effort = anthropic.BetaOutputConfigEffortHigh
	// maxTokens bounds one response, thinking included.
	maxTokens = 64000
	// taskBudget is what the model is told the whole look may take, so that
	// it paces itself rather than being cut off.
	taskBudget = 220000

	// maxRequests and maxTime bound a look, so that a bug cannot run
	// forever. A look took 29 requests and 5 to 12 minutes in the proof of
	// concept.
	maxRequests = 120
	maxTime     = 30 * time.Minute
	// windDown is how close to either bound the model is told to hand in what
	// it has.
	windDownRequests = 10
	windDownTime     = 5 * time.Minute
	// maxNudges is how often a look that stopped without handing in is asked
	// to; then it has given up.
	maxNudges = 3
	// callTimeout bounds one function call. The model's script waits about
	// four minutes for an answer.
	callTimeout = 210 * time.Second
	// streamTries is how often one request is tried when its stream breaks.
	streamTries = 3
	// fileLife is how long an uploaded file is kept, in seconds.
	fileLife = 24 * 60 * 60
	// requestTimeout bounds one request, which is long: a response can be
	// 64,000 tokens of thinking and writing.
	requestTimeout = 20 * time.Minute
)

// Coach runs looks. One is shared by every look; each look has its own
// conversation.
type Coach struct {
	api    anthropic.Client
	hasKey bool
	logs   logs
	texts  *wowhead.Client
	log    *slog.Logger

	// debug is the folder debug mode writes each look into, and empty when it
	// is off.
	debug string

	// Set by options and read by New, which builds the client from them.
	transport http.RoundTripper
	retries   int
	// backoff is the first wait before a request is sent again after its
	// stream broke. Tests make it short.
	backoff time.Duration
	// now is the clock, which tests can stop.
	now func() time.Time
	// limits, which tests make small.
	maxRequests int
	maxTime     time.Duration
}

// Option configures a Coach, as warcraftlogs.Option configures a client.
type Option func(*Coach)

// WithTransport replaces the transport under the Anthropic API. It is the
// seam the tests' fake Claude hangs on, so the gate needs no key and no
// network. A nil transport is ignored.
func WithTransport(rt http.RoundTripper) Option {
	return func(c *Coach) {
		if rt != nil {
			c.transport = rt
		}
	}
}

// WithDebug switches debug mode on: each look writes log.md and wire.jsonl
// into a folder of its own under dir/looks, and says each step on the
// logger. An empty dir leaves it off.
func WithDebug(dir string) Option {
	return func(c *Coach) { c.debug = dir }
}

// New returns a coach that talks to Claude with key, reads Warcraft Logs
// through logs and spell texts through texts. With no key it is still a coach,
// and every look ends at once with ErrNoKey.
//
// The key goes to the SDK and is never kept on the struct, as in
// internal/coach: a field holding it is one %+v away from a log line.
func New(key string, logs logs, texts *wowhead.Client, logger *slog.Logger, opts ...Option) *Coach {
	c := &Coach{
		hasKey: key != "", logs: logs, texts: texts, log: logger,
		transport: http.DefaultTransport, retries: 2, backoff: 5 * time.Second, now: time.Now,
		maxRequests: maxRequests, maxTime: maxTime,
	}
	for _, opt := range opts {
		opt(c)
	}
	c.api = anthropic.NewClient(
		option.WithAPIKey(key),
		option.WithMaxRetries(c.retries),
		option.WithRequestTimeout(requestTimeout),
		// The SDK's own advice for a custom wire: an *http.Client carrying it.
		// The journal sits on top of it, and writes only when a look's context
		// carries one.
		option.WithHTTPClient(&http.Client{Transport: journaled{c.transport}}),
	)
	return c
}

// Kind is what a player asks for.
type Kind int

const (
	// Plan is what to do on a boss before the first pull, from better
	// players' kills alone.
	Plan Kind = iota + 1
	// Night is what to change, from the player's own latest nights on it.
	Night
)

// Ask is one look's question.
type Ask struct {
	Kind Kind
	// Encounter and Difficulty name the boss, as Warcraft Logs numbers them.
	Encounter, Difficulty int
	// Class and Spec are the player's, as Warcraft Logs spells them: "Mage",
	// "Fire".
	Class, Spec string
	// Code and Actor are, for Night, the report the player pasted and who
	// they are in it. Their other nights are found from there.
	Code  string
	Actor int
}

// Step is one thing the coach did, said the way the page shows it while it
// works.
type Step struct {
	At   time.Time
	What string
}

// Look is one look at one boss. NewLook makes it and Run does it; Steps can
// be read while it runs, and the rest once Run has returned.
type Look struct {
	Ask   Ask
	Began time.Time

	// Answer is what was handed in, and Pictures what it may point to. Nil
	// when the look ended without one.
	Answer   *Answer
	Pictures []Picture

	// What the look took: requests, scripts the model ran, calls of our
	// functions from them, refusals of hand_in, and what it cost.
	Requests, Scripts, Calls, Refused int
	Dollars                           float64
	Took                              time.Duration
	// Folder is where debug mode wrote the look down, and empty without it.
	Folder string

	c       *Coach
	journal *journal

	mu    sync.Mutex
	steps []Step

	// The conversation, as the API needs it to go on.
	system    string
	tools     []anthropic.BetaToolUnionParam
	messages  []anthropic.BetaMessageParam
	container string
	// pending are the answers to the calls that came with hand_in, which go
	// at the head of the player's next message (#122).
	pending []anthropic.BetaContentBlockParamUnion

	ws *workspace
	// worths are every worth our functions gave in this look, for hand_in to
	// hold the answer to; quiets are what quiet said about each of its worths.
	worths []float64
	quiets []quieted
}

// quieted is one worth quiet gave, and how much of the extra quiet time
// behind it falls where better players deal damage.
type quieted struct {
	worth, dealing float64
}

// NewLook prepares a look. Nothing is read or sent until Run.
func (c *Coach) NewLook(ask Ask) *Look {
	return &Look{Ask: ask, c: c}
}

// Steps is a copy of what the look has done so far.
func (l *Look) Steps() []Step {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.steps)
}

func (l *Look) step(what string) {
	l.mu.Lock()
	l.steps = append(l.steps, Step{At: l.c.now(), What: what})
	l.mu.Unlock()
	l.journal.step(what)
}

// limits are the look's bounds, smaller in tests.
func (l *Look) limits() (int, time.Duration) {
	return cmp.Or(l.c.maxRequests, maxRequests), cmp.Or(l.c.maxTime, maxTime)
}
