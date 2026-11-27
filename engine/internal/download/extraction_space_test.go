package download

import (
	"errors"
	"testing"

	"downloadmanagersquared/engine/internal/archive"
)

// An archive that says it unpacks to nearly 2^60 bytes needs more room than a
// drive has, and the sum with the margin doesn't wrap round to a small number.
func TestAHugeDeclaredSizeNeedsMoreRoomThanTheDriveHas(t *testing.T) {
	was := freeSpace
	t.Cleanup(func() { freeSpace = was })
	freeSpace = func(string) (int64, error) { return 8 << 40, nil } // 8 TiB free
	for _, total := range []int64{1 << 50, 1<<60 - 1} {
		a := &archive.Archive{Total: total, LargestCompressed: 1 << 40}
		need := spaceNeeded(a, nil)
		if need < total {
			t.Fatalf("total %d: need wrapped to %d", total, need)
		}
		var p *pauseError
		if err := checkSpace(t.TempDir(), need); !errors.As(err, &p) {
			t.Fatalf("total %d: checkSpace %v, want a pause for lack of room", total, err)
		}
	}
}
