package msdf

import (
	"image"
	"image/color"
	"math"
	"testing"
)

// squareMask returns a size x size GRAY+ALPHA image whose alpha is an
// axis-aligned filled square inset by `inset` pixels (sharp corners).
func squareMask(size, inset int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var a uint8
			if x >= inset && x < size-inset && y >= inset && y < size-inset {
				a = 255
			}
			img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, a})
		}
	}
	return img
}

// rotatedSquareMask returns a diamond (square rotated 45°) to stress
// marching-squares single-corner and saddle cases.
func rotatedSquareMask(size int, half float64) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	cx := float64(size)/2 - 0.5
	cy := float64(size)/2 - 0.5
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var a uint8
			if math.Abs(float64(x)-cx)+math.Abs(float64(y)-cy) <= half {
				a = 255
			}
			img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, a})
		}
	}
	return img
}

func TestTraceContoursClosed(t *testing.T) {
	cases := []struct {
		name string
		img  image.Image
	}{
		{"square", squareMask(64, 16)},
		{"diamond", rotatedSquareMask(64, 22)},
		{"circle", circleMask(64, 22)},
	}
	for _, c := range cases {
		a, w, h := alphaField(c.img)
		loops := traceContours(a, w, h, 0.5)
		if len(loops) == 0 {
			t.Fatalf("%s: no contours traced", c.name)
		}
		for i, l := range loops {
			if !sameVec(l[0], l[len(l)-1]) {
				t.Fatalf("%s: loop %d is not closed (%d pts)", c.name, i, len(l))
			}
		}
	}
}

func TestMSDFFromAlphaInsideOutside(t *testing.T) {
	img := squareMask(128, 32)
	m := MSDFFromAlpha(img, 96, 6)
	// Median-of-three at center should decode inside (>0.5), corner outside.
	medAt := func(px, py int) float64 {
		o := m.PixOffset(px, py)
		r := float64(m.Pix[o]) / 255
		g := float64(m.Pix[o+1]) / 255
		b := float64(m.Pix[o+2]) / 255
		return median3(r, g, b)
	}
	if c := medAt(48, 48); c <= 0.5 {
		t.Fatalf("center median should be inside (>0.5), got %.3f", c)
	}
	if c := medAt(1, 1); c >= 0.5 {
		t.Fatalf("corner median should be outside (<0.5), got %.3f", c)
	}
}

// TestMSDFCornerSharperThanSDF checks that the MSDF reconstruction keeps a
// square's convex corner sharper than the single-channel SDF does. We measure
// coverage at a pixel just inside the true corner: the rounding-prone SDF pulls
// it below the MSDF value.
func TestMSDFCornerSharperThanSDF(t *testing.T) {
	const src = 128
	img := squareMask(src, 24) // square occupies [24,104) in source

	namedM := map[string]image.Image{"sq": img}
	mAtlas, err := GenerateIconAtlas(namedM, 96, 8, 2) // MSDF path
	if err != nil {
		t.Fatal(err)
	}
	msdfCov := mAtlas.ReconstructIcon("sq", 192, 192)

	// Build a single-channel SDF atlas-equivalent by reconstructing from a
	// SDFFromAlpha cell through the same smoothstep, for comparison.
	sdfCell := SDFFromAlpha(img, 96, 8)
	sdfCov := reconstructSingleChannel(sdfCell, 192, 192, 8)

	// Sample near the top-left corner of the square in output space. The square
	// spans ~[24/128,104/128] of the cell; corner ~ (24/128*192) ≈ 36px, but the
	// MSDF cell is bounds-fit so just probe a diagonal band near the corner and
	// require MSDF coverage >= SDF coverage on average (MSDF fills the corner the
	// SDF rounds off).
	var sumM, sumS float64
	n := 0
	for d := -6; d <= 6; d++ {
		x := 40 + d
		y := 40 + d
		if x < 0 || y < 0 || x >= 192 || y >= 192 {
			continue
		}
		sumM += float64(msdfCov.GrayAt(x, y).Y)
		sumS += float64(sdfCov.GrayAt(x, y).Y)
		n++
	}
	if n == 0 {
		t.Fatal("no samples")
	}
	// MSDF should not be rounder than SDF at the corner.
	if sumM < sumS-1e-9 {
		t.Fatalf("MSDF corner coverage (%.1f) less than SDF (%.1f): corner rounded", sumM/float64(n), sumS/float64(n))
	}
}

// reconstructSingleChannel reconstructs coverage from a single-channel SDF cell
// (RGB identical) using the same smoothstep band as ReconstructIcon.
func reconstructSingleChannel(cell *image.RGBA, outW, outH int, pxRange float64) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, outW, outH))
	cw := cell.Bounds().Dx()
	scale := float64(cw) / float64(outW)
	w := 0.5 * scale / pxRange
	if w < 1e-4 {
		w = 1e-4
	}
	sample := func(fx, fy float64) float64 {
		x := int(math.Round(fx))
		y := int(math.Round(fy))
		if x < 0 {
			x = 0
		}
		if y < 0 {
			y = 0
		}
		if x >= cw {
			x = cw - 1
		}
		if y >= cell.Bounds().Dy() {
			y = cell.Bounds().Dy() - 1
		}
		o := cell.PixOffset(x, y)
		return float64(cell.Pix[o]) / 255
	}
	for py := 0; py < outH; py++ {
		for px := 0; px < outW; px++ {
			fx := (float64(px) + 0.5) / float64(outW) * float64(cw)
			fy := (float64(py) + 0.5) / float64(outH) * float64(cell.Bounds().Dy())
			cov := smoothstep(0.5-w, 0.5+w, sample(fx, fy))
			img.SetGray(px, py, color.Gray{Y: uint8(math.Round(cov * 255))})
		}
	}
	return img
}

// TestErrorCorrectRemovesClash builds a tiny field with a deliberate channel
// clash and checks errorCorrect collapses the offending texel to the true SDF.
func TestErrorCorrectRemovesClash(t *testing.T) {
	// Use a 2x2 field (errorCorrect requires w>=2 and h>=2). The bottom row
	// duplicates the top so the clash is purely horizontal between texel (0,0)
	// and (1,0).
	w, h := 2, 2
	field := make([]chanDist, w*h)
	good := chanDist{r: 0.3, g: 0.3, b: 0.3, a: 0.3}
	// Clashing texel: median crosses zero vs. its neighbour while the true SDF
	// stays positive (no real edge).
	clash := chanDist{r: -0.4, g: 0.4, b: -0.4, a: 0.3}
	field[0] = good  // (0,0)
	field[1] = clash // (1,0)
	field[2] = good  // (0,1)
	field[3] = good  // (1,1)
	errorCorrect(field, w, h, 1.0)
	m1 := median3(field[1].r, field[1].g, field[1].b)
	if (m1 > 0) != (field[1].a > 0) {
		t.Fatalf("after correction median sign (%v) should match true SDF sign (%v)", m1 > 0, field[1].a > 0)
	}
}
