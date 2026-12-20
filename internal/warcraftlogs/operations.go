package warcraftlogs

import (
	"strconv"
	"strings"
)

// An operation is one named GraphQL document. The name travels with every
// request as operationName — GraphQL's own way of saying which document this
// is — and is what the fixture recorder keys files on. Every document is a
// const: nothing here is built by concatenation, and a test asserts it.
//
// Every document also asks for rateLimitData at the root. It is free, and it
// is how the client knows where the hourly budget stands after every call.
type operation struct {
	name     string
	document string
}

const budgetFragment = `rateLimitData { limitPerHour pointsSpentThisHour pointsResetIn }`

var (
	rateLimitOp = operation{"RateLimit", `query RateLimit { ` + budgetFragment + ` }`}

	reportOp = operation{"Report", `query Report($code: String!) {
  ` + budgetFragment + `
  reportData {
    report(code: $code) {
      code
      title
      startTime
      endTime
      owner { name }
      zone { name }
      fights { id name kill difficulty startTime endTime }
    }
  }
}`}

	// masterDataOp is report-scoped: the ability, player and NPC tables are
	// the same for every fight in a report, so they are asked for once per
	// report rather than riding on every timeline query — and the per-report
	// cache key #2 will use can dedupe them.
	masterDataOp = operation{"MasterData", `query MasterData($code: String!) {
  ` + budgetFragment + `
  reportData {
    report(code: $code) {
      masterData {
        abilities { gameID name }
        actors(type: "Player") { id name subType server }
        npcs: actors(type: "NPC") { id name subType gameID }
      }
    }
  }
}`}

	fightOp = operation{"Fight", `query Fight($code: String!, $id: Int!) {
  ` + budgetFragment + `
  reportData {
    report(code: $code) {
      code
      title
      fights(fightIDs: [$id]) {
        id name kill difficulty startTime endTime bossPercentage friendlyPlayers
      }
      masterData { actors(type: "Player") { id name type subType server } }
      damage: table(dataType: DamageDone, fightIDs: [$id])
      healing: table(dataType: Healing, fightIDs: [$id])
      deaths: table(dataType: Deaths, fightIDs: [$id])
      rankings(fightIDs: [$id])
    }
  }
}`}

	// The filters are nullable String variables. A variable that is not
	// provided leaves its argument out of the query altogether (that is what
	// the GraphQL spec says an absent variable does) — which drops the
	// filter, not the field: an events field with no filterExpression
	// returns everything. So the two spec-shaped streams are also gated by
	// a Boolean, and a spec with no tables skips them rather than fetching
	// the player's whole buff stream to discard it.
	timelineOp = operation{"Timeline", `query Timeline($code: String!, $id: Int!, $source: Int!, $start: Float!, $end: Float!,
                $lust: String, $procs: String, $cooldowns: String, $raidCDs: String, $bosses: String,
                $withProcs: Boolean!, $withCooldowns: Boolean!) {
  ` + budgetFragment + `
  reportData {
    report(code: $code) {
      casts: events(
        dataType: Casts, fightIDs: [$id], sourceID: $source,
        startTime: $start, endTime: $end, limit: 10000
      ) { data nextPageTimestamp }
      lust: events(
        dataType: Buffs, fightIDs: [$id],
        startTime: $start, endTime: $end, limit: 10000,
        filterExpression: $lust
      ) { data nextPageTimestamp }
      procs: events(
        dataType: Buffs, fightIDs: [$id], targetID: $source,
        startTime: $start, endTime: $end, limit: 10000,
        filterExpression: $procs
      ) @include(if: $withProcs) { data nextPageTimestamp }
      cooldowns: events(
        dataType: Buffs, fightIDs: [$id], targetID: $source,
        startTime: $start, endTime: $end, limit: 10000,
        filterExpression: $cooldowns
      ) @include(if: $withCooldowns) { data nextPageTimestamp }
      raidCDs: events(
        dataType: Buffs, fightIDs: [$id],
        startTime: $start, endTime: $end, limit: 10000,
        filterExpression: $raidCDs
      ) { data nextPageTimestamp }
      damage: graph(
        dataType: DamageDone, fightIDs: [$id], sourceID: $source,
        startTime: $start, endTime: $end
      )
      taken: graph(
        dataType: DamageTaken, fightIDs: [$id], sourceID: $source,
        startTime: $start, endTime: $end
      )
      bossCasts: events(
        dataType: Casts, fightIDs: [$id], hostilityType: Enemies,
        startTime: $start, endTime: $end, limit: 10000,
        filterExpression: $bosses
      ) { data nextPageTimestamp }
      fights(fightIDs: [$id]) { encounterID phaseTransitions { id startTime } }
      phases { encounterID phases { id name isIntermission } }
    }
  }
}`}

	// rankingsOp is one page of other players' ranked pulls of a boss. Bracket
	// zero is every item level at once, which is how the top performers are
	// asked for; any other bracket is one item level. Rows carry no actor id —
	// only a name, a realm, a guild and the report their pull is in — which is
	// why a peer's pull is then fetched by name.
	//
	// A season's rankings are split into partitions, usually one per patch.
	// Leaving the variable out asks for the current one, and the zone's list
	// says which came before it.
	rankingsOp = operation{"Rankings", `query Rankings($encounter: Int!, $difficulty: Int!, $className: String!, $specName: String!, $bracket: Int!, $page: Int!, $partition: Int) {
  ` + budgetFragment + `
  worldData { encounter(id: $encounter) {
    zone { partitions { id default } }
    characterRankings(className: $className, specName: $specName, difficulty: $difficulty,
                      metric: dps, bracket: $bracket, page: $page, partition: $partition)
  } }
}`}

	// peerOp is another player's pull: their casts and their damage-table row,
	// both found by a filter naming them. The casts come back keyed by actor
	// id with nothing inlined — measured, and the only shape the recorder will
	// write — while the damage row carries their name, which the recorder
	// redacts against the rankings page they were found on.
	peerOp = operation{"Peer", `query Peer($code: String!, $id: Int!, $filter: String!) {
  ` + budgetFragment + `
  reportData { report(code: $code) {
    casts: events(dataType: Casts, fightIDs: [$id], filterExpression: $filter, limit: 10000) { data nextPageTimestamp }
    damage: table(dataType: DamageDone, fightIDs: [$id], filterExpression: $filter)
  } }
}`}

	// killOp is a better player's kill, with what a plan for the boss needs, in
	// one request: measured at about five points. The boss casts are not
	// filtered to the boss, because the ids a filter needs are in the same
	// answer; the adds' are dropped here instead. Health is one spell's hits
	// with their resources, which is far smaller than every hit, and a spec
	// that names no such spell skips the field.
	killOp = operation{"Kill", `query Kill($code: String!, $id: Int!, $filter: String!, $start: Float!, $end: Float!,
            $health: String, $withHealth: Boolean!) {
  ` + budgetFragment + `
  reportData { report(code: $code) {
    casts: events(dataType: Casts, fightIDs: [$id], filterExpression: $filter, limit: 10000) { data nextPageTimestamp }
    bossCasts: events(dataType: Casts, fightIDs: [$id], hostilityType: Enemies, limit: 10000) { data nextPageTimestamp }
    damage: graph(dataType: DamageDone, fightIDs: [$id], filterExpression: $filter, viewBy: Target,
                  startTime: $start, endTime: $end)
    health: events(dataType: DamageDone, fightIDs: [$id], filterExpression: $health,
                   includeResources: true, limit: 10000) @include(if: $withHealth) { data nextPageTimestamp }
    fights(fightIDs: [$id]) { encounterID startTime endTime phaseTransitions { id startTime } }
    phases { encounterID phases { id name isIntermission } }
    masterData {
      abilities { gameID name }
      npcs: actors(type: "NPC") { id name subType gameID }
    }
  } }
}`}

	// realmsOp is one page of a region's realms. A log spells a realm the way
	// the game does, in its own alphabet, and a character is looked up by the
	// slug, which is always in Latin letters. It costs a point per hundred
	// asked for, and the largest region holds under three hundred.
	realmsOp = operation{"Realms", `query Realms($region: Int!, $page: Int!) {
  ` + budgetFragment + `
  worldData { region(id: $region) {
    servers(limit: 100, page: $page) { has_more_pages data { normalizedName slug } }
  } }
}`}

	// characterReportsOp is the newest reports a character is in, whoever
	// logged them.
	characterReportsOp = operation{"CharacterReports", `query CharacterReports($name: String!, $realm: String!, $region: String!) {
  ` + budgetFragment + `
  characterData { character(name: $name, serverSlug: $realm, serverRegion: $region) {
    recentReports(limit: 100) { data { code startTime endTime zone { id } } }
  } }
}`}

	// bossFightsOp is one report's pulls of one boss. Who was in the report is
	// left to MasterData: asking for both here costs a second point, and most
	// reports looked into do not have the boss.
	bossFightsOp = operation{"BossFights", `query BossFights($code: String!, $encounter: Int!, $difficulty: Int!) {
  ` + budgetFragment + `
  reportData { report(code: $code) {
    startTime endTime
    region { id slug }
    zone { id }
    archiveStatus { isArchived isAccessible }
    fights(encounterID: $encounter, difficulty: $difficulty) {
      id kill startTime endTime inProgress friendlyPlayers
    }
  } }
}`}

	// nightEventsOp is what one player and one boss did over several pulls of
	// a report at once, and its later pages: each stream has a start of its
	// own and is left out once it has been read to its end. Measured at about
	// twenty points for a night of 23 pulls, nearly all of it the first look
	// at the casts. Both times are always given; without them a later page
	// comes back short.
	nightEventsOp = operation{"NightEvents", `query NightEvents($code: String!, $ids: [Int]!, $source: Int!, $end: Float!,
                   $castsFrom: Float!, $bossCastsFrom: Float!, $healthFrom: Float!, $deathsFrom: Float!,
                   $bosses: String, $health: String,
                   $withCasts: Boolean!, $withBossCasts: Boolean!, $withHealth: Boolean!, $withDeaths: Boolean!) {
  ` + budgetFragment + `
  reportData { report(code: $code) {
    casts: events(dataType: Casts, fightIDs: $ids, sourceID: $source,
                  startTime: $castsFrom, endTime: $end, limit: 10000) @include(if: $withCasts) { data nextPageTimestamp }
    bossCasts: events(dataType: Casts, fightIDs: $ids, hostilityType: Enemies, filterExpression: $bosses,
                      startTime: $bossCastsFrom, endTime: $end, limit: 10000) @include(if: $withBossCasts) { data nextPageTimestamp }
    health: events(dataType: DamageDone, fightIDs: $ids, sourceID: $source, filterExpression: $health,
                   includeResources: true, startTime: $healthFrom, endTime: $end, limit: 10000) @include(if: $withHealth) { data nextPageTimestamp }
    deaths: events(dataType: Deaths, fightIDs: $ids,
                   startTime: $deathsFrom, endTime: $end, limit: 10000) @include(if: $withDeaths) { data nextPageTimestamp }
    fights(fightIDs: $ids) { id encounterID phaseTransitions { id startTime } }
    phases { encounterID phases { id name isIntermission } }
  } }
}`}

	// pullDamageOp is a player's damage over one pull, by target. It is asked
	// per pull because a graph over several spreads its points over all of them.
	pullDamageOp = operation{"PullDamage", `query PullDamage($code: String!, $id: Int!, $source: Int!, $start: Float!, $end: Float!) {
  ` + budgetFragment + `
  reportData { report(code: $code) {
    damage: graph(dataType: DamageDone, fightIDs: [$id], sourceID: $source, viewBy: Target,
                  startTime: $start, endTime: $end)
  } }
}`}

	// raidsOp is every zone of every season with its bosses. The current raid
	// is found among them; the older ones are how a boss of another season
	// gets its name.
	raidsOp = operation{"Raids", `query Raids {
  ` + budgetFragment + `
  worldData { expansions { zones { id name frozen encounters { id name } difficulties { id } } } }
}`}

	// pullEventsOp is one stream of one pull's events, for the lookups. A
	// stream is read whole, a page at a time, and cut up afterwards: asking
	// again for every stretch used 2,700 points in an hour in the proof of
	// concept. What varies is a variable, and an absent source, filter or
	// resources flag leaves its argument out.
	pullEventsOp = operation{"PullEvents", `query PullEvents($code: String!, $id: Int!, $kind: EventDataType!, $side: HostilityType!,
                   $source: Int, $filter: String, $resources: Boolean, $start: Float!, $end: Float!) {
  ` + budgetFragment + `
  reportData { report(code: $code) {
    events(dataType: $kind, hostilityType: $side, fightIDs: [$id], sourceID: $source,
           filterExpression: $filter, includeResources: $resources, startTime: $start, endTime: $end, limit: 10000) { data nextPageTimestamp }
  } }
}`}

	castPageOp = operation{"CastPage", `query CastPage($code: String!, $id: Int!, $source: Int!, $start: Float!, $end: Float!) {
  ` + budgetFragment + `
  reportData { report(code: $code) {
    casts: events(dataType: Casts, fightIDs: [$id], sourceID: $source,
                  startTime: $start, endTime: $end, limit: 10000) { data nextPageTimestamp }
  } }
}`}
)

// operations lists every document, for the tests that hold them to the rules.
var operations = []operation{rateLimitOp, reportOp, masterDataOp, fightOp, timelineOp, castPageOp, rankingsOp, peerOp, killOp,
	realmsOp, characterReportsOp, bossFightsOp, nightEventsOp, pullDamageOp, raidsOp, pullEventsOp}

// expensive names the operations the budget guard applies to: the ones that
// cost real points. A report's fight list and its master data are cheap and
// are what a user needs to see the budget message in the first place.
//
// A comparison is a rankings page or two and a pull per peer, each about a
// point, so it is guarded like the rest: a cohort is the thing to stop asking
// for when the hour is nearly spent, not the page the player is looking at.
// Finding a player's nights is the same: dozens of cheap questions in a row.
// A lookup reads a whole stream of a pull, up to five points.
func (op operation) expensive() bool {
	switch op.name {
	case fightOp.name, timelineOp.name, castPageOp.name, rankingsOp.name, peerOp.name, killOp.name,
		realmsOp.name, characterReportsOp.name, bossFightsOp.name, nightEventsOp.name, pullDamageOp.name, raidsOp.name,
		pullEventsOp.name:
		return true
	}
	return false
}

// nameFilter is an events filter matching one character by name. It is the
// only place a player's name is written into an expression, so it escapes
// anything that could end the quoted string early — a character name cannot
// contain a quote or a backslash, and the filter is not the place to find out
// that one did.
func nameFilter(name string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name)
	return `source.name = "` + escaped + `"`
}

// filterVariable is the value for one of the timeline's filter variables: the
// expression, or nothing at all for an empty set, so the argument is omitted.
func filterVariable(vars map[string]any, name string, ids []int) {
	if expr, ok := abilityFilter(ids); ok {
		vars[name] = expr
	}
}

// sourceFilter builds an events filter expression for a set of NPCs by their
// game ids — in the API's expression language source.id is the game's id for
// the creature, not the report's actor id, which matches nothing — reporting
// false for an empty set so the argument is omitted.
func sourceFilter(ids []int) (string, bool) {
	if len(ids) == 0 {
		return "", false
	}
	text := make([]string, len(ids))
	for i, id := range ids {
		text[i] = strconv.Itoa(id)
	}
	return "source.id in (" + strings.Join(text, ",") + ")", true
}

// abilityFilter builds an events filter expression for a set of ability IDs,
// reporting false for an empty set — there is no expression for "none of
// them", and "ability.id in ()" is rejected by the API.
func abilityFilter(ids []int) (string, bool) {
	if len(ids) == 0 {
		return "", false
	}
	text := make([]string, len(ids))
	for i, id := range ids {
		text[i] = strconv.Itoa(id)
	}
	return "ability.id in (" + strings.Join(text, ",") + ")", true
}
