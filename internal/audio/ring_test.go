package audio

import (
	"sync"
	"testing"
)

func TestRingWrapAround(t *testing.T) {
	r := newRing(8)
	if r.Cap() != 8 {
		t.Fatalf("cap = %d, want 8", r.Cap())
	}
	next := float32(0)
	expect := float32(0)
	buf := make([]float32, 5)
	for round := 0; round < 100; round++ {
		in := []float32{next, next + 1, next + 2, next + 3, next + 4}
		if n := r.Write(in); n != 5 {
			t.Fatalf("round %d: wrote %d", round, n)
		}
		next += 5
		if n := r.Read(buf); n != 5 {
			t.Fatalf("round %d: read %d", round, n)
		}
		for _, v := range buf {
			if v != expect {
				t.Fatalf("round %d: got %v want %v", round, v, expect)
			}
			expect++
		}
	}
	if r.Overflows() != 0 || r.Underruns() != 0 {
		t.Fatalf("unexpected counters: over=%d under=%d", r.Overflows(), r.Underruns())
	}
}

func TestRingOverflowUnderrun(t *testing.T) {
	r := newRing(8)
	if n := r.Write(make([]float32, 6)); n != 6 {
		t.Fatal(n)
	}
	if n := r.Write([]float32{1, 2, 3, 4}); n != 2 {
		t.Fatalf("overflow write stored %d, want 2", n)
	}
	if r.Overflows() != 1 {
		t.Fatalf("overflows = %d", r.Overflows())
	}
	if n := r.DropOldest(3); n != 3 || r.Len() != 5 || r.Overflows() != 2 {
		t.Fatalf("drop: n=%d len=%d over=%d", n, r.Len(), r.Overflows())
	}
	out := []float32{9, 9, 9, 9, 9, 9, 9, 9}
	if n := r.Read(out); n != 5 {
		t.Fatalf("short read got %d", n)
	}
	if r.Underruns() != 1 {
		t.Fatalf("underruns = %d", r.Underruns())
	}
	if out[3] != 1 || out[4] != 2 || out[5] != 0 || out[7] != 0 {
		t.Fatalf("short read must end with the newest samples then zeros: %v", out)
	}
}

// TestRingConcurrent runs a real producer and consumer goroutine; run with
// -race. Every sample must arrive exactly once and in order.
func TestRingConcurrent(t *testing.T) {
	r := newRing(1024)
	const total = 2_000_000
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		buf := make([]float32, 97)
		next := 0
		for next < total {
			k := min(len(buf), total-next)
			for i := 0; i < k; i++ {
				buf[i] = float32(next + i)
			}
			n := r.Write(buf[:k]) // partial writes when full: retry the rest
			next += n
		}
	}()
	errc := make(chan string, 1)
	go func() {
		defer wg.Done()
		buf := make([]float32, 61)
		expect := 0
		for expect < total {
			want := min(r.Len(), len(buf), total-expect)
			if want == 0 {
				continue
			}
			n := r.Read(buf[:want])
			for i := 0; i < n; i++ {
				if buf[i] != float32(expect) {
					select {
					case errc <- "out of order":
					default:
					}
					return
				}
				expect++
			}
		}
	}()
	wg.Wait()
	select {
	case e := <-errc:
		t.Fatal(e)
	default:
	}
	if r.Underruns() != 0 {
		t.Fatalf("reader only read what was available, underruns = %d", r.Underruns())
	}
}
