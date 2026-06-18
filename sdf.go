package msdf

import (
	"image"
	"math"
)

// This file implements an image-based signed distance field path. Unlike the
// font path (which has true vector edges and produces a 3-channel MSDF), an
// icon is a raster silhouette with no vector data, so a single-channel SDF is
// the correct tool. Corners get slightly rounded by the pixel sampling, which
// is fine for UI icons.
//
// The signed distance is computed with Felzenszwalb & Huttenlocher's exact
// Euclidean distance transform (a 1-D parabola lower-envelope sweep run over
// rows then columns). We run it once over the "outside" set and once over the
// "inside" set, take the square roots, and subtract to get a signed field:
// positive inside, negative outside, zero on the boundary.
//
// Reference: P. Felzenszwalb, D. Huttenlocher, "Distance Transforms of Sampled
// Functions" (2012). https://cs.brown.edu/people/pfelzens/dt/

const edtInf = 1e20

// edt1d computes the squared 1-D Euclidean distance transform of f in place.
// f holds squared seed distances (0 at sites, edtInf elsewhere). Output d[q] is
// min over p of f[p] + (q-p)^2. The v/z/work slices are scratch of length >= n+1.
func edt1d(f, d, z []float64, v []int, n int) {
	k := 0
	v[0] = 0
	z[0] = -edtInf
	z[1] = edtInf
	for q := 1; q < n; q++ {
		// Intersection of parabola q with parabola v[k].
		s := ((f[q] + float64(q*q)) - (f[v[k]] + float64(v[k]*v[k]))) / float64(2*q-2*v[k])
		for s <= z[k] {
			k--
			s = ((f[q] + float64(q*q)) - (f[v[k]] + float64(v[k]*v[k]))) / float64(2*q-2*v[k])
		}
		k++
		v[k] = q
		z[k] = s
		z[k+1] = edtInf
	}
	k = 0
	for q := 0; q < n; q++ {
		for z[k+1] < float64(q) {
			k++
		}
		dq := float64(q - v[k])
		d[q] = dq*dq + f[v[k]]
	}
}

// edt2d returns the squared Euclidean distance transform of a w*h grid. The
// input mask is "true == site" (distance 0 at sites). Output is squared
// distance from each cell to the nearest site.
func edt2d(mask []bool, w, h int) []float64 {
	grid := make([]float64, w*h)
	for i, m := range mask {
		if m {
			grid[i] = 0
		} else {
			grid[i] = edtInf
		}
	}

	maxDim := w
	if h > maxDim {
		maxDim = h
	}
	f := make([]float64, maxDim)
	d := make([]float64, maxDim)
	z := make([]float64, maxDim+1)
	v := make([]int, maxDim)

	// Transform along columns.
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			f[y] = grid[y*w+x]
		}
		edt1d(f, d, z, v, h)
		for y := 0; y < h; y++ {
			grid[y*w+x] = d[y]
		}
	}
	// Transform along rows.
	for y := 0; y < h; y++ {
		row := grid[y*w : y*w+w]
		copy(f[:w], row)
		edt1d(f, d, z, v, w)
		copy(row, d[:w])
	}
	return grid
}

// signedDistanceField builds a per-pixel signed Euclidean distance (in source
// pixels) from a binary inside/outside mask. Positive == inside, negative ==
// outside, zero on the boundary. inside has length w*h.
func signedDistanceField(inside []bool, w, h int) []float64 {
	outside := make([]bool, len(inside))
	for i, in := range inside {
		outside[i] = !in
	}
	// Distance from each cell to the nearest outside cell (meaningful inside).
	dIn := edt2d(outside, w, h)
	// Distance from each cell to the nearest inside cell (meaningful outside).
	dOut := edt2d(inside, w, h)

	field := make([]float64, len(inside))
	for i := range inside {
		if inside[i] {
			field[i] = math.Sqrt(dIn[i])
		} else {
			field[i] = -math.Sqrt(dOut[i])
		}
	}
	return field
}

// alphaMask thresholds the alpha channel of img at 0.5 into a binary
// inside/outside mask. Returns the mask and its dimensions.
func alphaMask(img image.Image) (mask []bool, w, h int) {
	b := img.Bounds()
	w = b.Dx()
	h = b.Dy()
	mask = make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			_, _, _, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA() // 16-bit
			mask[y*w+x] = a >= 0x8000                          // alpha >= 0.5
		}
	}
	return mask, w, h
}

// SDFFromAlpha builds a signed distance field from img's alpha mask and returns
// it as an outSize x outSize RGBA image encoded the same way the font atlas is:
// clamp(d/pxRange + 0.5, 0, 1) replicated into R, G, B (so the median-of-three
// shader still works) and also stored in A. Inside decodes to > 0.5, outside to
// < 0.5. The alpha channel is thresholded at 0.5; a correct Euclidean signed
// distance transform is used. pxRange is the spread in output pixels.
func SDFFromAlpha(img image.Image, outSize int, pxRange float64) *image.RGBA {
	if outSize < 1 {
		outSize = 1
	}
	if pxRange <= 0 {
		pxRange = 4
	}

	mask, sw, sh := alphaMask(img)
	// Compute the signed field at the source resolution for accuracy.
	field := signedDistanceField(mask, sw, sh)

	out := image.NewRGBA(image.Rect(0, 0, outSize, outSize))

	// Resample the source field to the output grid (bilinear) and convert the
	// source-pixel distance to output-pixel distance so pxRange stays in output
	// units. scaleX/scaleY are source pixels per output pixel.
	scaleX := float64(sw) / float64(outSize)
	scaleY := float64(sh) / float64(outSize)
	// Distances scale with linear size; use the average scale factor.
	distScale := (scaleX + scaleY) / 2
	if distScale <= 0 {
		distScale = 1
	}

	sample := func(fx, fy float64) float64 {
		x0 := int(math.Floor(fx))
		y0 := int(math.Floor(fy))
		tx := fx - float64(x0)
		ty := fy - float64(y0)
		at := func(x, y int) float64 {
			if x < 0 {
				x = 0
			}
			if y < 0 {
				y = 0
			}
			if x >= sw {
				x = sw - 1
			}
			if y >= sh {
				y = sh - 1
			}
			return field[y*sw+x]
		}
		v00 := at(x0, y0)
		v10 := at(x0+1, y0)
		v01 := at(x0, y0+1)
		v11 := at(x0+1, y0+1)
		lerp := func(a, b, t float64) float64 { return a + (b-a)*t }
		return lerp(lerp(v00, v10, tx), lerp(v01, v11, tx), ty)
	}

	for py := 0; py < outSize; py++ {
		for px := 0; px < outSize; px++ {
			// Map output pixel center to source pixel coordinate.
			fx := (float64(px)+0.5)*scaleX - 0.5
			fy := (float64(py)+0.5)*scaleY - 0.5
			dSrc := sample(fx, fy)
			dOut := dSrc / distScale // distance in output pixels
			b := encodeSignedDist(dOut, pxRange)
			o := out.PixOffset(px, py)
			out.Pix[o+0] = b
			out.Pix[o+1] = b
			out.Pix[o+2] = b
			out.Pix[o+3] = b
		}
	}
	return out
}

// encodeSignedDist maps a signed distance (in pixels) to a 0..255 byte as
// clamp(d/pxRange + 0.5, 0, 1)*255. d==0 (the boundary) maps to 128.
func encodeSignedDist(d, pxRange float64) uint8 {
	v := d/pxRange + 0.5
	v = clampf(v, 0, 1)
	return uint8(math.Round(v * 255))
}
