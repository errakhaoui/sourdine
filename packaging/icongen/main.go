// Command icongen writes Sourdine's 1024x1024 app icon PNG (used by
// build-app.sh to make the .icns).
//
//	go run ./packaging/icongen -o icon_1024.png
//	go run ./packaging/icongen -previews build/brand -assets docs/brand/assets
//
// -previews renders icon/tray previews and the brand board (board.png);
// -assets writes the SVG logo files.
package main

import (
	"flag"
	"log"
	"os"

	"sourdine/internal/app/icon"
)

func main() {
	out := flag.String("o", "icon_1024.png", "output PNG")
	size := flag.Int("size", 1024, "size in pixels")
	previews := flag.String("previews", "", "if set, write brand previews and board.png to this directory instead")
	assets := flag.String("assets", "", "if set, write SVG logo assets to this directory")
	flag.Parse()
	if *previews != "" || *assets != "" {
		if *assets != "" {
			if err := writeAssets(*assets); err != nil {
				log.Fatal(err)
			}
		}
		if *previews != "" {
			if err := writePreviews(*previews); err != nil {
				log.Fatal(err)
			}
		}
		return
	}
	if err := os.WriteFile(*out, icon.PNG(icon.App(*size)), 0o644); err != nil {
		log.Fatal(err)
	}
}
