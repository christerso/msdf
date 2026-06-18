package msdf

import (
	"image"
	"image/color"
	"math"
	"testing"
)

// circleMask returns a size x size GRAY+ALPHA image whose alpha channel is a
// filled circle of radius r centered in the image (inside = opaque).
func circleMask(size int, r float64) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	cx := float64(size) / 2
	cy := float64(size) / 2
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) + 0.5 - cx
			dy := float64(y) + 0.5 - cy
			var a uint8
			if math.Hypot(dx, dy) <= r {
				a = 255
			}
			img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, a})
		}
	}
	return img
}

// decode returns the normalized 0..1 SDF value stored at (x,y) in an icon SDF
// image (RGB are identical; use R).
func decodeSDF(img *image.RGBA, x, y int) float64 {
	o := img.PixOffset(x, y)
	return float64(img.Pix[o]) / 255
}

func TestSDFFromAlphaCircleInsideOutside(t *testing.T) {
	const size = 128
	const out = 128
	r := 40.0
	img := circleMask(size, r)
	sdf := SDFFromAlpha(img, out, 6)

	center := decodeSDF(sdf, out/2, out/2)
	if center <= 0.5 {
		t.Fatalf("center should decode as inside (>0.5), got %.4f", center)
	}

	corner := decodeSDF(sdf, 1, 1)
	if corner >= 0.5 {
		t.Fatalf("far corner should decode as outside (<0.5), got %.4f", corner)
	}
}

func TestSDFFromAlphaMonotonicOutward(t *testing.T) {
	// Moving outward from the edge along a ray, the encoded distance must
	// decrease monotonically (until it clamps to 0).
	const size = 256
	const out = 256
	r := 80.0
	img := circleMask(size, r)
	// Use a large pxRange so the unclamped band is wide enough to test.
	sdf := SDFFromAlpha(img, out, 40)

	cx := out / 2
	cy := out / 2
	prev := 2.0 // larger than any valid value
	sampled := 0
	for off := 0; off < out/2-1; off++ {
		x := cx + off
		if x >= out {
			break
		}
		v := decodeSDF(sdf, x, cy)
		// Only check while not saturated at the clamp floor.
		if v <= 0.0 {
			break
		}
		if v > prev+1e-9 {
			t.Fatalf("SDF not monotonically decreasing outward at off=%d: %.4f > %.4f", off, v, prev)
		}
		prev = v
		sampled++
	}
	if sampled < 10 {
		t.Fatalf("too few samples checked (%d); test not meaningful", sampled)
	}
}

func TestGenerateIconAtlasPacking(t *testing.T) {
	const n = 7
	named := make(map[string]image.Image, n)
	for i := 0; i < n; i++ {
		name := string(rune('a' + i))
		named[name] = circleMask(64, 20+float64(i))
	}
	// Include a nil image that must be skipped.
	named["nil_icon"] = nil

	cellSize := 32
	atlas, err := GenerateIconAtlas(named, cellSize, 6, 2)
	if err != nil {
		t.Fatal(err)
	}
	if atlas.CellSize != cellSize {
		t.Fatalf("CellSize = %d, want %d", atlas.CellSize, cellSize)
	}
	if len(atlas.Icons) != n {
		t.Fatalf("packed %d icons, want %d (nil should be skipped)", len(atlas.Icons), n)
	}
	if _, ok := atlas.Icons["nil_icon"]; ok {
		t.Fatal("nil image should have been skipped")
	}

	// UV rects must be non-overlapping.
	type rect struct{ u0, v0, u1, v1 float32 }
	rects := make([]rect, 0, len(atlas.Icons))
	for _, g := range atlas.Icons {
		if g.U1 <= g.U0 || g.V1 <= g.V0 {
			t.Fatalf("degenerate UV rect for %s: %+v", g.Name, g)
		}
		rects = append(rects, rect{g.U0, g.V0, g.U1, g.V1})
	}
	for i := 0; i < len(rects); i++ {
		for j := i + 1; j < len(rects); j++ {
			a, b := rects[i], rects[j]
			overlapX := a.u0 < b.u1 && b.u0 < a.u1
			overlapY := a.v0 < b.v1 && b.v0 < a.v1
			if overlapX && overlapY {
				t.Fatalf("UV rects overlap: %+v and %+v", a, b)
			}
		}
	}
}

func TestReconstructIconRecognizable(t *testing.T) {
	// A reconstructed filled circle should be solid in the center and empty in
	// the corner.
	named := map[string]image.Image{"circle": circleMask(128, 45)}
	atlas, err := GenerateIconAtlas(named, 64, 6, 1)
	if err != nil {
		t.Fatal(err)
	}
	g := atlas.ReconstructIcon("circle", 96, 96)
	if g.GrayAt(48, 48).Y < 200 {
		t.Fatalf("center coverage too low: %d", g.GrayAt(48, 48).Y)
	}
	if g.GrayAt(2, 2).Y > 50 {
		t.Fatalf("corner coverage too high: %d", g.GrayAt(2, 2).Y)
	}
}
