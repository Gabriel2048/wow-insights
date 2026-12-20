# Architecture

The map of this repository, for a human opening it cold and for an agent starting a
session. Three views, each answering one question. Read this before the code; it is
shorter than the code and it says where the seams are.

The **package view is verified by a test** (`architecture_test.go`): its solid edges must
match the real import graph, so it cannot go stale without the gate going red. The other
two views are kept true by hand — see *Keeping this true* at the end, and the rule in
`AGENTS.md`.

## 1. What talks to what

Who the system is for, and what it depends on outside the repository.

```mermaid
flowchart LR
    user["A raider with a browser"]
    app["wowinsight<br/>one static Go binary<br/>no database; an in-memory cache<br/>that dies with the process"]
    disk[/"a folder of the user's<br/>the coach's debug logs"/]
    oauth["Warcraft Logs OAuth<br/>/oauth/token"]
    api[("Warcraft Logs v2 GraphQL API<br/>/api/v2/client<br/>3,600 points per hour, shared by every user")]
    zam["wow.zamimg.com/js/tooltips.js<br/>unversioned, no SRI"]
    claude["Anthropic Messages API<br/>/v1/messages<br/>optional: no key, no prose for a pull<br/>and no new look at a boss"]
    tips["nether.wowhead.com/tooltip<br/>what a spell, talent or item does"]

    user -->|"GET /?url=…<br/>GET /report/{code}/fight/{id}?player={actor}<br/>GET /report/{code}/fight/{id}/analysis?player={actor}<br/>POST the same, to start the analysis<br/>GET and POST /boss/{encounter}/{difficulty}/{class}/{spec}, the plan for a boss<br/>GET /healthz"| app
    app -->|"client-credentials token, cached until expiry,<br/>one fetch shared by concurrent callers"| oauth
    app -->|"one query per page section, every page view"| api
    user -.->|"loaded by every fight page and boss page"| zam
    app -->|"one request per analysis that found something,<br/>carrying a fact sheet with no player in it"| claude
    app -->|"a look at a boss: one long conversation,<br/>with the pulls as files and no name in them<br/>(cmd/dev/look until the page, #123)"| claude
    app -->|"the texts a look needs"| tips
    app -.->|"in debug mode, one folder for each look"| disk
    app -->|"GET /static/{hash}/…<br/>the stylesheet and the script, cached for a year"| user
```

- The binary is the whole deployment. Nothing is persisted, and the cache in front of the
  client is in memory, bounded and gone on restart — so a cold process still pays full
  price for the first look at a pull. It caches the *analysis* this code built, never a
  response body: the API answers `cache-control: no-cache, private`, and the terms forbid
  keeping cached copies of their content longer than that allows. A document the API
  reported errors on is never cached at all.
- The tooltips script is the only third-party code that executes, and it runs with full
  origin privileges in the browser. It constrains any Content-Security-Policy work (#7).
- **The plan for a boss reads many pulls, and only in a job.** It comes from 12 better
  players' kills, or 24 where they start on different bosses, about five points each and
  kept for a day. The rankings they were found on are kept for an hour, so a new kill can
  join the plan the same day. A first open costs about 60 points, or 120, so a `GET` never
  starts it. What a `GET` may ask for is the list of raids, about five points once a day: the
  front page links to the plans by it.
- **The Anthropic API is the only destination this app sends its own content to,** and it is
  asked two different things. Beside a pull it is asked one question — how should these findings
  read? — about an analysis that is already complete, and only when that analysis found
  something. It is optional in the strongest sense: with no `ANTHROPIC_API_KEY` the binary
  starts, says so once, and every finding appears in the analyser's own sentences. A refusal,
  an outage, a rate limit or an answer that fails validation all land on that same page.
  What goes out is a compressed fact sheet built field by field in `internal/coach`; it
  carries no character name, no server, no guild and no report code, and a fail-closed check
  against this fight's own roster runs on the bytes before they leave. The model may reword
  the findings, order them and set one aside with a reason — it cannot add one.
- **On a boss it is the other way round: Claude is the analyst.** `internal/analyst` gives it the
  pulls as files in a workspace of its own and functions of ours to call from its scripts, and
  Claude decides what matters and writes it. What keeps that honest is different too. What a fix
  is worth comes from our code, and an answer with a number our code didn't give is sent back; a
  worth of its own is marked as its estimate, and a guess is called a guess. Names never leave
  `internal/warcraftlogs`, and every file and request is searched for the roster of the player's
  reports before it goes. Nothing runs until somebody asks: today `cmd/dev/look`, the page with #123.
- **The tooltip service** is the one Wowhead offers to other sites, and the one our pages already
  load in the browser. `internal/wowhead` asks it for what a spell or an item does, keeps every
  text for the life of the process, and asks at most once every 400 ms. Wowhead's pages are never
  opened: their robots.txt forbids that to AI agents, and the client follows no redirect. The coach
  for a boss asks it for the texts a look needs, and goes on without a text the service cannot give.
- The wire retries a 429, a 5xx or a network failure, a few attempts with doubling backoff
  and full jitter, never a 4xx or a GraphQL-level error; a 401 drops the cached token and
  goes once more, so a rotated secret is a non-event. Every request says who is calling.
- Credentials and `PORT` arrive from the environment, or from `.env` for local work, and
  never enter the process environment or leave it for anywhere but the OAuth endpoint.
- The process stops gracefully: SIGTERM cancels the root context, the listener closes,
  in-flight requests get eight seconds to finish — inside Cloud Run's ten.

## 2. How the code is organised

One package ships, four a developer runs, and ten they are built from. Solid
arrows are imports and are verified. Not every import is drawn: each binary also builds
the client with `warcraftlogs.New`, and every one of them reads its configuration — those
edges are declared in the diagram source and checked, but left off the picture, because
the labels already say it and the lines would only cross what matters. Dotted arrows are
relations that are not imports, which is what makes them worth drawing — including the
two wires under the client: in the shipped binary it talks to Warcraft Logs; under
`serve-recorded` the replay transport sits beneath the same client and answers from
`testdata/`.

```mermaid
flowchart TB
    %% verified: package graph
    subgraph ships["ships"]
        main["main<br/>credentials → client → web"]
    end
    subgraph dev["cmd/dev — nothing here ships"]
        serve_recorded["serve-recorded<br/>recording → client → web"]
        record["record<br/>the fixture recorder"]
        measure_insight["measure-insight<br/>times the model against a real pull"]
        look["look<br/>looks at a boss from the terminal,<br/>several times if asked"]
    end
    templates[/"internal/web/templates/ and static/<br/>embedded at compile time"/]
    web["internal/web<br/>HTTP layer, routes, templates<br/>middleware, the http.Server and its shutdown"]
    coach["internal/coach<br/>words the findings with a language model<br/>and refuses anything it cannot trace to one"]
    analyst["internal/analyst<br/>the coach for a boss: talks to Claude, offers it functions,<br/>checks what it hands in"]
    boss["internal/boss<br/>the plan for a boss,<br/>from better players' kills"]
    view["internal/view<br/>the drawing model: positions, lanes, paths<br/>against an axis the page chooses"]
    config["internal/config<br/>PORT and credentials, from the environment or .env"]
    fixture["internal/fixture<br/>replay and record transports"]
    warcraftlogs["internal/warcraftlogs<br/>API client + analysis"]
    wowhead["internal/wowhead<br/>what a spell, talent or item does"]
    knowledge["internal/knowledge<br/>per-spec tables: proc auras, cooldowns, cast rules,<br/>talent names generated from Raidbots<br/>one file per spec, imports nothing"]
    api[("Warcraft Logs API")]
    claude_api[("Anthropic Messages API")]
    testdata[/"testdata/<br/>the committed recording"/]
    tooltips[("Wowhead's tooltip service")]
    looks[/"debug logs on disk"/]

    main --> config
    main --> web
    serve_recorded --> web
    serve_recorded -->|"installs the replay<br/>under the client"| fixture
    record -->|"records through"| fixture
    templates -.->|"go:embed"| web
    web -->|"Lookup(spec)"| knowledge
    web -->|"WithWriter, optional"| coach
    measure_insight -->|"times"| coach
    coach --> warcraftlogs
    coach --> knowledge
    web --> warcraftlogs
    web --> view
    web -->|"BuildPlan"| boss
    look --> analyst
    analyst -->|"the sums behind every worth"| boss
    analyst -->|"kills, nights, a pull's events"| warcraftlogs
    analyst -->|"texts"| wowhead
    analyst -->|"the spec's facts, for the instructions"| knowledge
    view --> boss
    view --> warcraftlogs
    boss --> warcraftlogs
    boss -->|"the spec's facts"| knowledge
    warcraftlogs -->|"analyses with"| knowledge
    %% Every binary also builds the client (warcraftlogs.New) and reads its
    %% configuration, and the shipped one builds the writer when it has a key.
    %% Real, verified, and not drawn: the labels say it and the lines would
    %% only cross what matters.
    %% main --> coach
    %% look --> wowhead
    %% look --> warcraftlogs
    %% look --> config
    %% look --> fixture
    %% measure_insight --> knowledge
    %% main --> warcraftlogs
    %% measure_insight --> warcraftlogs
    %% serve_recorded --> warcraftlogs
    %% record --> warcraftlogs
    %% record --> knowledge
    %% serve_recorded --> config
    %% record --> config
    %% measure_insight --> config
    fixture -.->|"WithTransport"| warcraftlogs
    fixture -.->|"serve-recorded reads"| testdata
    fixture -.->|"record writes"| testdata
    warcraftlogs -.->|"the real wire"| api
    coach -.->|"WithTransport"| claude_api
    analyst -.->|"WithTransport"| claude_api
    analyst -.->|"WithDebug: one folder each"| looks
    wowhead -.->|"WithTransport"| tooltips
```

**The analysis carries no geometry.** `internal/warcraftlogs` produces times relative to
the pull and nothing else; `internal/view` draws them against an axis the page chooses
(`Options{LeadIn, Total}`), so the same analysis can be laid out at two scales — two pulls
on one shared axis is what #3 needs. The analysis does not import the view, so "no
position, percentage or path in the domain" is a fact the compiler checks. Every lane on
the page is one `Lane` of `Bar`s packed by one function and drawn by one template block.

**The measuring knows no boss by name.** `internal/boss` says what happened in a set of pulls: when
the big cooldown was pressed and what that lines up with, how long it sat ready, what another plan
would have given in the same pulls, whether a difference is real, and what time spent casting
nothing costs beyond what better players lose. Those sums give no reason and write no sentence;
that is Claude's part, and the same pulls always give the same numbers. Until #124 the package also
still turns better players' kills into a plan with its sentences, the rules the coach replaces;
their thresholds are argued in `docs/decisions/2026-12-16-compare-with-better-players.md`. It does
no I/O and draws nothing, and nothing in it is written for one boss or one season: what a spec
needs to add is a few facts in `internal/knowledge`. `internal/view` positions its times, for the
chart of when better players press.

**The coach is told, not programmed.** Its instructions are Markdown files in `internal/analyst`,
embedded at build time. `COACH_DEBUG=1` writes every look down as it happens: what was sent, what
Claude thinks, each script and what it printed, each call of our functions and the answer, and what
our checks refused. `cmd/dev/look` runs a look without the page, several times if asked, so that a
change to the instructions can be judged against the cases on #100; `-recorded testdata` runs it
over the recording, which costs no points.

**Spec knowledge is data the analysis is handed, not globals it reads.** `internal/knowledge`
holds one `Knowledge` value per authored specialisation — which auras explain a cast, which
abilities are the player's own cooldowns, which spells are judged — and imports nothing
else in the module. The handler looks the player's spec up and passes the value into
`Timeline`; the zero value is a spec nobody has authored, and analyses safely: the
class-agnostic lanes (casts, pauses, phases, boss casts, lust, raid cooldowns) still render,
the spec-shaped ones stay empty, the query asks for no procs or cooldowns, and the page
says so. Adding a spec is one file and one row in the table.

**The six seams**, which is where anything gets substituted:

| Seam | Declared in | What hangs on it |
| --- | --- | --- |
| `logsClient` — the eight methods the handlers and their jobs call | `internal/web/server.go`, by the consumer | `fakeWCL` in tests; `warcraftlogs.Cache` in the shipped binary |
| `writer` — the one method that words findings | `internal/web/server.go`, by the consumer | `*coach.Writer` when there is a key; nil otherwise, and nil is a working page |
| `logs` — what a look needs from Warcraft Logs | `internal/analyst`, by the consumer | `warcraftlogs.Cache`; a `warcraftlogs.Client` over the recording in tests |
| `http.RoundTripper` under the client, via `WithTransport` | `internal/warcraftlogs/client.go` | the recorder and the replay in `internal/fixture` |
| `http.RoundTripper` under the model, via `WithTransport` | `internal/coach/coach.go` and `internal/analyst` | the fake wire in their tests, so the gate needs no key and no network |
| `http.RoundTripper` under the texts, via `WithTransport` | `internal/wowhead` | recorded texts in `internal/wowhead/testdata/` |

The replay sits *under* the client rather than beside it on purpose: a fake client would
hand back whatever it was told, while the replay drives the real client's decoding,
paging and building — the offline page comes from the production path with only the
wire swapped. `cmd/dev/serve-recorded` reads the committed recording in
`testdata/` through that seam; `cmd/dev/record` is how a human makes one. Neither is in
the shipped binary, which has no offline mode. See
`docs/decisions/2026-09-11-recorded-fixtures.md`.

The model's seam is the same shape and is there for the same reason, but nothing is
recorded through it yet: the two committed recordings both produce zero findings, so a
replayed model would have nothing to have worded. The coach tests drive a fake wire
instead, which is why the whole gate passes with no `ANTHROPIC_API_KEY` and no network.
`internal/analyst`'s tests drive a fake Claude the same way, which plays scripted answers as
an event stream — calls of our functions, a refused hand-in, a cut-off, a refusal, a broken
connection — over the real client reading the recording.
`cmd/dev/measure-insight` is what a human with a key runs against a real pull to time it.

**Inside `internal/warcraftlogs`**, one file per concern. `FightDetail` and `Timeline` are
each split into a `fetchX` method on `*Client` that does I/O and a pure `buildX` from the
decoded response; `Report` is deliberately not, being one query and a nil check. `timeline.go` is by a wide margin the largest file — cast pairing,
aura and cooldown windows, phases — and its doc comments carry the reasoning behind each
heuristic. Read them before changing a builder.

`BossPull` is one player's pull of a boss with what comparing pulls needs, made by the same
builders as a page's `Timeline`. It is the only type in which other players' pulls leave the
package, beside `Peer`, and like `Peer` it has no field that could name one.

`Nights` finds a player's latest nights on a boss, starting from one report: it searches for
the character behind that report's player, looks into the other reports of the same raid zone
an evening at a time, and counts a pull that two raiders logged once. `NightPulls` reads one
night's pulls into `BossPull`s, all of its events at once. Finished pulls are cached one by
one, so when a report grows only its new pulls are read. No page uses either yet; that is #105.

**Lookups** go into one pull further than a `BossPull` does: what hit the player, what was on whom,
where everybody stood, what each spell did, what the raid did, gear and talents. Raiders are named by
class there and nowhere by name. A pull is found again by a `PullRef`, which other packages can keep
and hand back but not read.

## 3. What happens on a fight page request

The one path that exercises everything. `Report` (the index page) is the same shape with
one query and no build step.

```mermaid
sequenceDiagram
    actor B as Browser
    participant S as internal/web
    participant C as warcraftlogs.Client
    participant T as transport
    participant W as Warcraft Logs
    participant F as testdata/

    Note over S,F: the binary picks the transport once, at startup:<br/>the shipped one uses the real wire · cmd/dev/serve-recorded installs the replay

    B->>S: GET /report/{code}/fight/{id}?player={actor}
    S->>S: middleware: request id, headers, access line, recovery, 60s deadline
    S->>S: ParseReportCode, Atoi — 400 before any API call
    S->>C: FightDetail(code, id)
    C->>T: Fight {code, id}
    alt shipped binary
        T->>W: POST /api/v2/client
    else serve-recorded
        T->>F: read fight-{id}.json
    end
    C->>C: buildFightDetail — roster, tables, deaths, rankings
    alt player resolves to an actor in this fight
        S->>S: knowledge.Lookup(player.SpecID()) — zero tables for an unauthored spec
        S->>C: Timeline(code, fight, actor, knowledge)
        C->>T: MasterData {code} — report-scoped, once per report when #2 caches
        T->>W: POST /api/v2/client
        C->>T: Timeline {code, id, source, start, end, filters…} — proc and cooldown filters only when the spec has tables
        alt shipped binary
            T->>W: POST /api/v2/client
        else serve-recorded
            T->>F: read timeline-{id}-{source}-{start}.json
        end
        loop casts.nextPageTimestamp != null, bounded
            C->>T: CastPage {…, start: cursor} — same wire
        end
        C->>C: buildTimeline — times, no positions
        S->>S: view.Layout — positions against this pull's axis
    end
    S->>B: fight.html — 200 even when Timeline failed (stats render, with a notice)
```

**The analysis runs as a background job.** The coaching view's `GET` only ever renders —
it starts nothing, spends nothing beyond the fight it draws, and is therefore safe to poll
and safe for a crawler; the `POST` starts the work and redirects back. That split is what
`http.CrossOriginProtection` rests on, and the standard library says so: a protection that
allows every safe method is only sound if safe methods change nothing.

The registry lives in `internal/web` and is keyed on `warcraftlogs.Subject` plus a digest
of the spec's knowledge tables, so a refresh, a second browser and a second tab all attach
to one run rather than starting three. **Its context comes from a process-lifetime root
made in `New`, never from a request** — `net/http` cancels an incoming request's context
when `ServeHTTP` returns, so a job given one would die with the response still on the wire.
That is the ceiling this exists to raise: the request deadline is a minute, and the model
that words the findings takes longer than that on its own. Shutdown drains it after
`srv.Shutdown`, inside the *same* eight-second budget rather than a second one.

**The plan for a boss is a job of the same kind, in a registry of its own.** The registry is
generic over what names the work and what it produces, and the two share one set of slots,
because the upstream they are polite to is one. A plan's key is the boss, the difficulty, the
spec and the digest of its tables, all of it in the URL or in memory. The job reads twelve
kills, then twice as many if those start on different bosses, and heroic ones if Mythic has
too few. A job that failed is run again when somebody asks; one that finished is not.

```mermaid
sequenceDiagram
    actor B as Browser
    participant S as internal/web
    participant J as job
    participant C as warcraftlogs.Cache
    participant P as internal/boss

    B->>S: POST /boss/{encounter}/{difficulty}/{class}/{spec}
    S->>J: start, or join the run already going
    S->>B: 303 back to the same URL
    J->>C: Kills(boss, spec): kept for a day, shared by everyone
    J->>P: BuildPlan(kills, facts)
    loop until done
        B->>S: GET, Accept: application/json, answered from the registry
    end
    B->>S: GET: boss.html, the plan positioned by view.LayoutPlan
```

**A look at a boss** runs from `cmd/dev/look` until #123 puts it on the page, where it will be a
job of the same kind. It may take half an hour, and at most 120 requests.

```mermaid
sequenceDiagram
    participant D as cmd/dev/look
    participant A as internal/analyst
    participant C as warcraftlogs.Cache
    participant M as Claude

    D->>A: NewLook(ask), Run
    A->>C: Kills; for the player's pulls Nights, NightPulls, and who was in their reports
    A->>M: instructions, functions, the pulls as files, each searched for the roster first
    loop until it hands in
        M->>A: its script calls a function of ours
        A->>C: only for events nobody has read yet
        A->>M: the answer
    end
    M->>A: hand_in, checked, and sent back with the reason if something is wrong
    A->>D: the answer, its pictures, what it cost
```

**The analysis ends by asking the model to word what it found**, and only if it found
something. Nothing about that step may fail the job: the findings are computed and true
before the model is asked, so a refusal, an outage, a rate limit, a key the API rejects,
or an answer that does not survive validation all produce the same page with the
analyser's own sentences on it and one notice saying why. A pull with no findings never
reaches the model at all — which is the common case, and also the case where a model with
nothing to do would be most tempted to find something.

Polling is answered from the registry alone, addressed by what the URL already carries. The
full key needs the player's spec and that spec's table digest, and finding those means
fetching the fight — seven points of a shared hourly budget, every second, for an answer
already in memory.

**The pull has two views, not one page.** `GET …/fight/{id}` draws the timeline;
`GET …/fight/{id}/analysis` is the coaching view #2 fills in. Both are rendered by one
handler preamble (`pullPage`) that validates the route, fetches the fight and resolves
the player, so the two cannot drift into answering the same bad request differently, and
a shared `viewtabs` partial links them as ordinary links carrying the selected player.
The analysis view fetches the same `Timeline` the timeline view does, and computes
`Findings` over it: the rules are arithmetic on the player's own casts, so the page needs
exactly the analysis it is named for. It draws none of it — a finding carries a
`time.Duration` and links into the timeline view by turning that into `#t=<ms>`, which
`timeline.js` parses. Both views therefore pay for one `Timeline` each, which is what
#2's cache is for.

- The page degrades rather than fails: a `Timeline` error is logged with what the API
  said, the stats render without it, and a notice says so where the timeline would be.
  A failure that stops the page is classified once into a status and a fixed sentence
  (`docs/decisions/2026-09-11-error-taxonomy.md`); upstream text never reaches a page.
- Every request gets an id (`X-Request-Id` on the response) and one access line keyed by
  the route pattern, with status, duration and where the points budget stands. A panic is a
  500 and one ERROR line with that id; a client that went away is INFO, not an error.
- Every request has a one-minute deadline, the first end-to-end bound; the client's own
  30s timeout is per call and the cast paging multiplies it. Every response carries
  `nosniff`, `DENY` framing and a strict referrer policy. The CSP hook exists; its
  content is #7's, and so is whether responses get compressed.
- A `*Timeline` from the client carries no positions; the page lays it out. The reverse
  was true until #17 and a test pinned it; the boundary is now the compiler's.
- The two binaries are one code path with a different transport underneath. Everything
  from the client up — queries, paging, `build`, `view.Layout`, the template — is identical,
  which is what makes the offline page trustworthy. The recorder is the third transport:
  the real wire, with a copy kept of every response.

## Keeping this true

**Read this first, then the code.** If the code and this document disagree, do not
decide which one is wrong: raise it with the owner, with both versions side by side, and
wait. A drift can mean the document rotted, or that the code took a turn nobody agreed
to — and only the owner knows which.

**Structural changes are argued to the owner before they are built**, not presented as a
finished pull request. Structural means: a new package; a new edge between packages; a
new external system or third-party script; a new entry point (a binary, a route); a
changed seam. Adding a function or a type inside a package is not structural and needs
no check-in — only the diagram edit, if any.

**The package view is tested.** `architecture_test.go` reads the flowchart marked
`%% verified: package graph`, takes its solid `-->` edges, and compares them with the
import graph `go/build` reports for every package in the module. A package or import
edge missing from the diagram fails the gate; so does an edge the code no longer has.
Node ids are the last path segment of the package (`config`, `fixture`) with hyphens as
underscores (`serve_recorded`), and `main` for the root. An edge written in a `%%` comment is verified like a drawn one and not rendered —
the escape hatch for an edge that would only add crossings, used for the three binaries'
imports of the client and its configuration. Dotted edges (`-.->`) are not checked,
which is what they are for.

**The other two views are prose-maintained.** The pull request template asks whether this
document was updated or the change was not structural; answer it honestly. There is no
mechanism that can tell a sequence diagram is stale, only a reader who notices.
