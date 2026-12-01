package download

import (
	"testing"
	"time"
)

// A set's meter takes its first rate after three seconds, then leans 30% toward
// each new one; a count that falls starts it over, and its time left follows the rate.
func TestTheSetMeterAveragesOverThreeSecondsAndStartsOverOnAFall(t *testing.T) {
	t.Parallel()
	var m meter
	t0 := time.Unix(1000, 0)
	m.add(t0, 0)
	m.add(t0.Add(time.Second), 500) // under three seconds: no rate yet
	if m.perSec != 0 {
		t.Fatalf("rate %v after one second, want none yet", m.perSec)
	}
	m.add(t0.Add(3*time.Second), 300)
	if m.perSec != 100 {
		t.Fatalf("first rate %v, want 100", m.perSec)
	}
	if got := m.left(1300); got != 10 {
		t.Fatalf("left %v, want 10 s", got)
	}
	m.add(t0.Add(6*time.Second), 1500) // 400/s: 0.7*100 + 0.3*400
	if m.perSec != 190 {
		t.Fatalf("second rate %v, want 190", m.perSec)
	}
	m.add(t0.Add(7*time.Second), 10) // the count fell: it starts over from here
	if m.n != 10 || !m.at.Equal(t0.Add(7*time.Second)) {
		t.Fatalf("after a fall at %v n %d, want it started over", m.at, m.n)
	}
}
