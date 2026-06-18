// Command icon-preview builds a single-channel-SDF icon atlas from real
// monochrome PNG icons and writes two verification images:
//
//	preview_icons_atlas.png - the raw packed SDF atlas
//	preview_icons.png       - several icons reconstructed at 192x192, black on
//	                          white, composited into a row
//
// The reconstructed icons must be clearly recognizable and crisp, proving the
// image-based SDF is correct. The icon directory is chosen with -dir.
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"sort"

	"github.com/christerso/msdf"
)

func main() {
	dir := flag.String("dir", "/home/christer/Desktop/transparent_flaticon_icons", "directory of PNG icons")
	flag.Parse()

	// Candidate icons to look for; only the ones present are used.
	want := []string{
		"home", "user", "search", "envelope", "phone_call",
		"instagram", "facebook", "bell", "heart", "star",
		"settings", "clock", "camera", "trash", "calendar",
	}

	named, err := msdf.LoadPNGIcons(*dir, want)
	must(err)

	found := make([]string, 0, len(named))
	for name := range named {
		found = append(found, name)
	}
	sort.Strings(found)
	fmt.Printf("requested %d icons, found %d in %s\n", len(want), len(found), *dir)
	fmt.Printf("found/used: %v\n", found)
	if len(found) == 0 {
		fmt.Fprintln(os.Stderr, "no icons found; nothing to do")
		os.Exit(1)
	}

	atlas, err := msdf.GenerateIconAtlas(named, 64, 6, 2)
	must(err)

	// (a) raw atlas.
	writePNG("/home/christer/repos/msdf/preview_icons_atlas.png", atlas.Image)
	fmt.Printf("atlas: %dx%d, %d icons, cell=%d, pxRange=%.0f\n",
		atlas.Image.Bounds().Dx(), atlas.Image.Bounds().Dy(),
		len(atlas.Icons), atlas.CellSize, atlas.PxRange)

	// (b) reconstruct a selection at 192x192, black on white, in a row.
	const cell = 192
	const margin = 16
	// Prefer the recognizable shapes first, then fill with whatever else exists.
	order := orderedSelection(found, []string{
		"home", "user", "search", "envelope", "phone_call",
		"instagram", "facebook", "bell", "heart", "star", "settings", "clock",
	}, 12)

	rowW := len(order)*(cell+margin) + margin
	rowH := cell + 2*margin
	out := image.NewRGBA(image.Rect(0, 0, rowW, rowH))
	for i := 0; i < len(out.Pix); i += 4 {
		out.Pix[i+0] = 255
		out.Pix[i+1] = 255
		out.Pix[i+2] = 255
		out.Pix[i+3] = 255
	}

	x := margin
	for _, name := range order {
		mask := atlas.ReconstructIcon(name, cell, cell)
		compositeBlackOnWhite(out, mask, x, margin)
		x += cell + margin
	}

	writePNG("/home/christer/repos/msdf/preview_icons.png", out)
	fmt.Printf("reconstructed row: %v\n", order)
	fmt.Println("wrote preview_icons_atlas.png, preview_icons.png")
}

// orderedSelection returns up to max names, taking preferred ones first (in the
// given order, if present), then any remaining found names.
func orderedSelection(found, preferred []string, max int) []string {
	has := make(map[string]bool, len(found))
	for _, n := range found {
		has[n] = true
	}
	used := make(map[string]bool)
	out := make([]string, 0, max)
	for _, p := range preferred {
		if has[p] && !used[p] {
			out = append(out, p)
			used[p] = true
			if len(out) == max {
				return out
			}
		}
	}
	for _, n := range found {
		if !used[n] {
			out = append(out, n)
			used[n] = true
			if len(out) == max {
				return out
			}
		}
	}
	return out
}

// compositeBlackOnWhite draws a grayscale coverage mask as black ink on white.
func compositeBlackOnWhite(dst *image.RGBA, mask *image.Gray, ox, oy int) {
	b := mask.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			cov := float64(mask.GrayAt(x, y).Y) / 255.0
			v := uint8(math.Round(255 * (1 - cov)))
			dst.SetRGBA(ox+x, oy+y, color.RGBA{v, v, v, 255})
		}
	}
}

func writePNG(path string, img image.Image) {
	f, err := os.Create(path)
	must(err)
	defer f.Close()
	must(png.Encode(f, img))
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
