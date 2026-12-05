package catalog

import (
	"slices"
	"testing"
)

func TestFuse(t *testing.T) {
	// A document in both lists goes first; on equal places the first list wins.
	got := fuse([]string{"a", "b", "c"}, []string{"x", "b"})
	if want := []string{"b", "a", "x", "c"}; !slices.Equal(got, want) {
		t.Errorf("fuse = %v, want %v", got, want)
	}
	if got := fuse(nil, []string{"x"}); !slices.Equal(got, []string{"x"}) {
		t.Errorf("one empty list: %v", got)
	}
}

func TestSimilarity(t *testing.T) {
	v := encodeVector([]float32{0.6, 0.8})
	if s := similarity(v, []float32{0.6, 0.8}); s < 0.999 || s > 1.001 {
		t.Errorf("a vector with itself: %f", s)
	}
	if s := similarity(v, []float32{1, 0, 0}); s != 0 {
		t.Errorf("vectors of different sizes compare: %f", s)
	}
}
