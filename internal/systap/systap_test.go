//go:build darwin

package systap

import (
	"math"
	"sync"
	"testing"
)

func TestMixToMono(t *testing.T) {
	f := newFake(1024, 2)
	defer f.free()
	// one interleaved stereo buffer: L=1, R=0 -> 0.5
	in := make([]float32, 2*100)
	for i := 0; i < 100; i++ {
		in[2*i] = 1
	}
	f.feed(1, 2, 100, in)
	// two mono buffers (non-interleaved): 0.2 and 0.6 -> 0.4
	in2 := make([]float32, 2*50)
	for i := 0; i < 50; i++ {
		in2[2*i], in2[2*i+1] = 0.2, 0.6
	}
	f.feed(2, 1, 50, in2)
	out := make([]float32, 400)
	n := f.read(out)
	if n != 150 {
		t.Fatalf("read %d samples, want 150", n)
	}
	for i := 0; i < 100; i++ {
		if out[i] != 0.5 {
			t.Fatalf("stereo mix [%d] = %v, want 0.5", i, out[i])
		}
	}
	for i := 100; i < 150; i++ {
		if math.Abs(float64(out[i])-0.4) > 1e-6 {
			t.Fatalf("planar mix [%d] = %v, want 0.4", i, out[i])
		}
	}
	if f.read(out) != 0 {
		t.Fatal("ring should be empty")
	}
}

func TestRingOverflowCountsDrops(t *testing.T) {
	f := newFake(256, 1)
	defer f.free()
	in := make([]float32, 300)
	for i := range in {
		in[i] = float32(i)
	}
	f.feed(1, 1, 300, in)
	if d := f.dropped(); d != 44 {
		t.Fatalf("dropped = %d, want 44", d)
	}
	out := make([]float32, 512)
	n := f.read(out)
	if n != 256 || out[0] != 0 || out[255] != 255 {
		t.Fatalf("got %d samples, first %v last %v", n, out[0], out[n-1])
	}
}

// TestRingConcurrent: producer (like the IOProc) and consumer on two
// goroutines; samples arrive in order, none invented (run with -race:
// the ring is C memory, so this mostly checks ordering).
func TestRingConcurrent(t *testing.T) {
	f := newFake(4096, 1)
	defer f.free()
	const total = 128 * 1500
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]float32, 128)
		for v := 0; v < total; {
			for i := range buf {
				buf[i] = float32(v + i)
			}
			f.feed(1, 1, len(buf), buf)
			v += len(buf)
		}
	}()
	out := make([]float32, 1000)
	next := float32(0)
	got := 0
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for finished := false; ; {
		select {
		case <-done:
			finished = true
		default:
		}
		n := f.read(out)
		for _, v := range out[:n] {
			if v < next {
				t.Fatalf("sample %v out of order (expected >= %v)", v, next)
			}
			next = v + 1
		}
		got += n
		if finished && n == 0 {
			break
		}
	}
	if uint64(got)+f.dropped() != total {
		t.Fatalf("got %d + dropped %d != %d", got, f.dropped(), total)
	}
}

func TestOSStatusText(t *testing.T) {
	if s := osStatus(0x21686f67); s != "OSStatus 560492391 ('!hog')" {
		t.Fatal(s)
	}
	if s := osStatus(-50); s != "OSStatus -50" {
		t.Fatal(s)
	}
}
