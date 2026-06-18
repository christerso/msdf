// Command demo is a self-contained MSDF text zoom showcase. It is the canonical
// example of github.com/christerso/msdf + github.com/christerso/vulkan-go +
// github.com/christerso/sdl3 working together, with no cgo.
//
// At startup it GENERATES an MTSDF atlas live from a serif font via msdf.Generate,
// uploads it as a mipmapped Vulkan texture, then lays out a 2D field of serif
// labels and runs a smooth time-based continuous zoom on a fixed focal point.
// Zoomed in, glyph edges stay razor sharp (the MSDF proof); zoomed out, small
// labels stay smooth and anti-aliased (mipmaps).
package main

import (
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"runtime"
	"time"

	"github.com/christerso/msdf"
	sdl "github.com/christerso/sdl3"
)

const windowTitle = "msdf zoom demo"

// fontCandidates are tried in order; the first that exists is used.
var fontCandidates = []string{
	"/usr/share/fonts/noto/NotoSerif-Regular.ttf",
	"/usr/share/fonts/TTF/DejaVuSerif.ttf",
}

// label is one string placed in world space at a base em size (world units).
type label struct {
	s          string
	wx, wy     float32
	baseSize   float32
	r, g, b, a float32
}

// camera maps world space to screen pixels: screen = (world-focus)*zoom + half.
type camera struct {
	cx, cy float32
	zoom   float32
}

func (c camera) worldToScreen(wx, wy, halfW, halfH float32) (float32, float32) {
	return (wx-c.cx)*c.zoom + halfW, (wy-c.cy)*c.zoom + halfH
}

// cameraFor returns the animated camera for the given elapsed time: one slow,
// smooth, continuous zoom in and out on a FIXED focal point. Time based (not
// frame based) so the speed is identical at any framerate. Peak zoom is kept in
// the artifact-free range. Reused from chime/cmd/textfly — known good.
func cameraFor(elapsed float64) camera {
	const period = 18.0 // seconds for a full zoom-in-and-out cycle
	phase := elapsed / period * 2 * math.Pi
	k := 0.5 * (1.0 - math.Cos(phase)) // 0..1..0, smooth, no direction snaps
	// Exponential zoom so the perceived scaling rate stays constant.
	z := 0.45 * math.Pow(60.0, k) // ~0.45 wide .. ~27 (a few glyphs fill) .. back
	return camera{cx: -140, cy: 0, zoom: float32(z)}
}

func main() {
	validate := flag.Bool("validate", true, "enable the Vulkan validation layer")
	frames := flag.Int("frames", 0, "exit after N frames (0 = run until closed)")
	flag.Parse()

	if err := run(*validate, *frames); err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}

// loadFontData returns the first available candidate font's bytes.
func loadFontData() ([]byte, string, error) {
	for _, p := range fontCandidates {
		data, err := os.ReadFile(p)
		if err == nil {
			return data, p, nil
		}
	}
	return nil, "", fmt.Errorf("no serif font found; tried %v", fontCandidates)
}

// buildField scatters a grid of serif labels plus a block of fine print.
func buildField() []label {
	rng := rand.New(rand.NewSource(1))
	words := []string{
		"Serif", "MSDF", "crisp", "vector", "atlas", "render", "glyph",
		"vulkan", "zoom", "sharp", "0123456789", "kerning", "baseline",
		"ascent", "descent", "Quartz", "Sphinx", "Jackdaws", "Typeface",
		"Ligature",
	}
	var out []label
	cols := []struct{ r, g, b float32 }{
		{1, 1, 1}, {0.85, 0.9, 1.0}, {1.0, 0.9, 0.7}, {0.8, 1.0, 0.85},
	}
	const gx, gy = 26, 18
	for j := 0; j < gy; j++ {
		for i := 0; i < gx; i++ {
			w := words[rng.Intn(len(words))]
			c := cols[rng.Intn(len(cols))]
			base := float32(8 + rng.Intn(40))
			out = append(out, label{
				s:        w,
				wx:       float32(i)*220 - float32(gx)*110,
				wy:       float32(j)*150 - float32(gy)*75,
				baseSize: base,
				r:        c.r, g: c.g, b: c.b, a: 1,
			})
		}
	}
	// Fine print near the origin/focal point to prove zoom-in sharpness.
	fine := []string{
		"The quick brown fox jumps over the lazy dog.",
		"Sphinx of black quartz, judge my vow. 0123456789",
		"MSDF keeps every edge crisp at any magnification.",
	}
	for k, s := range fine {
		out = append(out, label{
			s: s, wx: -360, wy: float32(k)*26 - 10, baseSize: 18,
			r: 1, g: 1, b: 1, a: 1,
		})
	}
	return out
}

func run(validate bool, maxFrames int) error {
	runtime.LockOSThread()

	fontData, fontPath, err := loadFontData()
	if err != nil {
		return err
	}
	fmt.Println("demo: generating MTSDF atlas from", fontPath)
	atlas, err := msdf.Generate(fontData, msdf.ASCII(), msdf.Options{
		GlyphSize: 160,
		PxRange:   8,
		Padding:   2,
	})
	if err != nil {
		return fmt.Errorf("generate atlas: %w", err)
	}
	b := atlas.Image.Bounds()
	fmt.Printf("demo: atlas %dx%d, %d glyphs, pxRange %.0f\n", b.Dx(), b.Dy(), len(atlas.Glyphs), atlas.PxRange)

	if err := sdl.Init(sdl.InitVideo | sdl.InitEvents); err != nil {
		return err
	}
	defer sdl.Quit()

	win, err := sdl.CreateWindow(windowTitle, 1280, 800, sdl.WindowVulkan|sdl.WindowResizable)
	if err != nil {
		return err
	}
	defer win.Destroy()

	ctx, err := newGPU(win, windowTitle, validate, [4]float32{0.06, 0.07, 0.09, 1.0})
	if err != nil {
		return err
	}
	defer ctx.destroy()

	fnt, err := uploadFont(ctx, atlas)
	if err != nil {
		return err
	}
	defer fnt.destroy()

	r, err := newRenderer(ctx, fnt, 200000)
	if err != nil {
		return err
	}
	defer r.destroy()
	defer ctx.waitIdle() // drain in-flight use before destroying renderer/font

	field := buildField()

	frame := 0
	start := time.Now()
	for {
		if quit := pumpEvents(); quit {
			break
		}

		pw, ph := win.SizeInPixels()
		sw, sh := float32(pw), float32(ph)
		halfW, halfH := sw/2, sh/2

		cam := cameraFor(time.Since(start).Seconds())

		f, ok, err := ctx.begin()
		if err != nil {
			return err
		}
		if !ok {
			continue
		}

		r.begin(sw, sh)
		for _, l := range field {
			px, py := cam.worldToScreen(l.wx, l.wy, halfW, halfH)
			pix := l.baseSize * cam.zoom
			if pix < 3 || pix > 4000 {
				continue
			}
			w := r.measure(l.s, pix)
			if px > sw+50 || px+w < -50 || py < -pix-50 || py-pix > sh+50 {
				continue
			}
			r.text(l.s, px, py, pix, [4]float32{l.r, l.g, l.b, l.a})
		}
		r.flush(f)

		if err := ctx.end(f); err != nil {
			return err
		}

		frame++
		if maxFrames > 0 && frame >= maxFrames {
			break
		}
	}
	return nil
}

// pumpEvents drains the SDL event queue. It returns true when the window should
// close (quit request or Escape).
func pumpEvents() bool {
	for {
		ev, ok := sdl.PollEvent()
		if !ok {
			return false
		}
		switch e := ev.(type) {
		case sdl.QuitEvent:
			return true
		case sdl.KeyEvent:
			if e.Down && e.Key == sdl.KeyEscape {
				return true
			}
		}
	}
}
