# Claude is the raid analyst

- **Status:** accepted
- **Issue:** [#121](https://github.com/Gabriel2048/wow-insights/issues/121), for
  [#100](https://github.com/Gabriel2048/wow-insights/issues/100)
- **Date:** 2026-12-20
- **Supersedes in part:** [2026-12-16-compare-with-better-players.md](2026-12-16-compare-with-better-players.md)

## Context

The first version of the coach for a boss (#101 to #104) was rules: `internal/boss` measured
better players' kills and filled in fixed sentences, and a player's night was to be judged
against that plan by more rules (#65). The record this one supersedes argued it, and its
thresholds held on 13 bosses.

They could not do what a raider needs. On heroic Ula'tek four things were wrong or missing,
and each took a person looking at the kills: three became new rules, the fourth was left out.
The rules gave a reason for 7 of 11 holds and could not talk. The owner had assumed the plan
page already ran on a language model, and wanted one: advice depends on the boss, the job and
the raid, and working that out is what an analyst does.

A proof of concept on the owner's own bosses (2026-12-17, about 35 dollars) put Claude in that
seat, with the pulls as files and functions of ours to call. The main finding held in 10 of 11
runs; it found what nobody had seen; it saw a misplay was gone after the next night. Two
things went wrong when the model was left alone: it gave 4% and 10% for the same fix, and 2 of
21 answers came back empty when the answer was the request's output format.

## Decision

**Claude decides what matters on a boss and writes it** (`internal/analyst`). Comparing with
better players who had the same job stays the measure, as the superseded record says; what
goes is rules deciding what is a mistake and wording it. The rules that pick reasons and
write sentences are deleted by #124.

What keeps it honest is held by code, not by the instructions alone:

- **What a fix is worth comes from our code.** The functions `replay`, `quiet` and `compare`
  map onto `internal/boss`, and the same pulls give the same numbers. `hand_in` refuses an
  answer whose worth it says is ours when no function of ours gave that number in the look,
  and says why. A worth of the model's own is allowed, and is marked as the coach's own
  estimate wherever the player reads it.
- **A guess is called a guess.** A finding that says the player misreads the fight must say
  what they seem to believe, worded as a guess, and what in their pulls shows it; where two
  cues fit equally well (`lines_up_with`), the instructions say to ask.
- **The answer is handed in through a function,** never as the request's output format: with
  the function none of 19 came back empty.
- **One pull is never a habit.** `hand_in` refuses a finding that says what the player does
  again and again when there is one pull of theirs.
- **Our functions measure and never judge.** None returns a reason or a sentence.
- **No name is sent.** Files and answers are built field by field, the lookups name raiders
  by class, and every file and request is searched for the roster of the player's reports
  before it leaves.

This is the opposite of `internal/coach`'s rule — the model may reword a finding and never
add one — and both stand: that package words the findings of a single pull's rules and is
not touched.

## What was rejected

- **Rules with no language model.** Above.
- **The model only rewording what rules found.** It would keep every limit of the rules.
- **A second model checking every answer.** It doubled the price, and two checkers
  disagreed with each other; of 59 corrections about 5 would have changed what the player
  does. The coach tests its own main points in the same conversation instead.
- **Letting the model work out what a fix is worth.** 4% and 10% for one fix.

## Consequences

- Two runs can say different things. The main finding held in 10 of 11; smaller ones vary.
  `quiet`, `lines_up_with` and "the player's own pulls first" are meant to narrow that, and
  the cases on #100 run three times to check it.
- Every look costs money, about two dollars, and needs a key. Without one nothing new is
  looked at.
- A change to the instructions can make the coach worse somewhere else. Debug mode writes
  every look down, and `cmd/dev/look` runs the cases again before a pull request.
