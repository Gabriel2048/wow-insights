package boss

import "time"

// Waits is how long a spell sat ready each time it was pressed.
type Waits struct {
	// Cooldown is how long it takes to come back, and Measured says it was
	// measured over the pulls rather than given.
	Cooldown time.Duration
	Measured bool
	// Pulls are in the order they were given.
	Pulls []PullWaits
}

// PullWaits is one pull's presses.
type PullWaits struct {
	Uses []Wait
	// UnusedAtEnd is how long it had been ready when the pull was over for the
	// player.
	UnusedAtEnd time.Duration
}

// Wait is one press. The first one of a pull was ready from the pull, so its
// wait is its time.
type Wait struct {
	Ready, Pressed, Waited time.Duration
}

// WaitsOf works out how long a spell sat ready, press by press, up to when each
// pull was lost for the player. cooldown is how long it takes to come back;
// zero measures it over the same pulls, as CooldownOf does. A wait is not a
// mistake by itself: it may well have been for something.
func WaitsOf(pulls []Pull, spell string, cooldown time.Duration) (Waits, error) {
	w := Waits{Cooldown: cooldown}
	if cooldown == 0 {
		cd, err := CooldownOf(pulls, spell, 0)
		if err != nil {
			return w, err
		}
		w.Cooldown, w.Measured = cd, true
	}
	for i := range pulls {
		p := &pulls[i]
		var pw PullWaits
		var ready time.Duration
		for _, at := range p.pressed(spell) {
			pw.Uses = append(pw.Uses, Wait{Ready: ready, Pressed: at, Waited: max(0, at-ready)})
			ready = at + w.Cooldown
		}
		pw.UnusedAtEnd = max(0, p.Until()-ready)
		w.Pulls = append(w.Pulls, pw)
	}
	return w, nil
}
