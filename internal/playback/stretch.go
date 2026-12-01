package playback

import "math"

// WSOLA time-stretch parameters at 16 kHz.
const (
	wsFrame  = 512 // window length (32 ms)
	wsHop    = wsFrame / 2
	wsSearch = 160 // +-10 ms alignment search
)

var wsWin = func() []float32 {
	w := make([]float32, wsFrame)
	for i := range w {
		w[i] = float32(0.5 - 0.5*math.Cos(2*math.Pi*(float64(i)+0.5)/wsFrame))
	}
	return w
}()

// wsola produces pitch-preserving time-compressed audio from a 16 kHz source.
type wsola struct {
	src   []int16
	speed float64
	ap    float64 // ideal analysis position of the next frame
	prev  int     // start of the previously chosen frame, -1 at start
	tail  [wsHop]float32
	first bool
}

func newWSOLA(src []int16, speed float64, pos int) *wsola {
	return &wsola{src: src, speed: speed, ap: float64(pos), prev: -1, first: true}
}

func (w *wsola) at(i int) float32 {
	if i < 0 || i >= len(w.src) {
		return 0
	}
	return float32(w.src[i]) / 32768
}

// next appends wsHop output samples to dst and returns it, plus the amount of
// input (in samples) the hop covers. done is true once the source is exhausted.
func (w *wsola) next(dst []float32) (out []float32, consumed float64, done bool) {
	if int(w.ap) >= len(w.src) {
		return dst, 0, true
	}
	t := int(math.Round(w.ap))
	best := t
	if w.prev >= 0 {
		// natural continuation of the previous frame
		nat := w.prev + wsHop
		bestC := math.Inf(-1)
		for d := -wsSearch; d <= wsSearch; d += 2 {
			c := t + d
			if c < 0 {
				continue
			}
			var s float64
			for i := 0; i < wsHop; i += 2 {
				s += float64(w.at(nat+i)) * float64(w.at(c+i))
			}
			if s > bestC {
				bestC, best = s, c
			}
		}
	}
	// Overlap-add: first half completes the previous tail, second half is saved.
	for i := 0; i < wsHop; i++ {
		v := w.at(best+i) * wsWin[i]
		if w.first {
			v = w.at(best + i) // no fade-in on the very first hop
		} else {
			v += w.tail[i]
		}
		dst = append(dst, v)
	}
	for i := 0; i < wsHop; i++ {
		w.tail[i] = w.at(best+wsHop+i) * wsWin[wsHop+i]
	}
	w.first = false
	w.prev = best
	w.ap += w.speed * wsHop
	return dst, w.speed * wsHop, false
}
