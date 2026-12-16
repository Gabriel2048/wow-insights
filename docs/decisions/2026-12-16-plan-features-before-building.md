# Plan a feature with the owner before building it

- **Status:** accepted
- **Issue:** [#94](https://github.com/Gabriel2048/wow-insights/issues/94)
- **Date:** 2026-12-16

## Context

The work that matters most here is too big for one pull request: #2 guiding a DPS player
to better performance, #60 comparing a pull against the best players at the same item
level, #7 putting the app on the open web. Each is a parent issue with sub-issues, and
each found its own way from an idea to children. #60 ended up with a careful body of
measurements and decisions; elsewhere the reasoning is scattered across comments. Nothing
said who decides what, when the owner has agreed, or how anyone knows the whole thing
helped a raider.

That last gap is the expensive one. A parent closes when its children merge, and merged
pull requests show that code landed, not that a player reading the page now plays
better. Whether advice is right for a spec and a fight is a judgement only someone who
raids can make, and it is cheapest to make before the code exists.

## Decision

Call such an issue a **feature**, and plan it with the owner before any child is built,
as *Planning a feature* in `AGENTS.md` describes:

- the plan lives **on the feature's issue**: the body holds goal, checkpoints, plan,
  decisions and open questions, and three comments edited in place hold product,
  technical design and test cases;
- a **product track** settles who it is for, what they struggle with and what the page
  will show, and ends in the owner's **product sign-off**;
- a **technical track** settles feasibility, cost against the Warcraft Logs points budget
  and Anthropic requests, and the design, and ends in the owner's **technical green
  light**; no child is branched before it;
- planning runs on **the strongest model at the highest reasoning effort** available,
  because it is the phase that shapes the rest; building can go back to the usual one;
- children the owner created before planning are **read as the owner's thinking**, and
  the agent may propose reshaping them;
- a design that changes `ARCHITECTURE.md` comes with **the proposed file**, as a diff and
  in full, so the owner can compare the two maps before agreeing;
- **test cases** are checks on the running app, agreed while planning, each naming the
  goal or acceptance criterion it proves, with every run recorded;
- **a feature is done when its feature-level cases pass or the owner waives them**, not
  when its last child merges.

## Alternatives rejected

- **"Epic", "tracking issue", "goal" or "milestone" as the name.** Epic is not a GitHub
  term. A tracking issue tracks progress more than it plans. Goal would add a third name
  for what GitHub already calls a parent issue. A milestone is flat and dated, and cannot
  carry sub-issues. "Feature" is GitHub's own issue-type name; issue types exist only for
  organisations, so here it is defined as a parent issue with sub-issues.
- **Planning documents in the repository** (`docs/plans/<issue>/`). Reviewable and
  greppable, but every edit to a plan would need its own work item and pull request under
  the one-work-item rule, which is the wrong weight for something revised in
  conversation.
- **A planning folder on the owner's computer.** Invisible to an agent running anywhere
  else, and lost to a fresh session that does not have the folder.

## Consequences

- Starting a feature is slower. It is meant to be: a wrong product decision found while
  building costs more than an hour of questions before it.
- An agent cannot finish a feature on its own: both checkpoints and every waiver are the
  owner's.
- Issue bodies and comments are public, so the no-real-player-data rule visibly covers
  them too.
- Features already in progress are not retrofitted; planning starts when one is next
  picked up.
