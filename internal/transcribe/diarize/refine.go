package diarize

import (
	"math"
	"time"
)

// Refine defaults, tuned on a real compressed Google Meet recording plus the
// synthetic benchmark (docs/transcribe.md).
const (
	DefaultShortTurn = 1500 * time.Millisecond
	DefaultMergeSim  = 0.6
	DefaultMinShare  = 0.03
)

// Refinement tunes the post-clustering clean-up. Zero values select the
// defaults; negative values disable the matching step.
type Refinement struct {
	ShortTurn time.Duration // turns shorter than this never found a cluster
	MergeSim  float32       // merge clusters whose centroids' cosine similarity exceeds this
	MinShare  float32       // absorb clusters with less than this share of speech
}

func (r Refinement) norm() Refinement {
	if r.ShortTurn == 0 {
		r.ShortTurn = DefaultShortTurn
	}
	if r.MergeSim == 0 {
		r.MergeSim = DefaultMergeSim
	}
	if r.MinShare == 0 {
		r.MinShare = DefaultMinShare
	}
	return r
}

// Refine post-processes clustered turns using one embedding per turn (nil =
// unavailable): short turns are re-assigned to the nearest long-turn
// centroid, near-identical clusters are merged and tiny clusters absorbed.
// It never changes turn boundaries.
func Refine(turns []Turn, emb [][]float32, rc Refinement) []Turn {
	rc = rc.norm()
	if len(turns) == 0 || len(emb) != len(turns) {
		return turns
	}
	out := append([]Turn(nil), turns...)
	unit := make([][]float32, len(emb))
	for i, e := range emb {
		unit[i] = normalize(e)
	}
	dur := func(i int) float64 { return (out[i].End - out[i].Start).Seconds() }
	type cl struct {
		sum  []float32
		time float64
	}
	build := func(anchorOnly bool) map[int]*cl {
		m := map[int]*cl{}
		for i, t := range out {
			c := m[t.Speaker]
			if c == nil {
				c = &cl{}
				m[t.Speaker] = c
			}
			if unit[i] == nil || (anchorOnly && rc.ShortTurn > 0 && out[i].End-out[i].Start < rc.ShortTurn) {
				continue
			}
			if c.sum == nil {
				c.sum = make([]float32, len(unit[i]))
			}
			w := float32(dur(i))
			for k, v := range unit[i] {
				c.sum[k] += w * v
			}
			c.time += dur(i)
		}
		return m
	}
	nearest := func(m map[int]*cl, v []float32, skip int) (best int, sim float32) {
		best, sim = -1, -2
		for id, c := range m {
			if id == skip || c.sum == nil {
				continue
			}
			if s := cosine(normalize(c.sum), v); s > sim || (s == sim && id < best) {
				best, sim = id, s
			}
		}
		return
	}
	// 1. short turns join the nearest anchor centroid.
	if rc.ShortTurn > 0 {
		m := build(true)
		for i := range out {
			if unit[i] == nil || out[i].End-out[i].Start >= rc.ShortTurn {
				continue
			}
			if b, _ := nearest(m, unit[i], -1); b >= 0 {
				out[i].Speaker = b
			}
		}
	}
	// 2. merge similar clusters, then absorb tiny ones.
	for {
		m := build(true)
		total := 0.0
		for i := range out {
			total += dur(i)
		}
		a, b, best := -1, -1, float32(-2)
		if rc.MergeSim > 0 {
			for x, cx := range m {
				if cx.sum == nil {
					continue
				}
				for y, cy := range m {
					if x >= y || cy.sum == nil {
						continue
					}
					if s := cosine(normalize(cx.sum), normalize(cy.sum)); s > best {
						a, b, best = x, y, s
					}
				}
			}
		}
		if a >= 0 && best > rc.MergeSim {
			relabel(out, b, a)
			continue
		}
		if rc.MinShare > 0 && len(m) > 1 {
			small, st := -1, math.MaxFloat64
			for id := range m {
				t := 0.0
				for i := range out {
					if out[i].Speaker == id {
						t += dur(i)
					}
				}
				if t < float64(rc.MinShare)*total && t < st {
					small, st = id, t
				}
			}
			if small >= 0 {
				c := m[small]
				tgt := -1
				if c.sum != nil {
					tgt, _ = nearest(m, normalize(c.sum), small)
				}
				if tgt < 0 {
					for id := range m {
						if id != small && (tgt < 0 || id < tgt) {
							tgt = id
						}
					}
				}
				relabel(out, small, tgt)
				continue
			}
		}
		break
	}
	return Renumber(out)
}

func relabel(t []Turn, from, to int) {
	for i := range t {
		if t[i].Speaker == from {
			t[i].Speaker = to
		}
	}
}

func normalize(v []float32) []float32 {
	if v == nil {
		return nil
	}
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	if s == 0 {
		return nil
	}
	n := float32(1 / math.Sqrt(s))
	o := make([]float32, len(v))
	for i, x := range v {
		o[i] = x * n
	}
	return o
}

func cosine(a, b []float32) float32 {
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}
