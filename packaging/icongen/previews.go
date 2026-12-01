package main

import (
	"image"
	"image/color"
	"image/draw"
	"os"
	"path/filepath"

	"sourdine/internal/app/icon"
	"sourdine/internal/brand"
)

// upscale enlarges img by k with nearest neighbour (to inspect pixels).
func upscale(img image.Image, k int) *image.NRGBA {
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx()*k, b.Dy()*k))
	for y := 0; y < b.Dy()*k; y++ {
		for x := 0; x < b.Dx()*k; x++ {
			out.Set(x, y, img.At(b.Min.X+x/k, b.Min.Y+y/k))
		}
	}
	return out
}

// tint turns a template (alpha-only) icon into a coloured one.
func tint(img *image.NRGBA, c color.NRGBA) *image.NRGBA {
	out := image.NewNRGBA(img.Bounds())
	for i := 0; i < len(img.Pix); i += 4 {
		out.Pix[i], out.Pix[i+1], out.Pix[i+2] = c.R, c.G, c.B
		out.Pix[i+3] = uint8(int(img.Pix[i+3]) * int(c.A) / 255)
	}
	return out
}

func save(dir, name string, img image.Image) error {
	return os.WriteFile(filepath.Join(dir, name), icon.PNG(img), 0o644)
}

// menuBar draws the tray icons (on, off) on a fake menu bar strip, at the
// real 2x pixel size and also magnified.
func menuBar(dark bool) *image.NRGBA {
	bg, fg := color.NRGBA{0xEC, 0xEC, 0xEC, 0xFF}, color.NRGBA{0, 0, 0, 0xD9}
	if dark {
		bg, fg = color.NRGBA{0x24, 0x24, 0x28, 0xFF}, color.NRGBA{0xFF, 0xFF, 0xFF, 0xF2}
	}
	img := image.NewNRGBA(image.Rect(0, 0, 220, 48))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	x := 16
	for _, on := range []bool{true, false} {
		ic := tint(icon.TrayPNG(on, 2), fg)
		draw.Draw(img, ic.Bounds().Add(image.Pt(x, 6)), ic, image.Point{}, draw.Over)
		x += 52
	}
	ic1 := tint(icon.TrayPNG(true, 1), fg)
	draw.Draw(img, ic1.Bounds().Add(image.Pt(x+10, 15)), ic1, image.Point{}, draw.Over)
	ic2 := tint(icon.TrayPNG(false, 1), fg)
	draw.Draw(img, ic2.Bounds().Add(image.Pt(x+40, 15)), ic2, image.Point{}, draw.Over)
	return img
}

func writePreviews(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	shots := map[string]image.Image{
		"app-1024.png":      icon.App(1024),
		"app-128.png":       icon.App(128),
		"app-32.png":        icon.App(32),
		"app-16.png":        icon.App(16),
		"app-32-x8.png":     upscale(icon.App(32), 8),
		"app-16-x16.png":    upscale(icon.App(16), 16),
		"tray-on@1x.png":    icon.TrayPNG(true, 1),
		"tray-on@2x.png":    icon.TrayPNG(true, 2),
		"tray-off@1x.png":   icon.TrayPNG(false, 1),
		"tray-off@2x.png":   icon.TrayPNG(false, 2),
		"menubar-light.png": upscale(menuBar(false), 3),
		"menubar-dark.png":  upscale(menuBar(true), 3),
	}
	// Small sizes side by side on both a light and a dark desktop.
	strip := image.NewNRGBA(image.Rect(0, 0, 2*(128+64+32+16+5*16), 160))
	half := strip.Bounds().Dx() / 2
	draw.Draw(strip, image.Rect(0, 0, half, 160), image.NewUniform(color.NRGBA{0xE9, 0xE7, 0xE3, 0xFF}), image.Point{}, draw.Src)
	draw.Draw(strip, image.Rect(half, 0, 2*half, 160), image.NewUniform(brand.Dark.Base), image.Point{}, draw.Src)
	for side := 0; side < 2; side++ {
		x := side*half + 16
		for _, s := range []int{128, 64, 32, 16} {
			ic := icon.App(s)
			draw.Draw(strip, ic.Bounds().Add(image.Pt(x, (160-s)/2)), ic, image.Point{}, draw.Over)
			x += s + 16
		}
	}
	shots["app-sizes.png"] = upscale(strip, 2)
	shots["board.png"] = board()
	for name, img := range shots {
		if err := save(dir, name, img); err != nil {
			return err
		}
	}
	return nil
}
