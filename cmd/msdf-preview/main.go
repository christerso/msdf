// Command msdf-preview generates an MTSDF atlas from a TrueType font and writes
// three verification images:
//
//	preview_atlas.png   - the raw atlas (RGB = MSDF channels)
//	preview_text.png    - a sample string reconstructed via median-of-three
//	preview_effects.png - the string rendered fill / fill+outline / glow,
//	                      proving the alpha (true SDF) channel is correct.
//
// The font is chosen with -font (any .ttf path); without it a free system font
// is used. Commercial fonts are read from their original path at preview time
// only and are never copied into this repo.
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"

	"github.com/christerso/msdf"
)

// previewString exercises sharp corners (I, n, d, u, A, W-like stems, %, digits)
// and curves (g, @, 6, 0, p, s) plus a space, mimicking a real game UI label.
const previewString = "Industry Ag@ 60fps"

// systemFontCandidates are free fonts used when -font is not supplied, so the
// repo stays self-contained and does not depend on any commercial font.
var systemFontCandidates = []string{
	"/usr/share/fonts/TTF/Vera.ttf",
	"/usr/share/fonts/TTF/DejaVuSans.ttf",
	"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
	"/usr/share/fonts/TTF/LiberationSans-Regular.ttf",
}

func main() {
	fontFlag := flag.String("font", "", "path to a .ttf font (defaults to a found system font)")
	flag.Parse()

	fontPath := *fontFlag
	if fontPath == "" {
		for _, c := range systemFontCandidates {
			if _, err := os.Stat(c); err == nil {
				fontPath = c
				break
			}
		}
		if fontPath == "" {
			fmt.Fprintln(os.Stderr, "no -font given and no system font found")
			os.Exit(1)
		}
	}
	data, err := os.ReadFile(fontPath)
	must(err)
	fmt.Printf("font: %s\n", fontPath)

	atlas, err := msdf.Generate(data, msdf.ASCII(), msdf.Options{
		PxRange:   4,
		GlyphSize: 48,
		Padding:   2,
	})
	must(err)

	// (a) raw atlas -> preview_atlas.png
	writePNG("/home/christer/repos/msdf/preview_atlas.png", atlas.Image)
	fmt.Printf("atlas: %dx%d, %d glyphs\n",
		atlas.Image.Bounds().Dx(), atlas.Image.Bounds().Dy(), len(atlas.Glyphs))

	// (b) reconstructed preview string, black on white, laid out using metrics.
	textImg := renderString(atlas, previewString, 96, color.RGBA{255, 255, 255, 255})
	writePNG("/home/christer/repos/msdf/preview_text.png", textImg)

	// (c) effects: the same string three ways (fill / fill+outline / glow) from
	// the one atlas, using the alpha true-SDF channel for the band math.
	effImg := renderEffects(atlas, previewString, 64)
	writePNG("/home/christer/repos/msdf/preview_effects.png", effImg)

	fmt.Println("wrote preview_atlas.png, preview_text.png, preview_effects.png")
}

// renderString lays out a string using glyph metrics (advance + plane bounds)
// and reconstructs each glyph via the median-of-three rule, compositing dark
// ink onto bg. pxEm is the pixels-per-em raster size.
func renderString(a *msdf.Atlas, s string, pxEm int, bg color.RGBA) *image.RGBA {
	scale := float64(pxEm)
	// Compute total advance to size the canvas.
	var totalAdv float64
	for _, r := range s {
		if g, ok := a.Glyphs[r]; ok {
			totalAdv += float64(g.Advance)
		}
	}
	w := int(math.Ceil(totalAdv*scale)) + pxEm
	// Vertical extent from font ascent/descent plus margin.
	top := float64(a.Ascent)
	bot := float64(a.Descent)
	h := int(math.Ceil((top-bot)*scale)) + pxEm/2
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i+0] = bg.R
		img.Pix[i+1] = bg.G
		img.Pix[i+2] = bg.B
		img.Pix[i+3] = 255
	}

	baseline := top*scale + float64(pxEm)/4
	penX := float64(pxEm) / 2

	for _, r := range s {
		g, ok := a.Glyphs[r]
		if !ok {
			continue
		}
		// Glyph quad in pixels: plane bounds are em units relative to the pen.
		gw := int(math.Ceil((float64(g.PlaneR) - float64(g.PlaneL)) * scale))
		gh := int(math.Ceil((float64(g.PlaneT) - float64(g.PlaneB)) * scale))
		if gw > 0 && gh > 0 && g.U1 > g.U0 {
			gray := a.ReconstructGlyph(r, gw, gh)
			// Top-left of the quad: pen + planeL on X, baseline - planeT on Y.
			ox := int(math.Round(penX + float64(g.PlaneL)*scale))
			oy := int(math.Round(baseline - float64(g.PlaneT)*scale))
			compositeBlackOnWhite(img, gray, ox, oy)
		}
		penX += float64(g.Advance) * scale
	}
	return img
}

// renderEffects renders the string three times in stacked rows: solid fill,
// fill+blue outline, and soft orange glow. Each row samples the atlas alpha
// channel (true SDF) for the band math, exactly as a UI shader would for
// outlines and shadows. pxEm is the pixels-per-em raster size per row.
func renderEffects(a *msdf.Atlas, s string, pxEm int) *image.RGBA {
	scale := float64(pxEm)
	var totalAdv float64
	for _, r := range s {
		if g, ok := a.Glyphs[r]; ok {
			totalAdv += float64(g.Advance)
		}
	}
	rowW := int(math.Ceil(totalAdv*scale)) + pxEm
	top := float64(a.Ascent)
	bot := float64(a.Descent)
	rowH := int(math.Ceil((top-bot)*scale)) + pxEm
	img := image.NewRGBA(image.Rect(0, 0, rowW, rowH*3))
	fillWhite(img)

	// AA half-band in normalized distance, scaled for this raster size.
	w := 0.5 / (a.PxRange * scale / 64.0)
	if w < 0.01 {
		w = 0.01
	}

	for row := 0; row < 3; row++ {
		oy := row * rowH
		baseline := top*scale + float64(pxEm)/2
		penX := float64(pxEm) / 2
		for _, r := range s {
			g, ok := a.Glyphs[r]
			if !ok {
				continue
			}
			if g.U1 > g.U0 {
				gw := (float64(g.PlaneR) - float64(g.PlaneL)) * scale
				gh := (float64(g.PlaneT) - float64(g.PlaneB)) * scale
				gx := penX + float64(g.PlaneL)*scale
				gy := baseline - float64(g.PlaneT)*scale
				drawGlyphEffect(img, a, r, row, int(gx), oy+int(gy), int(math.Ceil(gw)), int(math.Ceil(gh)), w)
			}
			penX += float64(g.Advance) * scale
		}
	}
	return img
}

// drawGlyphEffect rasterizes one glyph's effect into dst at (ox,oy) over a
// gw*gh quad. row selects fill (0), fill+outline (1) or glow (2).
func drawGlyphEffect(dst *image.RGBA, a *msdf.Atlas, r rune, row, ox, oy, gw, gh int, w float64) {
	for py := 0; py < gh; py++ {
		for px := 0; px < gw; px++ {
			u := (float64(px) + 0.5) / float64(gw)
			v := (float64(py) + 0.5) / float64(gh)
			med, sdf, ok := a.SampleGlyph(r, u, v)
			if !ok {
				continue
			}
			dx, dy := ox+px, oy+py
			if dx < 0 || dy < 0 || dx >= dst.Bounds().Dx() || dy >= dst.Bounds().Dy() {
				continue
			}
			base := dst.RGBAAt(dx, dy) // compose over existing pixel (for spacing overlap)

			var c color.RGBA
			switch row {
			case 0: // solid fill
				fill := smoothstep(0.5-w, 0.5+w, med)
				if fill <= 0 {
					continue
				}
				c = mix(base, black, fill)
			case 1: // fill + blue outline ring from the true SDF
				fill := smoothstep(0.5-w, 0.5+w, med)
				outer := smoothstep(0.5-0.10-w, 0.5-0.10+w, sdf)
				inner := smoothstep(0.5+0.06-w, 0.5+0.06+w, sdf)
				outline := clamp01(outer - inner)
				if fill <= 0 && outline <= 0 {
					continue
				}
				c = mix(base, blue, outline)
				c = mix(c, black, fill)
			case 2: // soft orange glow + fill
				glow := smoothstep(0.5-0.25, 0.5, sdf)
				fill := smoothstep(0.5-w, 0.5+w, med)
				if glow <= 0 && fill <= 0 {
					continue
				}
				c = mix(base, orange, clamp01(glow)*0.9)
				c = mix(c, black, fill)
			}
			dst.SetRGBA(dx, dy, c)
		}
	}
}

var (
	white  = color.RGBA{255, 255, 255, 255}
	black  = color.RGBA{0, 0, 0, 255}
	blue   = color.RGBA{30, 90, 220, 255}
	orange = color.RGBA{240, 140, 20, 255}
)

func mix(a, b color.RGBA, t float64) color.RGBA {
	t = clamp01(t)
	return color.RGBA{
		uint8(float64(a.R) + (float64(b.R)-float64(a.R))*t),
		uint8(float64(a.G) + (float64(b.G)-float64(a.G))*t),
		uint8(float64(a.B) + (float64(b.B)-float64(a.B))*t),
		255,
	}
}

func smoothstep(e0, e1, x float64) float64 {
	if e0 == e1 {
		if x < e0 {
			return 0
		}
		return 1
	}
	t := clamp01((x - e0) / (e1 - e0))
	return t * t * (3 - 2*t)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func fillWhite(img *image.RGBA) {
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i+0] = 255
		img.Pix[i+1] = 255
		img.Pix[i+2] = 255
		img.Pix[i+3] = 255
	}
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
