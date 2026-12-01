package rate

import (
	"math"
	"testing"
	"time"
)

func TestMeterWindowTrimsAndRates(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(1000, 0)
	m := &Meter{Window: 10 * time.Second}
	m.Add(t0, 0)
	m.Add(t0.Add(1*time.Second), 100)
	m.Add(t0.Add(2*time.Second), 200)
	if r := m.Rate(); r != 100 {
		t.Fatalf("rate over 2s = %v, want 100", r)
	}
	m.Add(t0.Add(20*time.Second), 1000)
	// Only [2s:200, 20s:1000] is left: 800 bytes over 18 s.
	if r := m.Rate(); math.Abs(r-800.0/18) > 1e-9 {
		t.Fatalf("rate after trim = %v, want %v", r, 800.0/18)
	}
}

func TestEWMAWeightsNewSpeedAt30Percent(t *testing.T) {
	t.Parallel()
	var e EWMA
	if v := e.Update(0, time.Second); v != 0 {
		t.Fatalf("first update = %v, want 0", v)
	}
	if v := e.Update(100, time.Second); v != 30 {
		t.Fatalf("second update = %v, want 30", v)
	}
	if v := e.Update(100, time.Second); v != 21 {
		t.Fatalf("third update = %v, want 21", v)
	}
}

func TestETAMovesOnlyEvery5Seconds(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(1000, 0)
	var e ETA
	if s := e.Seconds(); s != -1 {
		t.Fatalf("new ETA = %v, want -1", s)
	}
	e.Update(t0, 1000, 10)
	if s := e.Seconds(); s != 100 {
		t.Fatalf("ETA = %v, want 100", s)
	}
	e.Update(t0.Add(1*time.Second), 500, 10)
	if s := e.Seconds(); s != 100 {
		t.Fatalf("ETA inside 5s = %v, want still 100", s)
	}
	e.Update(t0.Add(5*time.Second), 500, 10)
	if s := e.Seconds(); s != 50 {
		t.Fatalf("ETA after 5s = %v, want 50", s)
	}
	e.Clear()
	if s := e.Seconds(); s != -1 {
		t.Fatalf("cleared ETA = %v, want -1", s)
	}
	e.Update(t0.Add(10*time.Second), 0, 10)
	if s := e.Seconds(); s != -1 {
		t.Fatalf("ETA with nothing left = %v, want -1", s)
	}
}

func TestSpeedIsNeverNegativeWhenTheCounterFalls(t *testing.T) {
	t.Parallel()
	var e EWMA
	e.Update(100, time.Second)
	e.Update(200, time.Second)
	for _, total := range []int64{0, 0, 50} {
		if v := e.Update(total, time.Second); v < 0 {
			t.Fatalf("EWMA at %d: %v", total, v)
		}
	}
}

func TestMeterStartsOverWhenTheCounterFalls(t *testing.T) {
	t.Parallel()
	var m Meter
	m.Window = time.Minute
	t0 := time.Unix(0, 0)
	m.Add(t0, 800)
	m.Add(t0.Add(time.Second), 0)
	if r := m.Rate(); r != 0 {
		t.Fatalf("after the fall: %v", r)
	}
	m.Add(t0.Add(2*time.Second), 100)
	if r := m.Rate(); r != 100 {
		t.Fatalf("after a new sample: %v", r)
	}
}
