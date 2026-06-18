package msdf

import (
	"os"
	"testing"
)

// findFont returns a TrueType font from the system, skipping the test if none
// is available.
func findFont(t *testing.T) []byte {
	t.Helper()
	candidates := []string{
		"/usr/share/fonts/TTF/Vera.ttf",
		"/usr/share/fonts/TTF/DejaVuSans.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
		"/usr/share/fonts/TTF/LiberationSans-Regular.ttf",
		"/usr/share/fonts/TTF/OpenSans-Regular.ttf",
	}
	for _, p := range candidates {
		if data, err := os.ReadFile(p); err == nil {
			return data
		}
	}
	t.Skip("no system TrueType font found")
	return nil
}

func genASCII(t *testing.T) *Atlas {
	t.Helper()
	data := findFont(t)
	a, err := Generate(data, ASCII(), Options{PxRange: 4, GlyphSize: 48, Padding: 2})
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	return a
}

func TestGenerateSucceeds(t *testing.T) {
	a := genASCII(t)
	if a.Image == nil {
		t.Fatal("atlas image is nil")
	}
	if a.Image.Bounds().Dx() < 1 || a.Image.Bounds().Dy() < 1 {
		t.Fatalf("atlas image is empty: %v", a.Image.Bounds())
	}
}

func TestEveryASCIIHasGlyph(t *testing.T) {
	a := genASCII(t)
	for _, r := range ASCII() {
		if _, ok := a.Glyphs[r]; !ok {
			t.Errorf("missing glyph entry for %q (0x%X)", r, r)
		}
	}
}

func TestAtlasNonEmpty(t *testing.T) {
	a := genASCII(t)
	// The atlas must contain non-background bytes (real distance data).
	var nonZero int
	for i := 0; i < len(a.Image.Pix); i += 4 {
		// background encodes to a constant; just check variety exists.
		if a.Image.Pix[i] != a.Image.Pix[0] {
			nonZero++
		}
	}
	if nonZero == 0 {
		t.Fatal("atlas appears uniform (no glyph data)")
	}
}

func TestMetricsSane(t *testing.T) {
	a := genASCII(t)
	if a.Ascent <= 0 {
		t.Errorf("ascent should be positive, got %v", a.Ascent)
	}
	if a.Descent >= 0 {
		t.Errorf("descent should be negative (below baseline), got %v", a.Descent)
	}
	if a.LineHeight <= 0 {
		t.Errorf("line height should be positive, got %v", a.LineHeight)
	}
	// 'A' should advance forward.
	if g, ok := a.Glyphs['A']; ok && g.Advance <= 0 {
		t.Errorf("advance for 'A' should be > 0, got %v", g.Advance)
	}
}

// TestReconstructHasInsideOutside checks that the field has a real inside and
// outside: there exist both near-1 (ink) and near-0 (background) coverage
// pixels, and the inside region of a vertical stem is contiguous. This catches
// an all-zero, inverted, or otherwise broken field.
func TestReconstructHasInsideOutside(t *testing.T) {
	a := genASCII(t)

	for _, r := range []rune{'I', 'L'} {
		if _, ok := a.Glyphs[r]; !ok {
			continue
		}
		const w, h = 64, 64
		img := a.ReconstructGlyph(r, w, h)

		var hasHigh, hasLow bool
		for i := 0; i < len(img.Pix); i++ {
			v := img.Pix[i]
			if v > 230 {
				hasHigh = true
			}
			if v < 25 {
				hasLow = true
			}
		}
		if !hasHigh {
			t.Errorf("%q: no near-1 (inside) coverage pixels found", r)
		}
		if !hasLow {
			t.Errorf("%q: no near-0 (outside) coverage pixels found", r)
		}

		// Contiguity: scan the column with the most ink; its inside run should
		// be a single contiguous span (a vertical stem), not scattered.
		bestCol, bestInk := 0, -1
		for x := 0; x < w; x++ {
			ink := 0
			for y := 0; y < h; y++ {
				if img.GrayAt(x, y).Y > 128 {
					ink++
				}
			}
			if ink > bestInk {
				bestInk, bestCol = ink, x
			}
		}
		// Count contiguous runs of inside pixels in that column.
		runs := 0
		prev := false
		for y := 0; y < h; y++ {
			in := img.GrayAt(bestCol, y).Y > 128
			if in && !prev {
				runs++
			}
			prev = in
		}
		if bestInk == 0 {
			t.Errorf("%q: no inside pixels in any column", r)
		}
		if runs != 1 {
			t.Errorf("%q: expected 1 contiguous inside run in stem column %d, got %d runs",
				r, bestCol, runs)
		}
	}
}

// TestAlphaSDFPresent verifies the alpha (true SDF) channel carries a real
// distance field: sampling deep inside a glyph yields alpha near 1, and far
// outside yields alpha near 0.
func TestAlphaSDFPresent(t *testing.T) {
	a := genASCII(t)
	// Center of 'I' should be inside (alpha high); a corner of the cell should
	// be outside (alpha low).
	_, insideAlpha, ok := a.SampleGlyph('I', 0.5, 0.5)
	if !ok {
		t.Skip("no 'I' glyph")
	}
	_, outsideAlpha, _ := a.SampleGlyph('I', 0.02, 0.5)
	if insideAlpha <= 0.5 {
		t.Errorf("alpha SDF at glyph center should be inside (>0.5), got %v", insideAlpha)
	}
	if outsideAlpha >= 0.5 {
		t.Errorf("alpha SDF at glyph edge column should be outside (<0.5), got %v", outsideAlpha)
	}
}

func TestASCIICount(t *testing.T) {
	got := ASCII()
	if len(got) != 0x7E-0x20+1 {
		t.Fatalf("ASCII() returned %d runes, want %d", len(got), 0x7E-0x20+1)
	}
	if got[0] != 0x20 || got[len(got)-1] != 0x7E {
		t.Fatalf("ASCII() range wrong: %q..%q", got[0], got[len(got)-1])
	}
}
