# What is a mistake is decided by comparing with better players

- **Status:** superseded in part by [2026-12-20-claude-is-the-raid-analyst.md](2026-12-20-claude-is-the-raid-analyst.md): comparing with better players stays; rules deciding what is a mistake go
- **Issue:** [#102](https://github.com/Gabriel2048/wow-insights/issues/102), for
  [#100](https://github.com/Gabriel2048/wow-insights/issues/100)
- **Date:** 2026-12-16

## Context

#55 wrote two rules about Combustion and removed both after measuring them:

- **Drift**, uses creeping later over a pull. Most of it was players holding the cooldown
  on purpose, for a stage or for adds, and nothing in one pull can tell a hold from a
  mistake.
- **A late first use.** Fire Mages wait for the boss to drop under 90% health, and a slow
  raid gets there later, so any fixed time is wrong for somebody.

`internal/warcraftlogs/findings.go` says what would answer it: players who did the same
fight. #101 reads their kills.

## Decision

`internal/boss` makes a plan from better players' kills, and a player's night is judged
against that plan (#65), never against a fixed number.

**This answers both removed rules.** A hold is no longer guessed at: if better players leave
the cooldown ready there, it is a hold, and pressing it at once is the mistake. The first use
goes by the boss's health, or by whatever better players show they go by instead.

**It says when it does not know.** Where they don't agree there is no advice, a hold without
a reason says so, and fewer than 8 kills make no plan.

**Nothing in it is written for one boss.** A test searches the package for names.

## The thresholds

Measured on 12 top Mythic kills of each of 13 bosses, ten of this season and three of last,
with 62 places in their plans. Each is a constant with its reason beside it.

| Rule | Number | Why |
| --- | --- | --- |
| Kills for a plan | 8 | With fewer, 8 in 10 is everybody |
| A job | 1 in 5 start on that boss | One in twelve starting elsewhere is an exception, which the range leaves out anyway |
| A place | 6 in 10 press there | Later uses are only reached by the slower kills |
| They don't agree | range over 20 s | 54 of 62 places were within 15 s |
| Count from the stage | a fifth tighter than the pull | The pull is one clock to follow, so a near tie goes to it |
| Held | ready for 8 s | On the nine bosses where nobody holds it, the middle wait was never over 6 s. The shortest hold was 10 s |
| The cue | before 3 in 4 presses, within 20 s, cast at most 8 times | What a boss casts all the time tells nobody anything |
| Adds are the reason | half the damage, and 15 points more than in the wait | The second part keeps out fights that always have adds |
| Nothing to hit | not casting for a third of the wait | |
| The target was away | 6 in 10 go 4 s without hitting it and are back on it as they press | They may keep casting, on adds. Tried last. 10 of 12 on heroic Ula'tek, which dives under; at most 5 of 12 on the other 15 holds (#103) |
| Counts more | twice the damage of their other uses | Found the two moments a boss takes extra damage, and nothing else |
| Something goes with it | at least half of theirs have it in time | A season ago Meteor took twice as long to come back, and on three bosses better players went without it in 51% to 76% of Combustions. This season it is 1% to 33%. The facts must not overrule what they do (#103) |
| The potion belongs with a use | 6 in 10 drink it there | The same share that makes a place. On Ula'tek they save it for the one that hits the heart: 11 of 12 on heroic, all 12 on Mythic (#103) |
| The first one leaves the health rule | another clock at least twice as tight, or the middle press more than 10 s from the health | Below |

**The cooldown's length is measured,** because it changes between seasons: the shortest gap
in any kill, rounded down to a step of five seconds. Rounded down because the quickest
player still took a moment. On the one boss where it is always held, a single press in 12
kills was quick enough to show it.

**The first use does not always go by the boss's health.** Counted from the moment the boss
drops under 90%, presses on five of the 13 bosses were spread at least three times wider
than counted from a boss cast or from the pull. On one, better players press at 0:12 and
the boss gets there at 0:55: "wait for 90%" would have been wrong advice. On the other
bosses no other clock was much tighter than the health, so half is a safe line between them,
and the health wins near ties because it stays right in a slower raid.

**What better players do goes before the talent** (#103, agreed with the owner on
2026-12-17). On heroic Ula'tek their presses were too far apart for another clock to be twice as
tight, so the plan said to wait for 90% health. The middle one had pressed 27 seconds before the
boss got there. So the health is only the advice where the middle press is within 10 seconds of
it. Of 17 plans this changed that one; in the others that go by health it is within 9 seconds.

**The damage graph is smoothed by Warcraft Logs,** so a burst shows up to 8 seconds before
it happened. The last 5 seconds of a wait are left out when asking what the damage landed
on. Without that the adds on the clearest hold of all looked old.

## What was rejected

- **One plan for everybody on a boss with two targets.** The target decides the timing.
- **Writing the cooldown's length down.** It would be wrong the day a talent changes.
- **Guessing a reason.** The reason is what the product is for, and a made-up one would
  ruin it.

## Consequences

- **Four of the 11 holds have no reason.** All four come 3 to 12 seconds after a boss cast.
  In one, adds come out halfway through the cooldown. Nothing else in the damage, the
  targets, the pauses or the stages sets them apart.
- **"Nothing to hit" explained none of the 11.** The scripts this came from counted pauses
  more loosely. With the app's own pauses those holds are explained by a new target or a new
  stage, which is closer to what happens: they finish one add and wait for the next.
- **A boss where nobody ever presses quickly would read wrong.** The cooldown would look
  longer than it is and a hold shorter. It has not been seen.
- **12 kills are not enough where players have two jobs.** Four of the 13 bosses split, and
  from 12 kills only one of their eight jobs had a plan. From 24, two of the four had a plan
  for both jobs, one turned out not to split, and on the last only 7 of 24 started on the
  rarer boss, so that job still has none.
