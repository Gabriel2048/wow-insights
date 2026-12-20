package warcraftlogs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"wowinsight/internal/knowledge"
)

// How long each kind of answer is worth keeping, and how much of it. They
// differ because the things they describe change at different rates, not
// because the numbers were tuned. They are defaults rather than constants so
// a test can prove expiry without sleeping through it — the shape
// Server.handlerDeadline and Client.backoffBase already take.
const (
	// reportTTL is short because a report grows. A raid night appends pulls
	// to the same report for hours, and the index page listing them is the
	// one place a stale answer is visible as a missing fight.
	reportTTL = time.Minute
	// fightTTL and timelineTTL are longer because a pull that has been
	// logged does not change: the casts happened, and no later upload edits
	// them. They stay minutes rather than hours anyway — see the note on
	// Cache about what this is and is not.
	fightTTL    = 10 * time.Minute
	timelineTTL = 10 * time.Minute
	// rankingsTTL is how long a rankings page is kept. It changes only as
	// people kill the boss, so an hour costs a comparison nothing it would
	// notice; and a player looking at three pulls of one boss in a sitting
	// asks for the same two pages each time.
	rankingsTTL = time.Hour
	// peerTTL is a day because another player's logged pull never changes,
	// and the top performers on a boss are the same people from one pull of
	// it to the next — which makes this the one cache here with a real hit
	// rate across different subjects.
	peerTTL = 24 * time.Hour
	// killTTL is how long better players' kills of a boss are kept. A plan is
	// made from 12 to 24 of them at about five points each, and the first
	// player to open a boss pays for everyone that day. The rankings they were
	// found on are kept for rankingsTTL: in the first days of a raid, a page a
	// day old can hide a plan that already exists, and a fresh one costs a
	// point plus five for each kill that is new.
	killTTL = 24 * time.Hour
	// nightTTL is how long what cannot change is kept: a finished pull, a
	// report nobody is adding to any more, and a region's realms.
	nightTTL = 24 * time.Hour
	// raidsTTL is how long the list of raids is kept. It changes a few times a
	// year.
	raidsTTL = 24 * time.Hour
	// settledAfter is how long after its last event a report is taken to be
	// finished. Until then it is kept no longer than any growing report.
	settledAfter = 12 * time.Hour
	// characterReportsTTL is short enough that a report uploaded during the
	// evening is found.
	characterReportsTTL = 10 * time.Minute
	// missTTL is how long "there is no such report" is remembered. Long
	// enough to absorb a typo being retried, short enough that a report
	// uploaded a moment later is found.
	missTTL = 30 * time.Second

	// fetchDeadline bounds a fetch that has been detached from the caller
	// who started it. Longer than the request deadline of one minute,
	// because cast paging can legitimately exceed that; finite, because once
	// detached nothing else would ever stop it.
	fetchDeadline = 2 * time.Minute

	// The stores are bounded by count, so the count has to be chosen from
	// the bytes. A measured *Timeline built from the committed recording is
	// 34-80 KiB, but casts are capped at 50,000 events and every other
	// stream at 10,000, so a pathological pull is about 6.5 MB. Twelve of
	// those is ~78 MB, which fits inside the 512 MiB of the smallest
	// instance this is meant to run on; thirty-two would be ~208 MB, which
	// is most of it. Reports and fights are small enough not to need the
	// same care.
	maxTimelines = 12
	maxEntries   = 32
	// maxPeers bounds other players' pulls. Each is a few hundred casts —
	// tens of kilobytes — and a comparison is fifteen of them.
	maxPeers = 64
	// maxKills bounds better players' kills. One was measured at
	// about 230 KiB, so this is some 60 MB when full, and it has to be
	// roomy for the day to mean anything: ten bosses on two difficulties at
	// twelve kills each are 240.
	maxKills = 256
	// maxNightPulls bounds players' own pulls, which are a little smaller
	// than kills: wipes are shorter. Four nights of 25 pulls are a hundred.
	maxNightPulls = 256
	// maxLooks bounds each kind of lookup's pulls. A pull's damage with the
	// target's health is the largest, a few thousand hits of under a hundred
	// bytes each, so a full store is some tens of megabytes; a look asks about
	// a few dozen pulls.
	maxLooks = 64
	// maxBossReports bounds the lists of one report's pulls of a boss. They
	// are small, and one search can read several dozen.
	maxBossReports = 1024
)

// source is the slice of the client the cache decorates, declared here by
// the consumer of it rather than beside *Client. It covers the methods
// internal/web asks for, which is why a *Cache can stand where a *Client does
// without either package knowing about the other's interface.
type source interface {
	Report(ctx context.Context, code string) (*Report, error)
	FightDetail(ctx context.Context, code string, fightID int) (*FightDetail, error)
	Timeline(ctx context.Context, code string, fight Fight, sourceID int, know knowledge.Knowledge) (*Timeline, error)
	cohortSource
	killSource
	nightSource
	lookupSource
	Raids(ctx context.Context) ([]Raid, error)
}

// Cache remembers what the API has already been asked, so that a second look
// at a page costs nothing. Every page view re-queries an hourly budget of
// 3,600 points shared by every user of the deployment, and a fight page is
// about twelve of them — so roughly three hundred page views an hour, for
// everybody, is what the app has without this.
//
// **It caches the analysis, not the answer.** What is stored is the value
// this package built — a *Timeline of paired casts and windows, a
// *FightDetail of merged tables — and never a response body. That matters
// beyond tidiness: the API replies `cache-control: no-cache, private`, and
// the terms this app is used under forbid keeping cached copies of *their
// content* longer than that header allows. A derived analysis is this
// program's own work; a stored response body would not be. The entries are
// in memory, bounded, and die with the process, which keeps the distinction
// honest rather than convenient — and #18 is where a human settles what the
// terms actually permit.
//
// **A document with a hole in it is never cached.** The error taxonomy wrote
// that rule for this decorator by name: a GraphQL response can arrive 200
// with both data and errors, and caching the half that came would serve the
// hole for as long as the entry lived.
type Cache struct {
	src source

	// The lifetimes, as fields rather than the constants, so a test can
	// prove that an entry expires without sleeping through a minute of it.
	// Nothing else sets them.
	reportTTL, fightTTL, timelineTTL, rankingsTTL, peerTTL, killTTL time.Duration

	reports   *store[string, *Report]
	fights    *store[fightKey, *FightDetail]
	timelines *store[timelineKey, *Timeline]
	// The two halves of a cohort, cached apart because they age apart.
	rankings *store[rankingsKey, []rankedPeer]
	peers    *store[peerRef, *Peer]
	// And the two halves of a plan's kills, for the same reason.
	killRanks *store[rankingsKey, rankedPage]
	kills     *store[killKey, killAnswer]
	raids     *store[struct{}, []Raid]
	// What finding a player's nights reads, and the pulls in them.
	realmLists  *store[int, []realm]
	characters  *store[character, []reportSpan]
	bossReports *store[bossReportKey, *bossReport]
	rosters     *store[string, []Actor]
	nights      *store[nightKey, *NightPull]
	// reading is the pulls being read right now, so that two callers who
	// want the same ones share a request. Nothing stays in it.
	reading *store[nightBatch, []*NightPull]
	// The lookups' view of a pull, each built from one stream read whole.
	// What a stream said is not kept, only what this package made of it.
	looks lookStores

	mu   sync.Mutex
	hits int
	miss int
}

// rankingsKey is one rankings page. It is CohortQuery without the parts that
// belong to the asker rather than the page — how many peers they want and
// which pull is theirs — so two players on the same boss share it.
type rankingsKey struct {
	encounter, difficulty int
	class, spec           string
	bracket, page         int
	partition             int // zero for the current one
}

// killKey is one kill under one version of the spec's tables, which decide
// what is read from it.
type killKey struct {
	pull      peerRef
	knowledge string
}

// killAnswer is a kill, or why it cannot be read. The second is kept as long
// as the first: a private report asked for again every half minute would cost
// a point each time and say the same thing.
type killAnswer struct {
	pull       *BossPull
	unreadable error
}

type bossReportKey struct {
	code                  string
	encounter, difficulty int
}

// nightKey is one of a player's own pulls, under one version of the tables.
type nightKey struct {
	code           string
	fight, actor   int
	knowledgeTable string
}

// nightBatch is several pulls read in one go; ids lists them.
type nightBatch struct {
	nightKey
	ids string
}

type fightKey struct {
	code    string
	fightID int
}

// timelineKey is Subject plus the digest of the tables it was analysed with.
// Subject is comparable and exists for this; Fight is not, because it holds
// *bool and *int and would compare by address.
type timelineKey struct {
	subject   Subject
	knowledge string
}

// NewCache wraps a client. Nothing else about the client changes: the cache
// satisfies the same methods, so whatever held a *Client can hold this.
func NewCache(src source) *Cache {
	return &Cache{
		src:         src,
		reportTTL:   reportTTL,
		fightTTL:    fightTTL,
		timelineTTL: timelineTTL,
		rankingsTTL: rankingsTTL,
		peerTTL:     peerTTL,
		killTTL:     killTTL,

		reports:   newStore[string, *Report](maxEntries),
		fights:    newStore[fightKey, *FightDetail](maxEntries),
		timelines: newStore[timelineKey, *Timeline](maxTimelines),
		rankings:  newStore[rankingsKey, []rankedPeer](maxEntries),
		// A peer's pull is a few hundred casts, tens of kilobytes; two
		// cohorts are fifteen of them, so this holds a handful of bosses.
		peers:     newStore[peerRef, *Peer](maxPeers),
		killRanks: newStore[rankingsKey, rankedPage](maxEntries),
		kills:     newStore[killKey, killAnswer](maxKills),
		raids:     newStore[struct{}, []Raid](1),

		realmLists:  newStore[int, []realm](maxEntries),
		characters:  newStore[character, []reportSpan](maxEntries),
		bossReports: newStore[bossReportKey, *bossReport](maxBossReports),
		rosters:     newStore[string, []Actor](maxPeers),
		nights:      newStore[nightKey, *NightPull](maxNightPulls),
		reading:     newStore[nightBatch, []*NightPull](maxEntries),
		looks:       newLookStores(),
	}
}

// Budget forwards where the hourly points budget stands. The access line
// reads it by asking the client whether it can answer — and wrapping the
// client in this would silently end that, taking the one number that says
// how close the deployment is to its ceiling out of every log line. A
// decorator has to carry what it covers.
func (c *Cache) Budget() (RateLimit, bool) {
	b, ok := c.src.(interface{ Budget() (RateLimit, bool) })
	if !ok {
		return RateLimit{}, false
	}
	return b.Budget()
}

// Stats is how the cache has been doing, for the access line. A hit rate is
// the only number that says whether any of this is working, and a log line
// is cheaper than a metrics system this app does not have.
func (c *Cache) Stats() (hits, misses int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.miss
}

func (c *Cache) note(hit bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if hit {
		c.hits++
		return
	}
	c.miss++
}

// Report lists a report's fights, for a minute.
func (c *Cache) Report(ctx context.Context, code string) (*Report, error) {
	v, hit, err := c.reports.do(ctx, code, func(ctx context.Context) (*Report, time.Duration, error) {
		r, err := c.src.Report(ctx, code)
		return r, c.reportTTL, err
	})
	c.note(hit)
	return v, err
}

// FightDetail is one pull's roster and tables.
func (c *Cache) FightDetail(ctx context.Context, code string, fightID int) (*FightDetail, error) {
	key := fightKey{code: code, fightID: fightID}
	v, hit, err := c.fights.do(ctx, key, func(ctx context.Context) (*FightDetail, time.Duration, error) {
		d, err := c.src.FightDetail(ctx, code, fightID)
		if err == nil && len(d.Incomplete) > 0 {
			// Part of the document did not arrive. Keep the value for this
			// caller — the page still renders and says so — but do not keep
			// it for the next one.
			return d, 0, nil
		}
		return d, c.fightTTL, err
	})
	c.note(hit)
	return v, err
}

// Timeline is one player's analysed pull, keyed on the tables it was analysed
// with: two runs over one actor under different knowledge are different
// answers, and the digest is what stops one being served for the other.
func (c *Cache) Timeline(ctx context.Context, code string, fight Fight, sourceID int, know knowledge.Knowledge) (*Timeline, error) {
	key := timelineKey{
		subject:   Subject{ReportCode: code, FightID: fight.ID, ActorID: sourceID, Spec: know.Spec},
		knowledge: know.Version(),
	}
	v, hit, err := c.timelines.do(ctx, key, func(ctx context.Context) (*Timeline, time.Duration, error) {
		t, err := c.src.Timeline(ctx, code, fight, sourceID, know)
		if err == nil && len(t.Incomplete) > 0 {
			// The same rule, and the reason it is written twice: Incomplete
			// means the API reported errors on those fields. Truncated does
			// not — a stream cut at its page cap is complete as far as it
			// goes and would be cut identically next time, so it is kept.
			return t, 0, nil
		}
		return t, c.timelineTTL, err
	})
	c.note(hit)
	return v, err
}

// Cohort builds a cohort from cached rankings pages and cached pulls.
func (c *Cache) Cohort(ctx context.Context, q CohortQuery) (*Cohort, error) {
	return buildCohort(ctx, c, q)
}

func (c *Cache) rankingsPage(ctx context.Context, q CohortQuery, page int) ([]rankedPeer, error) {
	v, hit, err := c.rankings.do(ctx, q.rankingsKey(page), func(ctx context.Context) ([]rankedPeer, time.Duration, error) {
		rows, err := c.src.rankingsPage(ctx, q, page)
		return rows, c.rankingsTTL, err
	})
	c.note(hit)
	return v, err
}

func (c *Cache) peerPull(ctx context.Context, p rankedPeer) (*Peer, error) {
	v, hit, err := c.peers.do(ctx, p.ref, func(ctx context.Context) (*Peer, time.Duration, error) {
		peer, err := c.src.peerPull(ctx, p)
		return peer, c.peerTTL, err
	})
	c.note(hit)
	if err != nil || v == nil {
		return v, err
	}
	// A pull is cached by who and where, and its rank belongs to whichever
	// page it was found on this time — the same peer is #3 at their item
	// level and #41 overall. The cached value is shared, so the rank is set
	// on a copy.
	out := *v
	out.Rank, out.ItemLevel, out.DPS = p.rank, p.itemLevel, p.dps
	return &out, nil
}

// Kills reads better players' kills from cached rankings and cached pulls.
func (c *Cache) Kills(ctx context.Context, q KillQuery, know knowledge.Knowledge) (*KillSet, error) {
	return readKills(ctx, c, q, know)
}

func (c *Cache) killRankings(ctx context.Context, q KillQuery, partition int) (rankedPage, error) {
	v, hit, err := c.killRanks.do(ctx, q.rankingsKey(partition), func(ctx context.Context) (rankedPage, time.Duration, error) {
		page, err := c.src.killRankings(ctx, q, partition)
		return page, c.rankingsTTL, err
	})
	c.note(hit)
	return v, err
}

func (c *Cache) killPull(ctx context.Context, r rankedPeer, know knowledge.Knowledge) (*BossPull, error) {
	key := killKey{pull: r.ref, knowledge: know.Version()}
	v, hit, err := c.kills.do(ctx, key, func(ctx context.Context) (killAnswer, time.Duration, error) {
		pull, err := c.src.killPull(ctx, r, know)
		if unreadable(err) {
			return killAnswer{unreadable: err}, c.killTTL, nil
		}
		return killAnswer{pull: pull}, c.killTTL, err
	})
	c.note(hit)
	if err != nil {
		return nil, err
	}
	return v.pull, v.unreadable
}

// Raids lists the raids, once a day. Every caller gets the same slice and must
// not change it.
func (c *Cache) Raids(ctx context.Context) ([]Raid, error) {
	v, hit, err := c.raids.do(ctx, struct{}{}, func(ctx context.Context) ([]Raid, time.Duration, error) {
		raids, err := c.src.Raids(ctx)
		return raids, raidsTTL, err
	})
	c.note(hit)
	return v, err
}

// Nights finds a player's nights from what is remembered of each report.
func (c *Cache) Nights(ctx context.Context, q NightsQuery) (*Nights, error) {
	return findNights(ctx, c, q)
}

// NightPulls reads a night, asking only for the pulls nobody has read yet.
func (c *Cache) NightPulls(ctx context.Context, n Night, know knowledge.Knowledge) ([]NightPull, error) {
	return readNight(ctx, c, n, know)
}

// reportKept is how long to keep something read from a report whose last
// event was at ended.
func (c *Cache) reportKept(ended time.Time) time.Duration {
	if time.Since(ended) > settledAfter {
		return nightTTL
	}
	return c.reportTTL
}

func (c *Cache) realms(ctx context.Context, regionID int) ([]realm, error) {
	v, hit, err := c.realmLists.do(ctx, regionID, func(ctx context.Context) ([]realm, time.Duration, error) {
		list, err := c.src.realms(ctx, regionID)
		return list, nightTTL, err
	})
	c.note(hit)
	return v, err
}

func (c *Cache) characterReports(ctx context.Context, who character) ([]reportSpan, error) {
	v, hit, err := c.characters.do(ctx, who, func(ctx context.Context) ([]reportSpan, time.Duration, error) {
		list, err := c.src.characterReports(ctx, who)
		return list, characterReportsTTL, err
	})
	c.note(hit)
	// A copy, because findNights filters the list in place.
	return slices.Clone(v), err
}

func (c *Cache) bossFights(ctx context.Context, code string, encounter, difficulty int) (*bossReport, error) {
	key := bossReportKey{code: code, encounter: encounter, difficulty: difficulty}
	v, hit, err := c.bossReports.do(ctx, key, func(ctx context.Context) (*bossReport, time.Duration, error) {
		r, err := c.src.bossFights(ctx, code, encounter, difficulty)
		if err != nil {
			return nil, 0, err
		}
		return r, c.reportKept(r.end), nil
	})
	c.note(hit)
	return v, err
}

func (c *Cache) raiders(ctx context.Context, code string, ended time.Time) ([]Actor, error) {
	v, hit, err := c.rosters.do(ctx, code, func(ctx context.Context) ([]Actor, time.Duration, error) {
		list, err := c.src.raiders(ctx, code, ended)
		return list, c.reportKept(ended), err
	})
	c.note(hit)
	return v, err
}

func (c *Cache) nightPulls(ctx context.Context, pulls []PullAt, know knowledge.Knowledge) ([]*NightPull, error) {
	version := know.Version()
	keyOf := func(p PullAt) nightKey {
		return nightKey{code: p.Code, fight: p.FightID, actor: p.ActorID, knowledgeTable: version}
	}
	night := make([]*NightPull, len(pulls))
	var missing []PullAt
	var at []int // where each missing pull belongs in night
	var ids strings.Builder
	for i, p := range pulls {
		v, ok := c.nights.peek(keyOf(p))
		c.note(ok)
		if ok {
			night[i] = v
			continue
		}
		missing, at = append(missing, p), append(at, i)
		fmt.Fprintf(&ids, "%d,", p.FightID)
	}
	if len(missing) == 0 {
		return night, nil
	}
	batch := nightBatch{nightKey: keyOf(missing[0]), ids: ids.String()}
	read, _, err := c.reading.do(ctx, batch, func(ctx context.Context) ([]*NightPull, time.Duration, error) {
		got, err := c.src.nightPulls(ctx, missing, know)
		if err == nil {
			for i, p := range got {
				c.nights.put(keyOf(missing[i]), p, nightTTL)
			}
		}
		return got, 0, err
	})
	if err != nil {
		return nil, err
	}
	for i, p := range read {
		night[at[i]] = p
	}
	return night, nil
}

// cacheableFailure reports whether a failure is worth remembering. A report
// that does not exist will not exist a second later, so the answer is cheap
// to keep. A spent budget or a rate limit is the opposite: remembering it
// would outlive the condition and lock the app out of its own recovery, and
// an outage is transient by definition.
func cacheableFailure(err error) bool {
	return errors.Is(err, ErrReportNotFound) || errors.Is(err, ErrFightNotFound)
}

// entry is one answer, or one fetch in progress. done is closed exactly once,
// when val and err are final; nothing reads them before.
type entry[V any] struct {
	done    chan struct{}
	val     V
	err     error
	expires time.Time
}

// usable reports whether an entry may be handed to a caller: one still being
// fetched, or one whose answer has not expired yet.
//
// expires is written before done is closed, so reading it after observing
// that close is safe — and reading it before would be a race. That ordering
// is why an entry still in flight is usable without consulting it at all:
// whoever wants it can wait, and there is nothing yet to compare.
func (e *entry[V]) usable(now time.Time) bool {
	select {
	case <-e.done:
		return now.Before(e.expires)
	default:
		return true
	}
}

// store is a small single-flight cache. Two callers asking for one uncached
// thing make one request and both get its answer — the shape this repository
// already uses for the coalesced token refresh and for the analysis registry.
type store[K comparable, V any] struct {
	// max is how many entries this store holds. It is per-store because a
	// Timeline is two orders of magnitude larger than a Report.
	max int

	mu      sync.Mutex
	entries map[K]*entry[V]
	order   []K
}

func newStore[K comparable, V any](max int) *store[K, V] {
	return &store[K, V]{max: max, entries: map[K]*entry[V]{}}
}

// do returns the cached value, or waits for the fetch already running for
// this key, or starts one. hit reports whether the work was avoided.
func (s *store[K, V]) do(ctx context.Context, key K, fetch func(context.Context) (V, time.Duration, error)) (V, bool, error) {
	s.mu.Lock()
	if e, ok := s.entries[key]; ok {
		if e.usable(time.Now()) {
			s.mu.Unlock()
			select {
			case <-e.done:
			case <-ctx.Done():
				var zero V
				return zero, false, ctx.Err()
			}
			return e.val, true, e.err
		}
		// Past its time. Dropping it here is the whole of the fix: expiry
		// used to be applied only while evicting, which runs at the end of a
		// miss — so an entry that kept being hit was never reconsidered and
		// its lifetime meant nothing. A report grows through a raid night,
		// and the fight list is where that showed.
		s.dropLocked(key)
	}
	e := &entry[V]{done: make(chan struct{})}
	s.entries[key] = e
	s.mu.Unlock()

	// The work is detached from whoever happened to ask for it first. The
	// client does the same for a token refresh, and says why: "a client that
	// disconnects mid-refresh cannot fail it for everyone behind it". Here it
	// is worse than unfair — the request has already gone and its points are
	// already spent, so failing the waiters throws away an answer that was
	// paid for and makes the next caller buy it again.
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetchDeadline)
	defer cancel()

	val, ttl, err := fetch(fetchCtx)
	e.val, e.err = val, err
	e.expires = time.Now().Add(ttl)
	close(e.done)

	// A failure worth remembering gets its own short life; anything else is
	// dropped so the next caller tries again.
	keep := err == nil && ttl > 0
	if err != nil && cacheableFailure(err) {
		keep, e.expires = true, time.Now().Add(missTTL)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !keep {
		delete(s.entries, key)
		return val, false, err
	}
	s.order = append(s.order, key)
	s.evictLocked()
	return val, false, err
}

// peek returns the cached value if there is one, and never waits or fetches.
func (s *store[K, V]) peek(key K) (V, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if ok {
		select {
		case <-e.done:
			if e.err == nil && time.Now().Before(e.expires) {
				return e.val, true
			}
		default:
		}
	}
	var zero V
	return zero, false
}

// put keeps a value that was fetched along with others.
func (s *store[K, V]) put(key K, val V, ttl time.Duration) {
	e := &entry[V]{done: make(chan struct{}), val: val, expires: time.Now().Add(ttl)}
	close(e.done)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLocked(key)
	s.entries[key] = e
	s.order = append(s.order, key)
	s.evictLocked()
}

// dropLocked forgets one entry, from both the map and the eviction order.
func (s *store[K, V]) dropLocked(key K) {
	delete(s.entries, key)
	if i := slices.Index(s.order, key); i >= 0 {
		s.order = slices.Delete(s.order, i, i+1)
	}
}

// evictLocked drops the oldest entries, and expired ones wherever they are.
func (s *store[K, V]) evictLocked() {
	now := time.Now()
	kept := s.order[:0]
	for _, key := range s.order {
		if e, ok := s.entries[key]; ok && now.After(e.expires) {
			delete(s.entries, key)
			continue
		}
		kept = append(kept, key)
	}
	// Past the new length the array still names evicted keys, which would
	// hold their values alive.
	clear(s.order[len(kept):])
	s.order = kept

	for len(s.order) > s.max {
		delete(s.entries, s.order[0])
		s.order[0] = *new(K)
		s.order = s.order[1:]
	}
	s.order = slices.Clip(s.order)
}

// lookStores keeps the lookups' whole-pull views, one store for each kind.
type lookStores struct {
	names     *store[PullRef, *pullNames]
	taken     *store[PullRef, []takenHit]
	auras     *store[auraKey, []Aura]
	spots     *store[PullRef, []Spot]
	dealt     *store[PullRef, []dealtHit]
	deaths    *store[PullRef, []Death]
	raidCasts *store[PullRef, []RaidCast]
	builds    *store[PullRef, *Build]
}

type auraKey struct {
	ref  PullRef
	kind AuraKind
}

func newLookStores() lookStores {
	return lookStores{
		names:     newStore[PullRef, *pullNames](maxLooks),
		taken:     newStore[PullRef, []takenHit](maxLooks),
		auras:     newStore[auraKey, []Aura](4 * maxLooks),
		spots:     newStore[PullRef, []Spot](maxLooks),
		dealt:     newStore[PullRef, []dealtHit](maxLooks),
		deaths:    newStore[PullRef, []Death](maxLooks),
		raidCasts: newStore[PullRef, []RaidCast](maxLooks),
		builds:    newStore[PullRef, *Build](maxLooks),
	}
}

// look keeps one whole-pull view for as long as a finished pull is kept: the
// lookups are only ever about pulls that have ended, and those do not change.
func look[K comparable, V any](ctx context.Context, c *Cache, s *store[K, V], key K, fetch func(context.Context) (V, error)) (V, error) {
	v, hit, err := s.do(ctx, key, func(ctx context.Context) (V, time.Duration, error) {
		v, err := fetch(ctx)
		return v, nightTTL, err
	})
	c.note(hit)
	return v, err
}

// HitsTaken is what hit the player, from the pull's damage taken read once.
func (c *Cache) HitsTaken(ctx context.Context, r PullRef, s Span) ([]Hit, error) {
	return hitsTaken(ctx, c, r, s)
}

// Auras is the auras of one kind, each kind read once.
func (c *Cache) Auras(ctx context.Context, r PullRef, kind AuraKind, s Span, names ...string) ([]Aura, error) {
	return auras(ctx, c, r, kind, s, names)
}

// Positions is where the player and the bosses stood, read once.
func (c *Cache) Positions(ctx context.Context, r PullRef, s Span, every time.Duration) ([]Spot, error) {
	return positions(ctx, c, r, s, every)
}

// DamageBySpell adds up the player's damage, read once.
func (c *Cache) DamageBySpell(ctx context.Context, r PullRef, q DamageQuery) ([]SpellDamage, error) {
	return damageBySpell(ctx, c, r, q)
}

// Raid is what the raid did, read once.
func (c *Cache) Raid(ctx context.Context, r PullRef, spells ...string) (*RaidEvents, error) {
	return raid(ctx, c, r, spells)
}

// Build is the player's gear and talents, read once.
func (c *Cache) Build(ctx context.Context, r PullRef) (*Build, error) {
	return readBuild(ctx, c, r)
}

func (c *Cache) pullNames(ctx context.Context, r PullRef) (*pullNames, error) {
	return look(ctx, c, c.looks.names, r, func(ctx context.Context) (*pullNames, error) { return c.src.pullNames(ctx, r) })
}

func (c *Cache) taken(ctx context.Context, r PullRef, n *pullNames) ([]takenHit, error) {
	return look(ctx, c, c.looks.taken, r, func(ctx context.Context) ([]takenHit, error) { return c.src.taken(ctx, r, n) })
}

func (c *Cache) auras(ctx context.Context, r PullRef, n *pullNames, kind AuraKind) ([]Aura, error) {
	return look(ctx, c, c.looks.auras, auraKey{r, kind}, func(ctx context.Context) ([]Aura, error) { return c.src.auras(ctx, r, n, kind) })
}

func (c *Cache) spots(ctx context.Context, r PullRef, n *pullNames) ([]Spot, error) {
	return look(ctx, c, c.looks.spots, r, func(ctx context.Context) ([]Spot, error) { return c.src.spots(ctx, r, n) })
}

func (c *Cache) dealt(ctx context.Context, r PullRef, n *pullNames) ([]dealtHit, error) {
	return look(ctx, c, c.looks.dealt, r, func(ctx context.Context) ([]dealtHit, error) { return c.src.dealt(ctx, r, n) })
}

func (c *Cache) deaths(ctx context.Context, r PullRef, n *pullNames) ([]Death, error) {
	return look(ctx, c, c.looks.deaths, r, func(ctx context.Context) ([]Death, error) { return c.src.deaths(ctx, r, n) })
}

func (c *Cache) raidCasts(ctx context.Context, r PullRef, n *pullNames) ([]RaidCast, error) {
	return look(ctx, c, c.looks.raidCasts, r, func(ctx context.Context) ([]RaidCast, error) { return c.src.raidCasts(ctx, r, n) })
}

func (c *Cache) build(ctx context.Context, r PullRef) (*Build, error) {
	return look(ctx, c, c.looks.builds, r, func(ctx context.Context) (*Build, error) { return c.src.build(ctx, r) })
}
