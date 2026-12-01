package icon

import (
	"bytes"
	"encoding/xml"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"sourdine/internal/brand"
)

func TestApp(t *testing.T) {
	for _, size := range []int{16, 32, 128, 256} {
		img := App(size)
		if img.Bounds().Dx() != size {
			t.Fatal("size")
		}
		if a := img.NRGBAAt(0, 0).A; a != 0 {
			t.Errorf("%d: corner should be transparent, alpha %d", size, a)
		}
		if a := img.NRGBAAt(size/2, size*85/100).A; a != 255 {
			t.Errorf("%d: body should be opaque, alpha %d", size, a)
		}
	}
	// The crest of the wave passes through the centre column: brass, not ink.
	img := App(256)
	found := false
	for y := 60; y < 200; y++ {
		c := img.NRGBAAt(128, y)
		if c.R > 200 && c.G > 150 && c.B < 160 {
			found = true
			break
		}
	}
	if !found {
		t.Error("no brass crest in the centre column")
	}
	if _, err := png.Decode(bytes.NewReader(PNG(img))); err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("SW_SCREENS"); dir != "" {
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "app-icon.png"), PNG(App(512)), 0o644)
	}
}

func TestTray(t *testing.T) {
	for _, on := range []bool{true, false} {
		if err := xml.Unmarshal(TraySVG(on), new(struct{})); err != nil {
			t.Fatalf("on=%v: %v", on, err)
		}
		for _, scale := range []int{1, 2} {
			img := TrayPNG(on, scale)
			if img.Bounds().Dx() != 18*scale {
				t.Fatalf("tray size %d", img.Bounds().Dx())
			}
			ink := 0
			for i := 0; i < len(img.Pix); i += 4 {
				if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 {
					t.Fatal("template icon must be black + alpha only")
				}
				if img.Pix[i+3] > 128 {
					ink++
				}
			}
			if ink < 20*scale*scale {
				t.Errorf("on=%v @%dx: only %d inked pixels", on, scale, ink)
			}
		}
	}
	if bytes.Equal(TraySVG(true), TraySVG(false)) {
		t.Error("on and bypass icons must differ")
	}
}

func TestSymbolSVG(t *testing.T) {
	if err := xml.Unmarshal(SymbolSVG(64, "#000"), new(struct{})); err != nil {
		t.Fatal(err)
	}
	if Violet != brand.Dark.Accent {
		t.Error("deprecated Violet should follow the brand accent")
	}
}
