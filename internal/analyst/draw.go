package analyst

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Picture is one moment or one fight on a clock: what the boss does on top,
// and when spells were pressed under it. The model says what to show; every
// time in it but a proposed one is read from the logs here. It carries times
// relative to the pull and no geometry: internal/view lays it out (#123).
type Picture struct {
	ID, Title, Note string
	From, To        time.Duration
	Bands           []Band
	Rows            []Row
}

// Band is something of the boss's, from when to when.
type Band struct {
	Name     string
	From, To time.Duration
	Kind     string
}

// The kinds of band, as the model names them.
var bandKinds = []string{"hit this", "can't be hurt", "adds", "danger"}

// Row is one row of presses.
type Row struct {
	Label string
	// Proposed marks a row the model made up, as a plan is, rather than one
	// read from a log.
	Proposed bool
	Spell    string
	// Lasts is how long one use is drawn. A spell that is over at once has
	// none and is drawn as a mark.
	Lasts time.Duration
	Bars  []Bar
}

// Bar is one press, and whether it is marked as the problem.
type Bar struct {
	At   time.Duration
	Late bool
}

// clock is a time as a player writes it.
func clock(d time.Duration) string {
	neg := ""
	if d < 0 {
		neg, d = "-", -d
	}
	s := int(d.Round(time.Second) / time.Second)
	return fmt.Sprintf("%s%d:%02d", neg, s/60, s%60)
}

type drawBand struct {
	Name  string  `json:"name"`
	What  string  `json:"what"`
	Lasts float64 `json:"lasts"`
	Kind  string  `json:"kind"`
}

type drawRow struct {
	Label string    `json:"label"`
	Pulls []string  `json:"pulls"`
	Spell string    `json:"spell"`
	At    []float64 `json:"at"`
	Late  []int     `json:"late"`
}

type drawIn struct {
	Title string     `json:"title"`
	Pull  string     `json:"pull"`
	From  float64    `json:"from"`
	To    float64    `json:"to"`
	Boss  []drawBand `json:"boss"`
	Rows  []drawRow  `json:"rows"`
	Note  string     `json:"note"`
}

type drawnOut struct {
	Picture string   `json:"picture"`
	Title   string   `json:"title"`
	Boss    []string `json:"boss"`
	Rows    []string `json:"rows"`
}

// maxRows is how many rows a picture has at most.
const maxRows = 5

func (l *Look) draw(_ context.Context, in drawIn) (any, error) {
	ps, err := l.ws.pulls([]string{in.Pull})
	if err != nil {
		return nil, err
	}
	p := ps[0]
	from, to := dur(in.From), dur(in.To)
	if to <= from {
		return nil, errors.New("to must be after from")
	}
	if len(in.Rows) == 0 || len(in.Rows) > maxRows {
		return nil, fmt.Errorf("a picture has 1 to %d rows", maxRows)
	}
	words := []string{in.Title, in.Note}
	for _, r := range in.Rows {
		words = append(words, r.Label)
	}
	if bad := l.foreign(strings.Join(words, ". ")); len(bad) > 0 {
		return nil, errors.New("Not drawn. " + strings.Join(bad, " "))
	}
	big := l.ws.facts().Cooldown
	l.mu.Lock()
	id := fmt.Sprintf("picture-%d", len(l.Pictures)+1)
	l.mu.Unlock()
	pic := Picture{ID: id, Title: in.Title, Note: in.Note, From: from, To: to}
	for _, b := range in.Boss {
		spans := p.bandSpans(b.What, dur(b.Lasts))
		if len(spans) == 0 {
			return nil, fmt.Errorf("there is no ability or stage %q in %s; it has %s", b.What, in.Pull, strings.Join(p.has(), ", "))
		}
		for _, s := range spans {
			if s[1] > from && s[0] < to {
				pic.Bands = append(pic.Bands, Band{Name: b.Name, From: max(s[0], from), To: min(max(s[1], s[0]+1500*time.Millisecond), to), Kind: b.Kind})
			}
		}
	}
	var told []string
	for _, r := range in.Rows {
		row := Row{Label: r.Label, Spell: cmp.Or(r.Spell, big.Name)}
		if strings.EqualFold(row.Spell, big.Name) {
			row.Lasts = big.Lasts
		}
		var times []time.Duration
		if len(r.Pulls) > 0 {
			if times, err = l.usual(r.Pulls, row.Spell); err != nil {
				return nil, err
			}
		} else {
			row.Proposed = true
			for _, t := range r.At {
				times = append(times, dur(t))
			}
		}
		var shown []string
		for i, t := range times {
			if t < from-time.Second || t > to {
				continue
			}
			late := slices.Contains(r.Late, i+1)
			row.Bars = append(row.Bars, Bar{At: t, Late: late})
			s := clock(t)
			if late {
				s += " (marked)"
			}
			shown = append(shown, s)
		}
		if len(row.Bars) == 0 {
			return nil, fmt.Errorf("row %q shows nothing between %s and %s", r.Label, clock(from), clock(to))
		}
		pic.Rows = append(pic.Rows, row)
		if len(shown) > 12 {
			shown = append(shown[:12], fmt.Sprintf("and %d more", len(row.Bars)-12))
		}
		told = append(told, r.Label+", "+row.Spell+": "+strings.Join(shown, ", "))
	}
	l.mu.Lock()
	l.Pictures = append(l.Pictures, pic)
	l.mu.Unlock()
	out := drawnOut{Picture: id, Title: pic.Title, Boss: []string{}, Rows: told}
	for _, b := range pic.Bands {
		out.Boss = append(out.Boss, fmt.Sprintf("%s %s to %s", b.Name, clock(b.From), clock(b.To)))
	}
	return out, nil
}

// bandSpans are where a boss ability or a stage is in one pull: a cast from
// its start for lasts, or as long as it really is when lasts is zero; a stage
// by part of its name.
func (p *pull) bandSpans(what string, lasts time.Duration) [][2]time.Duration {
	var out [][2]time.Duration
	for _, b := range p.BossCasts {
		if strings.EqualFold(b.Name, what) {
			end := b.End
			if lasts > 0 {
				end = b.Offset + lasts
			}
			out = append(out, [2]time.Duration{b.Offset, end})
		}
	}
	if len(out) > 0 || what == "" {
		return out
	}
	for _, s := range p.Stages {
		if strings.Contains(strings.ToLower(s.Name), strings.ToLower(what)) {
			out = append(out, [2]time.Duration{s.Start, s.End})
		}
	}
	return out
}

// has names every stage and ability of one pull.
func (p *pull) has() []string {
	var out []string
	for _, s := range p.Stages {
		out = append(out, s.Name)
	}
	for _, b := range p.BossCasts {
		if !slices.Contains(out, b.Name) {
			out = append(out, b.Name)
		}
	}
	return out
}

// usual is when one use after the other is pressed: the middle of the pulls
// that got to it, as long as half of them did.
func (l *Look) usual(ids []string, spell string) ([]time.Duration, error) {
	ps, err := l.ws.pulls(ids)
	if err != nil {
		return nil, err
	}
	var all [][]time.Duration
	for _, p := range ps {
		var v []time.Duration
		for _, c := range p.Casts {
			if !c.Cancelled && strings.EqualFold(c.Name, spell) && c.End <= p.Until() {
				v = append(v, c.End)
			}
		}
		slices.Sort(v)
		all = append(all, v)
	}
	var out []time.Duration
	for n := 0; ; n++ {
		var v []time.Duration
		for _, a := range all {
			if len(a) > n {
				v = append(v, a[n])
			}
		}
		if len(v) == 0 || 2*len(v) < len(ps) {
			return out, nil
		}
		slices.Sort(v)
		mid := v[len(v)/2]
		if len(v)%2 == 0 {
			mid = (v[len(v)/2-1] + v[len(v)/2]) / 2
		}
		out = append(out, mid)
	}
}
