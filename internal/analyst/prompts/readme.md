# What is in these files

{boss}, {difficulty}. Every time is in seconds from the start of the pull. A time below zero is before it.
{note}
| File | What it holds |
| --- | --- |
| `kills.json` | {n} of the best ranked {kill_difficulty} kills of this boss by {spec}s, best first. One player per kill: the {spec}. |
{mine}| `abilities.json` | What the game says about each of the boss's abilities, and about the spells those texts mention. |

## One pull

| Field | Meaning |
| --- | --- |
| `id` | What to call the pull when you use a function: `kill-1` for better players' kills, `me-1` for the player's own |
| `length`, `killed` | How long the pull lasted and whether the boss died |
{extra}| `stages` | The boss's stages, with start and end. Empty when the log has none for this boss |
| `casts` | What the {spec} cast. `end` is when the spell went off; an instant has the same `start` and `end`. `target` is who it was aimed at, when it had one. Potions and trinkets are casts too |
| `boss_casts` | What the boss and its helpers cast: start, end, ability and by whom. `count` is how many cast it at once |
| `not_casting` | Stretches where the {spec} cast nothing for longer than two global cooldowns. When `not_casting_measured` is false they could not be worked out, and an empty list says nothing |
| `damage` | The {spec}'s damage per second over time, one entry per target, as `[time, dps]`. Targets that share a name are one. This graph is smoothed: a burst can show up to 8 seconds before it happened |
| `boss_health` | `[time, boss, percent]`, read whenever one of the {spec}'s spells hit a boss |

## {spec}s, this season

{facts}
