# Plan a parent issue with the owner before building it

- **Status:** accepted
- **Issue:** [#94](https://github.com/Gabriel2048/wow-insights/issues/94)
- **Date:** 2026-12-16

## Context

Parent issues — #2, #7, #60 — hold the work too big for one pull request. Each found its
own way from an idea to children: #60 ended up with a careful body of measurements and
decisions, others with reasoning scattered across comments. Nothing said who decides what,
when the owner has agreed, or how anyone knows the whole did what it set out to do. A
parent closes when its children merge, and merged pull requests are evidence that code
landed, not that a player is better off.

The owner runs a planning process at work for the same problem: first contact, a product
track ending in sign-off, a technical track ending in a green light, and test cases agreed
before the building starts and run along the way.

## Decision

Adopt that process for parent issues, as *Planning a parent issue* in `AGENTS.md`:

- the plan lives **on the parent issue**: the body holds goal, checkpoints, plan,
  decisions and open questions, and three comments edited in place hold product,
  technical design and test cases;
- **product sign-off** and **technical green light** are checkpoints only the owner
  gives, and no child is branched before the second;
- **test cases** are checks on the running app, agreed while planning, each naming the
  goal or acceptance criterion it proves, with every run recorded;
- **a parent is done when its parent-level cases pass or the owner waives them**, not when
  its last child merges.

## Alternatives rejected

- **Planning documents in the repository** (`docs/plans/<issue>/`). Reviewable and
  greppable, but every edit to a plan would need its own work item and pull request
  under the one-work-item rule, which is the wrong weight for something revised in
  conversation. The owner chose the issue.
- **A planning folder on the owner's computer**, as the work version keeps. Invisible to
  an agent running anywhere else, and lost to a fresh session that does not have the
  folder.
- **Porting the work version's session-branching harness.** It depends on Claude Desktop
  sessions and local transcripts. The parent issue already does what the harness's
  handoffs do: a fresh session carries on from what is written there.

## Consequences

- Planning is slower to start. It is meant to be: a wrong product decision found while
  building costs more than an hour of questions before it.
- An agent cannot finish a parent on its own: two checkpoints and every waiver are the
  owner's.
- Issue bodies and comments are public, so the no-real-player-data rule now visibly
  covers them too.
- Parents already in progress are not retrofitted; the process starts when one is next
  picked up.
