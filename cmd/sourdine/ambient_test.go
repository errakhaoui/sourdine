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
	"fyne.io/fyne/v2/test"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	fx "golang.org/x/image/math/fixed"
)

func TestAmbientModel(t *testing.T) {
	for _, dock := range []bool{false, true} {
		m := newAmbientModel(dock)
		for i := 0; i < 300; i++ {
			lv := 0.0
			if i%60 < 30 {
				lv = 0.8
			}
			m.setLevel(lv)
			m.step(1.0 / ambientFPS)
		}
		r, g, b := m.field(0.5, 0.9, pal.Base, pal.Raised)
		if r > 255 || g > 255 || b > 255 || r < 0 || math.IsNaN(r+g+b) {
			t.Errorf("dock=%v: field out of range %v %v %v", dock, r, g, b)
		}
	}
}

func TestHaloEnvelope(t *testing.T) {
	r0, b0 := haloEnvelope(0)
	if b0 > 0.05 || r0 != haloSmall {
		t.Errorf("silence should be nearly plain: r %.2f b %.3f", r0, b0)
	}
	pr, pb := r0, b0
	for l := 0.05; l <= 1.0001; l += 0.05 {
		r, b := haloEnvelope(l)
		if r < pr || b < pb {
			t.Fatalf("not monotonic at %.2f", l)
		}
		pr, pb = r, b
	}
	if _, b1 := haloEnvelope(1); b1 < 6*b0 {
		t.Errorf("full voice should be much brighter: %.3f vs %.3f", b1, b0)
	}
	if r, _ := haloEnvelope(7); r > haloSmall+haloGrow+1e-9 {
		t.Error("level not clamped")
	}
	// ballistics: ~35 ms attack, ~300 ms release (time constants).
	m := newAmbientModel(false)
	m.setLevel(1)
	for i := 0; i < 3; i++ { // 100 ms
		m.step(1.0 / ambientFPS)
	}
	if m.level < 0.9 {
		t.Errorf("attack too slow: %.2f after 100 ms", m.level)
	}
	for i := 0; i < 15; i++ {
		m.step(1.0 / ambientFPS)
	}
	m.setLevel(0)
	for i := 0; i < 3; i++ { // 100 ms
		m.step(1.0 / ambientFPS)
	}
	if m.level < 0.6 || m.level > 0.85 {
		t.Errorf("release not ~300 ms: %.2f after 100 ms", m.level)
	}
	for i := 0; i < 90; i++ { // 3 s
		m.step(1.0 / ambientFPS)
	}
	if m.level > 0.02 {
		t.Errorf("did not settle: %.3f", m.level)
	}
}

// TestHaloScreens (halo always on) writes build/screens/bg-d-window-{0,30,70,100}.png,
// bg-d-dock-{0,30,70,100}.png and the contact sheet bg-d-sheet.png.
func TestHaloScreens(t *testing.T) {
	withLang(t, "fr")
	st := activeStatus()
	st.Meeting.Enabled = true
	names := []string{"0", "30", "70", "100"}
	levels := []float64{0, 0.3, 0.7, 1}
	var wins, docks []image.Image
	for i, lv := range levels {
		a := test.NewApp()
		a.Settings().SetTheme(sourdineTheme{})
		v := newSettingsView(&fakeCtrl{st: st})
		w := a.NewWindow("Sourdine")
		w.SetContent(v.content)
		w.SetPadded(false)
		w.Resize(fyne.NewSize(winDefaultW, winDefaultH))
		v.update()
		v.ambient.m.setLevel(lv)
		v.ambient.Advance(3)
		capture(t, w, "bg-d-window-"+names[i])
		wins = append(wins, w.Canvas().Capture())
		a.Quit()

		da := test.NewApp()
		da.Settings().SetTheme(sourdineTheme{})
		d := newDockView(&fakeCtrl{st: st}, func() {})
		dw := da.NewWindow(dockTitle)
		dw.SetContent(d.content)
		dw.SetPadded(false)
		dw.Resize(dockSize)
		d.apply(st)
		d.ambient.m.setLevel(lv)
		d.ambient.Advance(3)
		capture(t, dw, "bg-d-dock-"+names[i])
		docks = append(docks, dw.Canvas().Capture())
		da.Quit()
	}
	writeSheet(t, wins, docks, []string{"silence", "30 %", "70 %", "100 %"})
}

func writeSheet(t *testing.T, wins, docks []image.Image, labels []string) {
	t.Helper()
	wb, db := wins[0].Bounds(), docks[0].Bounds()
	const pad, lab = 24, 34
	W := 2*wb.Dx() + 3*pad
	H := 2*(wb.Dy()+lab) + 2*(db.Dy()+lab) + 5*pad
	out := image.NewRGBA(image.Rect(0, 0, W, H))
	draw.Draw(out, out.Bounds(), image.NewUniform(color.RGBA{0x08, 0x08, 0x0a, 0xff}), image.Point{}, draw.Src)
	text := func(s string, x, y int) { // 13 px font, drawn 2x
		tmp := image.NewRGBA(image.Rect(0, 0, 120, 16))
		d := &font.Drawer{Dst: tmp, Src: image.NewUniform(color.RGBA{0xc4, 0xc9, 0xd4, 0xff}),
			Face: basicfont.Face7x13, Dot: fx.P(0, 12)}
		d.DrawString(s)
		for yy := 0; yy < 32; yy++ {
			for xx := 0; xx < 240; xx++ {
				if c := tmp.RGBAAt(xx/2, yy/2); c.A != 0 {
					out.Set(x+xx, y+4+yy, c)
				}
			}
		}
	}
	y := pad
	for i, im := range wins {
		x := pad + (i%2)*(wb.Dx()+pad)
		if i == 2 {
			y += wb.Dy() + lab + pad
		}
		text(labels[i], x, y)
		draw.Draw(out, im.Bounds().Add(image.Pt(x, y+lab)), im, im.Bounds().Min, draw.Src)
	}
	y += wb.Dy() + lab + pad
	for i, im := range docks {
		x := pad + (i%2)*(wb.Dx()+pad)
		if i == 2 {
			y += db.Dy() + lab + pad
		}
		text(labels[i], x, y)
		draw.Draw(out, im.Bounds().Add(image.Pt(x, y+lab)), im, im.Bounds().Min, draw.Over)
	}
	f, err := os.Create(filepath.Join(screensDir(t), "bg-d-sheet.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, out); err != nil {
		t.Fatal(err)
	}
}
