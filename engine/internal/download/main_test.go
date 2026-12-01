package download

import (
	"os"
	"testing"
	"time"
)

// TestMain runs the loops faster than a real download does: each tick waited for
// costs the tests a second per download, and what a tick does is the same.
func TestMain(m *testing.M) {
	tickEvery, stepEvery = 10*time.Millisecond, 10*time.Millisecond
	os.Exit(m.Run())
}
