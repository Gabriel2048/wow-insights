package analyst

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The last check before anything leaves for Claude: every file and every
// request is searched for the roster of the player's own reports, and refused
// if one is in it. Nothing should be: the lookups name raiders by class, a
// kill carries no name, and the files are built field by field. This is the
// net under that, as internal/coach has one: a name that arrived through a
// path nobody thought of is still that raider's name.
//
// It errs towards refusing. A raider called "Ignite" stops every look of
// theirs with ErrWouldLeak, which is a defect to fix; the other direction puts
// twenty raiders' names in a third party's request log.

// minChecked is the shortest name worth searching for, as in internal/coach:
// two letters match inside ordinary words all the time.
const minChecked = 3

// guarded is what must not leave: the raiders' names and the reports' codes.
//
// Not their servers, although internal/coach searches for those: a realm is
// named after something in the game, and so are things a player casts. The
// recorded night has a realm inside the name of the health potion its player
// drank, which would stop every look of everybody on that realm. Nothing here
// builds a server into what is sent, and a server alone names nobody.
type guarded []string

func (g *guarded) add(v string) {
	v = strings.TrimSpace(v)
	if len([]rune(v)) >= minChecked && !slices.Contains(*g, v) {
		*g = append(*g, v)
	}
}

// holds reports whether body carries any of it.
func (g guarded) holds(body []byte) bool {
	lower := strings.ToLower(string(body))
	for _, v := range g {
		if containsWord(lower, strings.ToLower(v)) {
			return true
		}
	}
	return false
}

// containsWord reports whether needle appears in haystack on word boundaries,
// so that a player called "Ana" is not found inside "analysis", while "Ana's"
// still is. The same rule as internal/coach's.
func containsWord(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(haystack[from:], needle)
		if i < 0 {
			return false
		}
		at := from + i
		prev, _ := utf8.DecodeLastRuneInString(haystack[:at])
		next, _ := utf8.DecodeRuneInString(haystack[at+len(needle):])
		if !wordRune(prev) && !wordRune(next) {
			return true
		}
		from = at + 1
	}
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
