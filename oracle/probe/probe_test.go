package probe

import (
	"slices"
	"testing"
)

func TestCollect(t *testing.T) {
	Hit("before") // outside a collection: ignored
	got := Collect(func() {
		Hit("a")
		Hit("b")
		Hit("a")
	})
	Hit("after")
	want := []string{"a", "b"}
	if !Enabled {
		want = nil
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v (Enabled=%v)", got, want, Enabled)
	}
}
