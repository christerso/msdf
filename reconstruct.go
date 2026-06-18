package msdf

import (
	"image"
	"image/color"
	"math"
)

// ReconstructGlyph renders one glyph at an arbitrary size by sampling the atlas
// with the median-of-three rule. The returned image is grayscale coverage
// (255 = inside/ink, 0 = outside), computed as
//
//	coverage = smoothstep(0.5 - w, 0.5 + w, median)
//
// where w is half the antialiasing band width in the stored 0..1 distance space.
// This is the CPU equivalent of the GPU MSDF fragment shader and proves the
// field is correct without a GPU.
func (a *Atlas) ReconstructGlyph(r rune, outW, outH int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, outW, outH))
	g, ok := a.Glyphs[r]
	if !ok || g.U1 <= g.U0 || g.V1 <= g.V0 {
		return img // blank
	}

	atlasW := a.Image.Bounds().Dx()
	atlasH := a.Image.Bounds().Dy()

	// Source region in atlas texels.
	sx0 := float64(g.U0) * float64(atlasW)
	sy0 := float64(g.V0) * float64(atlasH)
	srcW := (float64(g.U1) - float64(g.U0)) * float64(atlasW)
	srcH := (float64(g.V1) - float64(g.V0)) * float64(atlasH)

	// Antialiasing band: scale pxRange from source texels to output pixels so
	// edges stay ~constant width regardless of output size.
	scale := srcW / float64(outW)
	if scale <= 0 {
		scale = 1
	}
	// Half-band in normalized distance units. pxRange texels span the full
	// 0..1 range; one output pixel covers `scale` source texels.
	w := 0.5 * scale / a.PxRange
	if w < 1e-4 {
		w = 1e-4
	}

	for py := 0; py < outH; py++ {
		for px := 0; px < outW; px++ {
			// Map output pixel center to atlas texel coordinate (bilinear).
			fx := sx0 + (float64(px)+0.5)/float64(outW)*srcW - 0.5
			fy := sy0 + (float64(py)+0.5)/float64(outH)*srcH - 0.5
			med := a.sampleMedian(fx, fy)
			cov := smoothstep(0.5-w, 0.5+w, med)
			img.SetGray(px, py, color.Gray{Y: uint8(math.Round(cov * 255))})
		}
	}
	return img
}

// SampleGlyph samples the glyph for rune r at glyph-local coordinates
// (u,v) in [0,1] (u left->right, v top->bottom over the glyph cell). It returns
// the median-of-three (the MSDF shape value) and the alpha true-SDF value, both
// in normalized 0..1 distance space where 0.5 is the edge. ok is false for a
// blank/missing glyph. Effects (outline, glow, shadow) sample the alpha value.
func (a *Atlas) SampleGlyph(r rune, u, v float64) (median, alpha float64, ok bool) {
	g, has := a.Glyphs[r]
	if !has || g.U1 <= g.U0 || g.V1 <= g.V0 {
		return 0, 0, false
	}
	atlasW := float64(a.Image.Bounds().Dx())
	atlasH := float64(a.Image.Bounds().Dy())
	fx := (float64(g.U0)+u*(float64(g.U1)-float64(g.U0)))*atlasW - 0.5
	fy := (float64(g.V0)+v*(float64(g.V1)-float64(g.V0)))*atlasH - 0.5
	rr, gg, bb, al := a.sampleRGBA(fx, fy)
	return median3(rr, gg, bb), al, true
}

// sampleMedian bilinearly samples the RGB channels and returns median-of-three.
func (a *Atlas) sampleMedian(fx, fy float64) float64 {
	r, g, b, _ := a.sampleRGBA(fx, fy)
	return median3(r, g, b)
}

// sampleRGBA bilinearly samples all four channels at texel coordinate (fx,fy),
// each normalized to 0..1.
func (a *Atlas) sampleRGBA(fx, fy float64) (r, g, b, al float64) {
	w := a.Image.Bounds().Dx()
	h := a.Image.Bounds().Dy()
	x0 := int(math.Floor(fx))
	y0 := int(math.Floor(fy))
	tx := fx - float64(x0)
	ty := fy - float64(y0)

	get := func(x, y int) (float64, float64, float64, float64) {
		if x < 0 {
			x = 0
		}
		if y < 0 {
			y = 0
		}
		if x >= w {
			x = w - 1
		}
		if y >= h {
			y = h - 1
		}
		o := a.Image.PixOffset(x, y)
		p := a.Image.Pix
		return float64(p[o]) / 255, float64(p[o+1]) / 255, float64(p[o+2]) / 255, float64(p[o+3]) / 255
	}

	r00, g00, b00, a00 := get(x0, y0)
	r10, g10, b10, a10 := get(x0+1, y0)
	r01, g01, b01, a01 := get(x0, y0+1)
	r11, g11, b11, a11 := get(x0+1, y0+1)

	lerp := func(a, b, t float64) float64 { return a + (b-a)*t }
	bilerp := func(v00, v10, v01, v11 float64) float64 {
		return lerp(lerp(v00, v10, tx), lerp(v01, v11, tx), ty)
	}
	r = bilerp(r00, r10, r01, r11)
	g = bilerp(g00, g10, g01, g11)
	b = bilerp(b00, b10, b01, b11)
	al = bilerp(a00, a10, a01, a11)
	return
}

func smoothstep(edge0, edge1, x float64) float64 {
	if edge0 == edge1 {
		if x < edge0 {
			return 0
		}
		return 1
	}
	t := clampf((x-edge0)/(edge1-edge0), 0, 1)
	return t * t * (3 - 2*t)
}
