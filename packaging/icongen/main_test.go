package main

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/fyne-io/oksvg"
	"github.com/srwiley/rasterx"

	"sourdine/internal/app/icon"
)

// TestAssets writes the SVG kit and the previews, then rasterises every
// SVG with oksvg (the renderer Fyne uses) to prove they parse and draw.
// Set SW_BRAND=dir to keep the SVG renders as PNGs.
func TestAssets(t *testing.T) {
	dir := t.TempDir()
	if err := writeAssets(dir); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.svg"))
	if len(files) < 9 {
		t.Fatalf("only %d SVG files", len(files))
	}
	out := os.Getenv("SW_BRAND")
	for _, f := range files {
		b, _ := os.ReadFile(f)
		ic, err := oksvg.ReadIconStream(bytes.NewReader(b), oksvg.StrictErrorMode)
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
			continue
		}
		w, h := int(ic.ViewBox.W), int(ic.ViewBox.H)
		if w < 64 {
			w, h = w*16, h*16
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		ic.SetTarget(0, 0, float64(w), float64(h))
		ic.Draw(rasterx.NewDasher(w, h, rasterx.NewScannerGV(w, h, img, img.Bounds())), 1)
		opaque := 0
		for i := 3; i < len(img.Pix); i += 4 {
			if img.Pix[i] > 128 {
				opaque++
			}
		}
		if opaque == 0 {
			t.Errorf("%s renders empty", filepath.Base(f))
		}
		if out != "" {
			os.MkdirAll(out, 0o755)
			os.WriteFile(filepath.Join(out, "svg-"+filepath.Base(f)+".png"), icon.PNG(img), 0o644)
		}
	}
}

func TestPreviews(t *testing.T) {
	dir := t.TempDir()
	if err := writePreviews(dir); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"board.png", "app-1024.png", "tray-on@2x.png", "tray-off@1x.png"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Error(err)
		}
	}
}
