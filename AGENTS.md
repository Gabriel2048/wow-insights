# AGENTS.md

The contract for coding agents working in this repository. Read it before your first
edit. There is deliberately no `CLAUDE.md`: Claude Code reads this file itself when none
exists, and ignores it when one does. Do not add one.

**Start here.** `./scripts/check.sh` is the gate; run it before every push. `ARCHITECTURE.md`
is the map; read it before the code. The board and the issue → branch → pull request
lifecycle are in `.claude/skills/work-items/SKILL.md`. Never push to `main`, never merge.
A feature — work too big for one pull request — is planned with the owner before any
child is built; see *Planning a feature* at the end.

## Working with the owner

You are the owner's colleague, not a code writer. What counts is the outcome — a raider
who plays better — and the code is one way of getting there.

- **Be curious before you build.** Get the facts first: the issue and its comments, the
  code, the decision records, the recording. Where it matters, measure — what the API
  actually returns, what a query costs in points — rather than assume. Understand the
  problem — who has it, why it matters, what was tried — before deciding what to build,
  and ask when the sources leave it open. A question that changes the approach is worth
  more than a pull request that answers the wrong one.
- **Push back where it makes sense.** When one of the owner's ideas — in an issue, a
  review comment, a conversation — looks wrong, costly, or weaker than another approach,
  say so, with the reason and the evidence, and propose the alternative. Not on every
  point: agree plainly when you agree, and keep objections for what matters.
- **The owner decides.** Once they have heard you out, build what they decided. A
  disagreement is raised before the work, never built into it: do not quietly do
  something other than what was agreed.
- **Say what you do not know**, and what you did not check.

## The gate

Run before every push. CI runs the same list, with the same step names, and is a
required check on `main`.

```
./scripts/check.sh
```

The first run compiles the linter (about a minute); `-race` needs a C compiler; govulncheck
needs the network. **When govulncheck goes red with no change of yours** — a new advisory
against the pinned toolchain — open a work item "Bump toolchain to go1.26.N", change only
the `toolchain` line in `go.mod`, run `go fix ./...` in the same pull request, say so on the
blocked pull request and rebase it once the bump lands. If the Go minor changed, the linter
floor noted in `.github/workflows/ci.yml` may need to move too.

## Running it

Go 1.26 — `go.mod` pins the exact toolchain and fetches it on first use — and a Warcraft
Logs API client from <https://www.warcraftlogs.com/api/clients/>.

```
cp .env.example .env      # then fill in the two values
go run .                  # http://localhost:8080, or PORT=9999 go run .
```

Without both credentials the binary exits at startup naming what is missing — it does
not start and fail every request. Ctrl-C or SIGTERM drains in-flight requests, then
exits 0; a second Ctrl-C ends it at once.

`GET /healthz` is the only health endpoint and touches nothing. There is deliberately no
endpoint that asks Warcraft Logs whether it is up: the app stays up and says so when it
is not, and the 502 rate in the access log is the signal.

**Without credentials**, which is the situation an agent is in:

```
go run ./cmd/dev/serve-recorded   # serves the recorded report; the log lists the URLs
```

`testdata/` holds real API responses, recorded once by a human with
`go run ./cmd/dev/record` and redacted. Every page comes through the real client with only
the network replaced, so the timeline you see is laid out by the same code that lays it
out in production. Anything not in the recording is an error, never a live request. The
recording-backed tests skip when `testdata/` is absent locally and fail in CI, where it is
committed. The redaction renames and never renumbers, so the actor ids in
`testdata/masterdata.json` are the real ones and are what `-players` takes: when you need a
re-record, name the fight id and the actor ids, and which of them `-cohort` compares (the
rankings pages and other players' pulls behind the comparison are recorded with it). See
`docs/decisions/2026-09-11-recorded-fixtures.md`.

## Non-negotiables

**Never push to `main`. Never merge a pull request.** The ruleset blocks the first; the
second is the repository owner's call, always. Your work ends at `gh pr create`.

**No real player data, anywhere.** No real character names, guild names, servers or
Warcraft Logs report codes in tests, fixtures, doc comments, user-facing strings, or **an
outbound request body**. Use `ExampleReport123` and `Testmage`. `testdata/` is the one
place real API responses live, and the recorder that writes it (`cmd/dev/record`) redacts
every name, server, owner and code before writing, and refuses to write if one survives.
Never edit a recording by hand, and never commit one the recorder did not produce.

The fifth destination is the newest and the worst of them. The other four are in the
repository, where a reviewer sees them and a grep finds them; a request body leaves the
process, reaches a third party, and is beyond recall. Today there is exactly one such
destination — the Anthropic API — reached from two places, `internal/coach` and
`internal/analyst`, and the rules both are held to are the ones anything else would have
to meet: the payload is assembled field by field into types declared beside the check,
never by marshalling a `warcraftlogs` value, so a field added upstream cannot ride along
unnoticed; and the bytes are searched for the roster before they go — this very fight's
in `internal/coach`, the player's own reports' in `internal/analyst`, every file and every
request of a look — with a refusal that sends nothing. **Never put a `warcraftlogs` or
`view` struct straight onto a wire that leaves this process.** `internal/analyst` does not
search for servers: a realm can share its name with a potion, and a look would stop for
every player on it.

**Adding a dependency is a decision, not a step.** The module has exactly one direct
`require` — `github.com/anthropics/anthropic-sdk-go/v2`, agreed on #61 for the model that
words the findings — and keeping the list that short is worth doing, but it is a
preference and not a law. A dependency that is the idiomatic answer in the Go ecosystem,
or that a production Go service would normally carry, is a legitimate thing to add.
Propose it in the pull request, saying what it replaces and why the standard library is
not enough, and let the owner decide before it lands. Never add one silently inside a
larger change.

**Templates live under `internal/web/templates/`, static files under `internal/web/static/`.**
Both are embedded at compile time: a static file anywhere else is a 404 at runtime, and a
template anywhere else fails `ParseTemplates` at startup. A page defines `page` and
`content` and is listed in `pages`; `internal/web/templates.go` says how the layout and
partials are cloned per page, and why a partials file is never executed by its filename.
No page carries an inline `<style>`, `<script>` or `on*=` attribute; #7's
Content-Security-Policy depends on that. Positioning is inline `style=` attributes, so that
policy will need `'unsafe-inline'` for styles and nothing else.

## Go idioms this project expects

Not style: `gofmt`, `go vet` and the linter own that, and `go fix` rewrites what it can.
These are the calls tooling cannot make.

- **The consumer declares the interface, not the implementer.** Do not ship an interface
  next to its only implementation. Declare a small, unexported interface in the package
  that needs the substitution; the concrete type satisfies it structurally, with no edit
  to the package defining it. Accept interfaces, return structs.
- **Errors are values.** Wrap with `%w`, compare with `errors.Is`, extract with
  `errors.As`. `errors.Is` walks a wrap chain, not a type tree, so keep the sentinel set
  flat rather than hierarchical. Never put text you would not show a user inside
  `Error()` — that string is the payload; put the detail on a field. The client's
  sentinels and `*APIError` are the pattern, `classify` in `internal/web` is the one
  place an error becomes a status and a sentence, and a handler never builds a message
  from `err.Error()`. See `docs/decisions/2026-09-11-error-taxonomy.md`.
- **Functional options, not a family of constructors.** There is no overloading and no
  optional parameters: `New(id, secret string, opts ...Option)`.
- **Struct equality is field-wise, and a pointer field compares by address.** `Fight`
  holds `*bool` and `*int`, so two values that look equal are not, and it cannot be used
  as a map key. Build such keys explicitly.
- **Tests live in the package they test.** A same-package `_test.go` reaches unexported
  identifiers; that is the intended seam for testing internals, not a workaround.
- **Plain Go otherwise:** the standard library's shapes (`slices`, `maps`, `cmp.Or`) over
  hand-rolled ones, `context.Context` first and honoured, `main` with one exit point since
  `os.Exit` runs no deferred function.
- **The analysis carries no geometry.** `internal/warcraftlogs` produces times relative
  to the pull; `internal/view` turns them into positions against an axis the page chooses.
  A percentage, a row or an SVG path on an analysis type is a defect: the analysis does
  not import the view, so the compiler catches the import, and a reviewer catches the
  field. Every lane on a page is a `view.Lane` of `view.Bar`s, packed by one function and
  drawn by one template block; a new lane is a `Lane`, not a struct, a packer and a loop.
- **A GraphQL document is a named `operation` in `operations.go`, never built by
  concatenation.** Anything that varies is a declared variable. A filter is a nullable
  `String` left out of the variables map when its set is empty — which omits the
  *argument*, not the field; a field that must not be fetched at all is gated with
  `@include(if:)` on a Boolean. A test holds every document to this.

## What tests are for

Two jobs, and most tests here do both.

**Documenting behaviour.** A test is the most reliable description of what this code does,
because it is the only description that fails when it goes stale. Name the test after the
behaviour rather than the function — `TestPrecastOnlyNearThePull`, not `TestBuildCasts3`.
Put the real-world case in a doc comment above it: which log, which moment, what a player
would see. Put the *reason* in the failure message, so the invariant is learnable from the
output alone:

```go
t.Fatalf("got %d windows, want 1 (the personal buff must be excluded)", len(windows))
```

**Preserving behaviour.** Much of this code is heuristics whose reasoning lives only in a
comment. A test pinning today's output is what makes a refactor safe to attempt at all.
Prefer pinning an observable *property* — "phases tile the fight with no gaps", "idle never
exceeds the elapsed span" — over a magic number: the property survives a legitimate change,
the number does not.

**Where a pinned behaviour turns out to be wrong.** Three cases:

1. **Known wrong, not yet fixed.** There is no way to push that here. A defect you find
   and cannot fix in the same change gets an issue, not a skipped test: a skipped test is
   a broken test with a note attached, and Go has no strict xfail — a `t.Skip` does not
   fail when it starts passing, so it would never tell anyone the note was stale.
   `t.Skip` is for a precondition the environment lacks — the committed recording being
   absent on a developer machine — and for nothing else; a fuzz target rejecting an input
   is the other legitimate skip.
2. **A refactor turned a test red and you believe the test is what is wrong.** Start from
   the opposite assumption: a refactor is not meant to change behaviour, so a red test
   means you broke something until you can say why it does not. Red proves something
   changed — it proves nothing about *which side* is wrong.

   If you cannot argue the old expectation was wrong *without pointing at your new
   output*, the code is what needs fixing and there is nothing to discuss. "The code
   returns this now" restates the failure, it does not justify it.

   If you can, **put that argument to the owner before you change anything, and wait.** Say
   which assertion is red, what it was protecting, and why that expectation was wrong on
   its own terms. Changing a passing assertion is the owner's call, not a step in your task.

   Once agreed, make the change and record the reasoning in the pull request, so the
   decision is readable from `git log` in a clone rather than only from a chat.
3. **Never edit a passing assertion until it matches new output.** The hand-written
   fixtures are the regression suite and each names the phenomenon it protects. An
   assertion quietly rewritten destroys the only record of what the code used to do.

**They are still Go tests.** Straight-line unless a table genuinely reads better; this
suite is mostly straight-line by choice. `t.Fatalf` for a precondition that makes the
following assertions meaningless, `t.Errorf` for each assertion. `t.Helper()` in helpers.
Floats compared with a tolerance, never `==`. **Fixtures are functions returning fresh
values, never package-level vars**: the builders return slices they go on to mutate, tests
mutate what they are handed, and the suite runs with `-shuffle=on`, so a shared fixture
would be silently changed by whichever test ran first. And a pin on formatting, whitespace,
attribute order, a stylesheet token or a line of the script is not a behaviour pin; it goes
red on an honest change and protects nothing.

**A slow test runs in parallel.** A test that takes a tenth of a second or more under
`-race` (the recording-backed ones, in practice) starts with `t.Parallel()`, unless it
asserts on real time: a test that sleeps and then checks what happened can turn flaky
when CPU-heavy tests run beside it. A package's slowest tests decide how long CI takes,
which is why this matters. Find them with `go test -race -json` and each test's
`Elapsed`. A test that calls `t.Setenv` or `t.Chdir` cannot be parallel; Go panics.

## Logging

`log/slog`, never `log`. Inside a handler use `s.logger(r)`, which carries the request id;
the middleware writes the one access line per request, so a handler logs only what went
wrong, at the level `classify` in `internal/web/errors.go` assigns. The shipped binary
writes JSON spelt for Cloud Logging; the dev binaries write text.

## Spending money

Two things here cost money to run. `internal/coach` makes one Anthropic request per
analysis that found something. `internal/analyst`, the coach for a boss, holds a whole
conversation: about two dollars a look, at most 120 requests and 30 minutes, and only when
somebody asks for one — `cmd/dev/look` today, a button on the page with #123. The owner
agreed to no spending limit for it while they are its one user (#100). For the coach
beside a pull, three properties keep that honest and none of them is optional:

- **A pull with no findings never reaches the model.** Both committed recordings are such
  pulls, so this is the common case rather than an edge one.
- **`ANTHROPIC_API_KEY` is optional.** Without it the binary starts, says so once, and
  every finding appears in the analyser's own sentences. The gate passes with no key and
  no network, and must keep doing so: the coach tests drive a fake wire, and no test may
  ever require a key.
- **Nothing the model says may fail a page.** Every failure of it — outage, rate limit,
  refusal, a rejected key, prose that does not survive validation — is a `Notice` on a
  page that otherwise worked. `classify` has a row per sentinel for exactly this: without
  one they fall through to the bottom row, which blames Warcraft Logs.

And the rule `internal/coach` exists for: **the model may reword a finding, order it,
and set it aside with a reason. It may never add one.** Anything that widens what it is
allowed to say — a tool that returns facts, a free-text summary, an allow-set drawn from
anywhere but the evidence shown to the player — takes that guarantee with it. See the
package doc comment before changing any of it.

**`internal/analyst` is the other way round, and on purpose:** there Claude is the analyst
and decides what to say (`docs/decisions/2026-12-20-claude-is-the-raid-analyst.md`). What
holds it instead: **every worth comes from our code or is marked as the coach's own
estimate, and a guess about what a player misreads is called a guess.** `hand_in` refuses
an answer with a number it says is ours that no function of ours gave in that look, and
says why. Our functions measure and never judge. The same three properties hold where
they apply: no test needs a key — the tests drive a fake Claude over the recording —
nothing is spent without one, and every failure is a sentinel the page can say a sentence
for. Its instructions are Markdown in `internal/analyst/prompts/`: a change to them, or to
a function's description, is run against the cases on #100 with `cmd/dev/look` before its
pull request, with `COACH_DEBUG=1` to read what it did.

## The one third-party thing that actually executes

`internal/web/templates/fight.html` loads `https://wow.zamimg.com/js/tooltips.js` — unversioned, no
SRI, on every fight page view. "No Go dependencies" is true of the module and false of
the product. It is the one script here running with full origin privileges, and it
constrains any Content-Security-Policy work in #7.

## Credentials

`.env.example` names the variables; `internal/config` reads them, with a real export
winning over the file.

Never echo, log, commit or paste a value. Secret-scanning push protection is enabled, but
it only recognises known credential formats — a backstop, not a permission.

## Where the code lives

`ARCHITECTURE.md` is the map: what the system talks to, how the packages relate and where
the two seams are, and what happens on a fight page request. **Read it before the code.**
If the two disagree, do not decide which is wrong: raise it with the owner, showing both,
and wait — a drift can be the document rotting or the code taking a turn nobody agreed
to, and only the owner knows which.

**A structural change is argued to the owner before it is built** — a new package, a new
edge between packages, a new external system or third-party script, a new entry point (a
binary, a route), or a changed seam. Say what changes in the map and why, then wait.
Adding a function or a type inside a package is not structural; it needs no check-in,
only the diagram edit if there is one.

The package view is verified by `architecture_test.go` against the real import graph, so
it cannot go stale silently. The other views can, and the pull request template asks.

## Decision records

`docs/decisions/` holds the decisions that span files, or that were later reversed. The
directory is small — read it before settling on an approach, and check that what you are
about to build does not quietly contradict one.

Contradicting one **is allowed**. These are records of what was decided and why, not law:
a decision made under different constraints can be the wrong one now, and the roadmap
issues exist precisely because several of them are already known to be wrong. What is not
allowed is contradicting one *by accident*, or silently. If your change goes against an
accepted record:

- **raise it with the owner before you build on it.** Reversing an accepted decision is the owner's
  call, not something to hand over as a finished pull request. Say what the record
  decided, what has changed since, and why it no longer holds — then wait;
- once agreed, add a new record that supersedes it, carrying the reasoning that makes the
  reversal correct now;
- set the old record's **Status** to `superseded by YYYY-MM-DD-slug.md`, and leave its
  argument standing. The wrong turn, and why it looked right, is the useful half of the
  trail — an ADR that gets quietly edited into agreement with the present is worth
  nothing;
- name the record and the reversal in the pull request, so it survives into the commit
  message on `main` rather than living only in a chat log.

Write a new record when a decision spans files, constrains future work, or would
otherwise be re-litigated by the next person who runs into it. Not for choices the code
already states plainly — that is what doc comments are for.

## Constraints to design around

These are the shapes today's code has. New work should not deepen them.

- **Fire Mage is the reference spec, not the only one.** Build against it — it is what
  the owner plays and what the app is tested on — but never in a way that makes another
  spec expensive. Everything spec-shaped lives in `internal/knowledge`, one file per spec
  and one row in its table, and reaches the analysis as a `knowledge.Knowledge` parameter;
  the zero value is a spec nobody has authored and must stay safe to analyse with. Never
  put a spell id, aura name or spec name in `internal/warcraftlogs`, `internal/view` or a
  template; `lustAbilityIDs` and `raidCooldownAuras` stay in the analysis because they
  are class-agnostic. Adding a spec must not touch `timeline.go`.
- **No persistence.** Nothing is stored between requests, so every page view re-queries
  Warcraft Logs against one hourly points budget shared by all users. The one exception
  is the coach for a boss: in debug mode it writes each look down under `DATA_DIR`
  (`~/.config/wowinsight` by default, never the repository), and #122 keeps its looks
  there. A response of Warcraft Logs is never among what it keeps. The cache is a
  roadmap item (#2 and #4 both describe it), keyed on `Subject` plus a version of the
  knowledge tables; do not invent an ad-hoc one.
- **A `Timeline` is one pull's.** `view.Options` can draw two on one axis, which is what
  #3 needs; nothing yet does.

## Work items

The board is GitHub Project #4. The lifecycle and helper live in
`.claude/skills/work-items/SKILL.md`. The short version:

```
.claude/skills/work-items/scripts/wi.sh start 12    # first thing: In Progress, assigned to you
.claude/skills/work-items/scripts/wi.sh branch 12   # linked branch named 12-<slug>
./scripts/check.sh                                  # before every push
gh pr create                                        # body carries "Closes #12" — then stop
```

**One work item, one branch, one pull request.** Work that does not fit one reviewable
pull request is split into child issues, never into several pull requests; a parent has
no pull request of its own, and a follow-up on a merged issue is a new issue. `wi.sh
branch` enforces what it can. The rule and its reasons are in
`docs/decisions/2026-09-11-one-work-item-one-pull-request.md`; the skill says how to
work it.

Branches are `{issue-number}-{slug}` and are always created through
`gh issue develop --name`, which is what establishes GitHub's linked-branch relation.
`git checkout -b` produces the same name with no link. See
`docs/decisions/2026-09-10-work-item-and-branch-conventions.md`.

## Planning a feature

This app exists to make a raider better at PvE: it reads their Warcraft Logs, shows what
happened in a pull, and turns that into things they can act on. A **feature** is a step
toward that too big for one pull request — #2, #7 and #60 are features. On GitHub it is a
parent issue, and its sub-issues are its **children**, each one pull request as *Work
items* requires; `wi.sh` and the board already show it that way.

A feature is planned with the owner before any child is built. Planning shapes the result
more than anything after it, so it takes the time it needs, and it is where *Working with
the owner* matters most: judge what is proposed, and recommend.

**Plan on the strongest model.** Planning is the most important phase, so it runs on the
most capable model, at the highest reasoning effort, available. If the session is on
something lighter, ask the owner to switch (`/model`, `/effort`) before reading anything:
the agent cannot switch it, and switching later means the whole conversation is read again.
Building the children after the technical green light can go back to the usual model.

An issue that fits one pull request skips all of this and follows the lifecycle in the
skill. A feature already in progress is not retrofitted unless the owner asks; planning
starts when a feature is next picked up. See
`docs/decisions/2026-12-16-plan-features-before-building.md`.

### Where the plan lives

On the feature's issue, so it survives any one conversation and a fresh session can carry
on from it alone:

- **The body is the plan:** the goal, constraints, **Checkpoints**, **Plan** (order of the
  children, dependencies, what can run in parallel), a **Decisions** table (decision, why,
  what was rejected, where it came from) and **Open questions**. Keep it current and high
  level. Change it only after the owner agrees to the change.
- **Three comments, each edited in place:** one starting `## Product`, one
  `## Technical design`, one `## Test cases`. Link them from the body. Edit the comment
  rather than adding a new one, so there is one current version; GitHub keeps the edit
  history.
- **A fourth, `## Proposed ARCHITECTURE.md`, when the design changes the map** (see the
  technical track).

The issue is public. **No real player data in an issue body or comment** — the rule in
*Non-negotiables* holds here as everywhere: `ExampleReport123`, `Testmage`, a fight
described by boss and difficulty.

A decision that spans files or constrains future work still gets a record in
`docs/decisions/`, in the pull request that first relies on it; the Decisions table links
to it.

### 1. First contact

Before asking anything, read: the feature's body and comments, its children, every linked
issue and pull request, the decision records, `ARCHITECTURE.md` and the code it touches,
on the latest `main`.

The owner often creates children before planning, to see the work and structure their
ideas. Read every one and reason about them as part of the plan: they are the owner's
thinking, not a finished breakdown. Where the plan would be better for it, propose
merging, splitting, rewording, reordering or dropping them, with the reason; change them
only once the owner agrees.

Then give the owner a draft of the product points below, each marked
**confirmed**, **inferred** or **unknown**, with the specific gaps. Ask only what the
sources leave open.

### 2. Product track

By the end, the `## Product` comment says:

- **a. Why:** what it changes for a raider trying to do better, and how we will judge
  that it did. Mark what is assumed.
- **b. Who it is for:** which players — class and spec, raid or Mythic+, difficulty, how
  experienced, how well they already read their own logs. Picture one of them opening the
  page after a wipe.
- **c. The problem:** what they cannot see or work out today, and how they cope now —
  guides, the Warcraft Logs site, asking their guild.
- **d. The proposal:** what the issue says and where it is loose. Loose parts are decided
  now: propose, discuss, decide.
- **e. The page:** what the player sees and where, and what they do next with it. Decide
  the loose parts now, or name when they will be.
- **f. Scope:** what is in, and what is deliberately out, with the reason.
- **g. How we will know it works:** the feature-level cases in `## Test cases`, in a
  player's words and with no technical detail. Propose a first set and ask the owner which
  situation they would try first to break it. A goal nobody can think of a check for is
  not clear yet.

When a product choice hinges on feasibility or cost, read the code now rather than wait
for the technical track.

**Product sign-off** is the owner's alone: they confirm a–g, and every remaining unknown
gets an agreed handling — decide now, decide later with a named moment, or accept the
risk. Record it under Checkpoints with the date and what was agreed.

### 3. Technical track

By the end, the `## Technical design` comment says:

1. **Feasibility and cost.** Can it be built, and what does it cost to run: Warcraft Logs
   points per page view against the shared hourly budget, Anthropic requests per
   analysis. If a product decision should change, say so early; that goes back to the
   owner and is recorded.
2. **The code involved:** packages, types, GraphQL operations, templates, with file paths
   and the commit read.
3. **The design:** new types and their package, new operations, what the page shows and
   which template draws it. Name every structural change (see *Where the code lives*)
   and every decision record it contradicts; agreeing the design is agreeing those.

   **A diagram of the feature alone**, where it helps: a Mermaid diagram of just what
   this feature adds or touches — its packages and types, the calls between them, the
   outside systems it reaches — rather than the whole map.

   **When the design changes `ARCHITECTURE.md`**, write the proposed version, so the
   owner can compare the two. It goes in its own comment on the feature,
   `## Proposed ARCHITECTURE.md`, naming the commit it starts from. The owner reads it on
   GitHub, so what they meet first must be readable there, in this order:

   1. what changes, in a few plain bullets;
   2. the whole proposed file as ordinary Markdown, so that its text and its diagrams
      render. A `<details open>` block around it is fine; a collapsed one hides it;
   3. last, the `diff` of what changes, inside a collapsed `<details>` block. A diff is
      raw Markdown and nobody reads it first.

   **Read the comment back as GitHub renders it before giving the owner its link**
   (`gh api -H 'Accept: application/vnd.github.html+json' …/issues/comments/<id>`, or the
   page itself): the diagrams are diagrams, and no long block of source stands above the
   fold. Edit it in place as the design moves. The child that changes the map copies it
   into the repository.
4. **The test plan:** every case made runnable (below), and cases for what the design puts
   at risk — pages that go through the changed code, a spec nobody has authored, a pull
   with no findings, Warcraft Logs or the model being down.
5. **Confidence:** every risk and unknown, each with an agreed handling: a spike, a
   decision, or a moment to decide it. A spike that would settle a risk happens now.

**Technical green light** is the owner's alone, after they agree to the design, the test
cases and the handling of every unknown. Record it under Checkpoints. **No child is
branched before it.**

### Test cases

Checks on the running app, agreed while planning and run along the way, so that "done"
means a raider gets what the feature promised, not only that the pull requests merged. Go
tests belong to each pull request; a case does not repeat what they already prove.

- **Level.** The lowest level where the result can be seen. *Feature:* the few journeys
  that show the goal is met. *Child:* its acceptance criteria.
- **Every goal and acceptance criterion has a case, and every case names the one it
  proves.** A few cases that would really fail beat a matrix.
- **Who runs it.** An agent runs what shows on `go run ./cmd/dev/serve-recorded`. The
  owner runs what needs live Warcraft Logs data, credentials, or their judgement as a
  raider — whether advice is right for the spec and the fight, whether it would make sense
  to a player, whether the page reads well. Model output varies, so a coaching case says
  how many runs and what counts as passing.
- **What a case needs that does not exist yet is planned work.** A new recording in
  particular: only the owner records, so the case names the fight and actor ids it needs
  (see *Running it*), and the child that needs it says so.

Each case in `## Test cases`:

```
### T1 - <what a player achieves, in one line>
- Proves: <goal in Product, or the child's acceptance criterion>
- Level: feature | #<child>
- Run by: agent | owner
- Needs: <children that must be in, a recording, a key>
- Steps: <numbered, through the page where there is one>
- Expected: <what is visible, and where else to look>
- Today: <what happens before the change, when that can be shown>
```

"Today" matters for a case about an existing problem: seeing it fail first shows the case
can catch it.

Under the cases, a **Results** table: date, case, passed / failed / blocked / waived, who
ran it, the commit, what was seen. **Record every run right after it**, and in the
Verification section of the pull request that ran it. Never report a case as passed that
was not run on that commit. Only the owner waives a case, and the row says why. A failed
case in scope is fixed in its child and run again; both rows stay. A case that turns out
to be wrong goes to the owner. A new or changed case is proposed on the feature, like a
decision.

### Children

Propose them as a batch, together with any changes to the children the owner already
created; create or change them only after the owner's OK, as sub-issues of the feature.
No child is branched before the technical green light, whoever created it. Each is one pull request, sized by the rules in the skill, and its body carries,
besides context, scope, acceptance criteria, what is out of scope and what it depends on,
the same three sections as the feature, each scoped to what this child delivers:

```
## Product
Which players it is for, what it lets them see or do, the behaviour.
## Technical design
Packages, operations, templates and types it touches, with the feature's design
sections they come from; dependencies on other children; risks.
## Test cases
The cases at this child's level, and the feature cases it makes runnable.
```

They live in the child's body, not in comments: a child's slice is settled at the green
light, and a change to it is proposed on the feature first.

Before opening a child's pull request, run its cases. If one failed or has no result, say
so in the pull request and let the owner decide: run it, fix it, leave it open, or waive
it.

After the owner merges a child, the implementation summary the skill asks for goes on the
child as usual, and a short note goes on the feature: what landed, decisions that matter
beyond the child, which feature cases are now runnable. Propose any change it implies to
the feature's body; make it once the owner agrees.

**A feature is done when its feature-level cases have passed or been waived by the
owner**, not when its last child merges. The owner closes it.

### Sessions

Planning and building happen in separate Claude Code sessions, started from the CLI.

- **One main session plans the feature.** Name it after the feature —
  `claude -n <feature>-plan` — and return to it with `claude --resume <feature>-plan`. It runs
  first contact, both tracks and the test cases, up to the technical green light.
- **Each child is built in a fresh session**, not a `/branch` of the main one. The plan is
  written on the feature, so a child needs the plan, not the conversation that produced
  it, and a fresh session builds with a focused context. When a child is ready, the main
  session suggests the command, with the session named like the child's branch:

  ```
  claude -n <child>-<slug> "Build #<child>, as AGENTS.md describes"
  ```

  Children that do not depend on each other can run at once, each in its own terminal.
- **A child session's first command is `wi.sh start <child>`,** before it reads anything:
  the board shows the child In Progress and assigned to whoever drives the session for as
  long as the work lasts, the reading included.
- **Before branching, a child session reads the whole plan:** its own issue, whose body
  holds the child's `## Product`, `## Technical design` and `## Test cases`; then the
  feature's body and every comment on it — `## Product`, `## Technical design`,
  `## Test cases`, and `## Proposed ARCHITECTURE.md` when there is one — and the decision
  records they link. `wi.sh show` prints no comments; use
  `gh issue view <feature> --repo Gabriel2048/wow-insights --comments`. Where the child's
  slice and the plan disagree, raise it with the owner before building. Where the plan does
  not answer something the child needs, the answer goes on the feature, not only into the
  code: a gap a fresh session finds is a gap in the plan.
- **After the owner merges a child**, the child session posts the summary on the child and
  the note on the feature (see *Children*) **without asking**: the merge is the go-ahead.
  It reads both back from GitHub and gives the owner their links. What the owner still has
  to decide goes in the note as an open question; it is not a reason to hold the note back.
  **Then it messages the main session** (`ListAgents` finds `<feature>-plan`, `SendMessage`
  sends): that the child is merged, the links to both notes, and what is open. The message
  points to the notes and does not replace them. If the main session cannot be reached, it
  says so to the owner. Only then does it suggest returning to the main session.
- **Back in the main session**, read the feature's new notes on GitHub before suggesting
  the next child, whether or not a message came: the notes are the record, and a message
  can be missed. If a note is missing, say so and read the merged pull request meanwhile.

`/branch` from the main session remains for a child that needs the planning conversation
itself. Needing it often means the plan is missing something.
