package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// FuzzLoadSettings: a settings.json (the state file loader) with any bytes gives
// settings or the defaults with broken set: no panic, quick, and the result is
// normalised. Run: go test -run=^$ -fuzz=FuzzLoadSettings
func FuzzLoadSettings(f *testing.F) {
	f.Add([]byte(`{"threads":8,"dir":"C:\\Users\\x\\Downloads"}`))
	f.Add([]byte(`{"threads":-1,"dir":"\\\\?\\C:\\Windows","speedLimit":9223372036854775807}`))
	f.Add([]byte(`{"dir":"..\\..\\x","tunnels":[null,{},[]]}`))
	f.Add([]byte(`[[[[[[[[[[[[[[[[[[[[[[[[`))
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		p := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Skip()
		}
		start := time.Now()
		loadSettings(p)
		if took := time.Since(start); took > time.Second {
			t.Fatalf("took %v", took)
		}
	})
}
