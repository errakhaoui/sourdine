package main

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
)

// speechLevel is a plausible mic level: syllable bursts.
func speechLevel(t float64) float64 {
	env := 0.5 + 0.5*math.Sin(t*2.3)
	syl := math.Pow(math.Abs(math.Sin(t*9.5)), 1.4)
	return math.Min(1, 0.12+0.8*env*syl)
}

// run advances the model by secs at 60 fps with the speech level.
func (m *pillModel) run(secs float64, loud bool) {
	n := int(secs * 60)
	for i := 0; i < n; i++ {
		lv := 0.0
		if loud {
			lv = speechLevel(m.clock)
		}
		m.step(1.0/60, lv)
	}
}

func TestPillListeningFollowsLevel(t *testing.T) {
	var m pillModel
	m.setMode(pillListening)
	m.run(0.4, false)
	quiet := m.barHeight(5)
	for i := 0; i < 60; i++ {
		m.step(1.0/60, 0.9)
	}
	loud := m.barHeight(5)
	if quiet > pillDotH+1 || loud < 16 {
		t.Errorf("bar heights quiet %.1f loud %.1f", quiet, loud)
	}
	// Symmetric: bar i mirrors bar 11-i.
	for i := 0; i < pillBars/2; i++ {
		if a, b := m.barHeight(i), m.barHeight(pillBars-1-i); math.Abs(a-b) > 1e-9 {
			t.Errorf("bars %d/%d: %.2f vs %.2f", i, pillBars-1-i, a, b)
		}
	}
	if m.alpha < 0.99 {
		t.Errorf("alpha %.2f after 0.4 s", m.alpha)
	}
	// Heights never exceed the pill.
	for i := range m.bars {
		if h := m.barHeight(i); h > pillMaxH+0.01 || h < pillDotH-0.01 {
			t.Errorf("bar %d height %.1f out of range", i, h)
		}
	}
}

func TestPillLifecycle(t *testing.T) {
	for _, reduce := range []bool{false, true} {
		for _, end := range []pillMode{pillSuccess, pillError, pillFading} {
			m := pillModel{reduce: reduce}
			m.setMode(pillListening)
			m.run(0.5, true)
			m.setMode(pillTranscribing)
			m.run(0.5, true)
			if m.morph < 0.99 {
				t.Errorf("reduce=%v: bars did not collapse (%.2f)", reduce, m.morph)
			}
			m.setMode(end)
			shook := false
			for i := 0; i < 120 && !m.done(); i++ {
				m.step(1.0/60, 0)
				if m.shakeX != 0 {
					shook = true
				}
			}
			if !m.done() {
				t.Errorf("reduce=%v %v: never hid", reduce, end)
			}
			if wantShake := end == pillError && !reduce; shook != wantShake {
				t.Errorf("reduce=%v %v: shook=%v, want %v", reduce, end, shook, wantShake)
			}
		}
	}
}

func TestPillSuccessDuration(t *testing.T) {
	var m pillModel
	m.setMode(pillSuccess)
	m.morph = 1
	n := 0
	for ; !m.done() && n < 600; n++ {
		m.step(1.0/60, 0)
	}
	if secs := float64(n) / 60; secs < 0.5 || secs > 0.9 {
		t.Errorf("success lasts %.2f s", secs)
	}
}

func TestPillShimmerSweeps(t *testing.T) {
	var m pillModel
	m.setMode(pillTranscribing)
	m.morph = 1
	peak := func() int {
		best, bi := -1.0, 0
		for i := 0; i < pillBars; i++ {
			if s := m.shimmer(i); s > best {
				best, bi = s, i
			}
		}
		return bi
	}
	m.t = 0.35 * pillShimmerLoop
	a := peak()
	m.t = 0.7 * pillShimmerLoop
	b := peak()
	if b <= a {
		t.Errorf("shimmer peak %d then %d: does not sweep left to right", a, b)
	}
	m.reduce = true
	if m.shimmer(3) != 0 {
		t.Error("no shimmer with reduced motion")
	}
}

// ---- screenshots ---------------------------------------------------------------

// pillFrame renders the pill on a desktop-like backdrop at 2x.
func pillFrame(t *testing.T, v *pillView) image.Image {
	t.Helper()
	pad := float32(18)
	bgTop := canvas.NewLinearGradient(color.NRGBA{0x3b, 0x44, 0x57, 0xff}, color.NRGBA{0x1d, 0x21, 0x2b, 0xff}, 0)
	sz := fyne.NewSize(pillSize.Width+2*pad, pillSize.Height+2*pad)
	v.content.Move(fyne.NewPos(pad, pad))
	w := test.NewWindow(container.NewWithoutLayout(bgTop, v.content))
	t.Cleanup(w.Close)
	bgTop.Resize(sz)
	w.SetPadded(false)
	w.Resize(sz)
	if c, ok := w.Canvas().(interface{ SetScale(float32) }); ok {
		c.SetScale(2)
	}
	return w.Canvas().Capture()
}

// TestPillScreens writes build/screens/dictation-*.png: one frame per
// state, and dictation-sheet.png with all of them.
func TestPillScreens(t *testing.T) {
	a := test.NewApp()
	t.Cleanup(a.Quit)
	a.Settings().SetTheme(sourdineTheme{})
	dir := screensDir(t)

	type shot struct {
		name string
		prep func(m *pillModel)
	}
	listen := func(secs float64) func(*pillModel) {
		return func(m *pillModel) { m.setMode(pillListening); m.run(secs, true) }
	}
	shots := []shot{
		{"listening-a", listen(1.31)},
		{"listening-b", listen(1.62)},
		{"listening-c", listen(2.05)},
		{"transcribing-a", func(m *pillModel) { listen(1.5)(m); m.setMode(pillTranscribing); m.run(0.1, true) }},
		{"transcribing-b", func(m *pillModel) { listen(1.5)(m); m.setMode(pillTranscribing); m.run(0.75, true) }},
		{"transcribing-c", func(m *pillModel) { listen(1.5)(m); m.setMode(pillTranscribing); m.run(1.0, true) }},
		{"success-draw", func(m *pillModel) {
			listen(1.5)(m)
			m.setMode(pillTranscribing)
			m.run(0.8, true)
			m.setMode(pillSuccess)
			m.run(0.09, false)
		}},
		{"success", func(m *pillModel) {
			listen(1.5)(m)
			m.setMode(pillTranscribing)
			m.run(0.8, true)
			m.setMode(pillSuccess)
			m.run(0.3, false)
		}},
		{"error", func(m *pillModel) {
			listen(1.5)(m)
			m.setMode(pillTranscribing)
			m.run(0.8, true)
			m.setMode(pillError)
			m.run(0.25, false)
		}},
		{"reduced-listening", func(m *pillModel) { m.reduce = true; listen(1.4)(m) }},
		{"reduced-transcribing", func(m *pillModel) { m.reduce = true; listen(1.4)(m); m.setMode(pillTranscribing); m.run(0.5, true) }},
	}
	var frames []image.Image
	for _, s := range shots {
		v := newPillView()
		s.prep(&v.m)
		v.draw()
		img := pillFrame(t, v)
		frames = append(frames, img)
		f, err := os.Create(filepath.Join(dir, "dictation-"+s.name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, img)
		f.Close()
	}
	// Contact sheet: 3 columns.
	b := frames[0].Bounds()
	cols := 3
	rows := (len(frames) + cols - 1) / cols
	sheet := image.NewRGBA(image.Rect(0, 0, b.Dx()*cols, b.Dy()*rows))
	for i, img := range frames {
		draw.Draw(sheet, image.Rect((i%cols)*b.Dx(), (i/cols)*b.Dy(), (i%cols+1)*b.Dx(), (i/cols+1)*b.Dy()), img, b.Min, draw.Src)
	}
	f, err := os.Create(filepath.Join(dir, "dictation-sheet.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, sheet)
}
