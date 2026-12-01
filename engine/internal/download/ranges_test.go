package download

import (
	"reflect"
	"testing"
)

func TestOnDiskIsEndExclusive(t *testing.T) {
	t.Parallel()
	m := []Range{{10, 20}}
	for _, c := range []struct {
		start, end int64
		want       bool
	}{
		{0, 10, true},
		{5, 15, false},
		{19, 20, false},
		{20, 30, true},
	} {
		if got := onDisk(m, c.start, c.end); got != c.want {
			t.Fatalf("onDisk(%d,%d) = %v, want %v", c.start, c.end, got, c.want)
		}
	}
}

func TestSubtractRangesCutsAroundEachCut(t *testing.T) {
	t.Parallel()
	got := subtractRanges([]Range{{0, 100}}, []Range{{10, 20}, {50, 60}})
	if want := []Range{{0, 10}, {20, 50}, {60, 100}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("subtract = %v, want %v", got, want)
	}
	if got := subtractRanges([]Range{{0, 10}}, []Range{{0, 10}}); len(got) != 0 {
		t.Fatalf("cutting everything left %v", got)
	}
	in := []Range{{0, 10}}
	if got := subtractRanges(in, []Range{{20, 30}}); !reflect.DeepEqual(got, []Range{{0, 10}}) {
		t.Fatalf("cut outside left %v", got)
	}
	if !reflect.DeepEqual(in, []Range{{0, 10}}) {
		t.Fatalf("input changed to %v", in)
	}
}

func TestMergeRangesJoinsTouchingOnly(t *testing.T) {
	t.Parallel()
	got := mergeRanges([]Range{{20, 30}, {0, 10}, {10, 15}})
	if want := []Range{{0, 15}, {20, 30}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("merge = %v, want %v", got, want)
	}
	if got := mergeRanges([]Range{{0, 10}, {11, 20}}); !reflect.DeepEqual(got, []Range{{0, 10}, {11, 20}}) {
		t.Fatalf("a one-byte gap was joined: %v", got)
	}
}
