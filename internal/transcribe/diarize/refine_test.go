package diarize

import (
	"testing"
	"time"
)

func TestRefine(t *testing.T) {
	s := time.Second
	turns := []Turn{
		{0, 10 * s, 0}, {10 * s, 20 * s, 1}, {20 * s, 30 * s, 2}, // 2 ~ 0 (merge)
		{30 * s, 31 * s, 3}, // short: joins nearest
		{31 * s, 41 * s, 1},
	}
	emb := [][]float32{{1, 0}, {0, 1}, {0.99, 0.1}, {0.05, 1}, {0, 1}}
	got := Refine(turns, emb, Refinement{})
	want := []int{0, 1, 0, 1, 1}
	for i, g := range got {
		if g.Speaker != want[i] {
			t.Fatalf("turn %d: speaker %d, want %d (%v)", i, g.Speaker, want[i], got)
		}
	}
}
