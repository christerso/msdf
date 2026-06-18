package msdf

import (
	"image"
	"math"
)

// This file adds an MSDF-from-raster path: it traces a raster icon's alpha
// silhouette into vector polygon contours (sub-pixel accurate, with real
// corners), then feeds those contours through the SAME MSDF pipeline used for
// font glyphs (edge coloring + per-channel nearest-edge distance + error
// correction). The result is a true 3-channel MSDF that preserves sharp convex
// corners (star tips, roof apex, gear/envelope corners) which a single-channel
// SDF rounds off.
//
// The trace uses marching squares on the ANTI-ALIASED alpha, interpolating the
// 0.5 crossing along each cell edge from the real alpha values, so the polygon
// has straight, sub-pixel edges and genuine corners rather than staircase steps.

// alphaField returns the alpha channel of img as a float grid in 0..1, with a
// one-pixel border of 0 (outside) added on every side. The border guarantees
// every silhouette is fully enclosed so contours always close, and shifts the
// coordinate origin by (1,1). w,h are the padded dimensions.
func alphaField(img image.Image) (a []float64, w, h int) {
	b := img.Bounds()
	sw := b.Dx()
	sh := b.Dy()
	w = sw + 2
	h = sh + 2
	a = make([]float64, w*h) // zero border by default
	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			_, _, _, av := img.At(b.Min.X+x, b.Min.Y+y).RGBA() // 16-bit
			a[(y+1)*w+(x+1)] = float64(av) / 65535.0
		}
	}
	return a, w, h
}

// traceContours runs marching squares over the alpha grid at the 0.5 iso-level
// and returns closed polygon contours as point loops. Edge crossings are placed
// at the sub-pixel position where alpha == 0.5, linearly interpolated from the
// corner alphas. Coordinates are in grid space (the padded field's pixel grid).
//
// Each contour is oriented consistently from the marching-squares traversal:
// outer boundaries and holes come out with opposite winding because the
// inside/outside relationship reverses, which the nonzero-winding fill and the
// edge sign handling rely on.
func traceContours(a []float64, w, h int, iso float64) [][]vec2 {
	// Corner "inside" test: alpha >= iso.
	inside := func(x, y int) bool {
		if x < 0 || y < 0 || x >= w || y >= h {
			return false
		}
		return a[y*w+x] >= iso
	}
	at := func(x, y int) float64 {
		if x < 0 || y < 0 || x >= w || y >= h {
			return 0
		}
		return a[y*w+x]
	}
	// Interpolated crossing position (0..1) along an edge between two corner
	// values va,vb where the iso level is crossed.
	frac := func(va, vb float64) float64 {
		d := vb - va
		if math.Abs(d) < 1e-12 {
			return 0.5
		}
		t := (iso - va) / d
		return clampf(t, 0, 1)
	}

	// Sub-pixel midpoints of the four cell edges for cell (cx,cy) whose corners
	// are TL(cx,cy) TR(cx+1,cy) BR(cx+1,cy+1) BL(cx,cy+1).
	// We return a point on each named edge.
	type pt = vec2
	topPt := func(cx, cy int) pt {
		t := frac(at(cx, cy), at(cx+1, cy))
		return pt{float64(cx) + t, float64(cy)}
	}
	botPt := func(cx, cy int) pt {
		t := frac(at(cx, cy+1), at(cx+1, cy+1))
		return pt{float64(cx) + t, float64(cy+1)}
	}
	leftPt := func(cx, cy int) pt {
		t := frac(at(cx, cy), at(cx, cy+1))
		return pt{float64(cx), float64(cy) + t}
	}
	rightPt := func(cx, cy int) pt {
		t := frac(at(cx+1, cy), at(cx+1, cy+1))
		return pt{float64(cx + 1), float64(cy) + t}
	}

	// We follow contours by walking the directed boundary segments. For robust
	// loop assembly we use a segment-following approach: build, per cell, the
	// directed segment(s) implied by its marching-squares case, keyed so we can
	// chain them. Directed so the inside stays on the left (CCW outer loops).
	//
	// Edge identifiers: each grid edge is identified by its two endpoints. We key
	// a directed segment by its start point snapped to a half-integer grid; this
	// is exact because crossing points always lie on integer rows/cols.
	var segs []msSeg

	emit := func(p0, p1 vec2) { segs = append(segs, msSeg{p0, p1}) }

	for cy := 0; cy < h-1; cy++ {
		for cx := 0; cx < w-1; cx++ {
			// Marching-squares case index. Bit order: TL=1, TR=2, BR=4, BL=8.
			code := 0
			if inside(cx, cy) {
				code |= 1
			}
			if inside(cx+1, cy) {
				code |= 2
			}
			if inside(cx+1, cy+1) {
				code |= 4
			}
			if inside(cx, cy+1) {
				code |= 8
			}

			top := topPt(cx, cy)
			right := rightPt(cx, cy)
			bottom := botPt(cx, cy)
			left := leftPt(cx, cy)

			// Directed so that "inside" (alpha>=iso) is on the LEFT of travel,
			// giving CCW outer contours and CW holes (consistent winding for the
			// nonzero-winding fill).
			switch code {
			case 1: // TL in
				emit(left, top)
			case 2: // TR in
				emit(top, right)
			case 3: // TL,TR in
				emit(left, right)
			case 4: // BR in
				emit(right, bottom)
			case 6: // TR,BR in
				emit(top, bottom)
			case 7: // TL,TR,BR in
				emit(left, bottom)
			case 8: // BL in
				emit(bottom, left)
			case 9: // TL,BL in
				emit(bottom, top)
			case 11: // TL,TR,BL in
				emit(bottom, right)
			case 12: // BR,BL in
				emit(right, left)
			case 13: // TL,BR,BL in (complement of case 2; reverse direction)
				emit(right, top)
			case 14: // TR,BR,BL in
				emit(top, left)
			case 5: // TL,BR in  (saddle)
				// Resolve saddle by the average alpha: connect to keep regions
				// separate consistently. center>=iso -> the two "in" corners join.
				center := (at(cx, cy) + at(cx+1, cy) + at(cx+1, cy+1) + at(cx, cy+1)) / 4
				if center >= iso {
					emit(left, top)
					emit(right, bottom)
				} else {
					emit(left, bottom)
					emit(right, top)
				}
			case 10: // TR,BL in (saddle)
				center := (at(cx, cy) + at(cx+1, cy) + at(cx+1, cy+1) + at(cx, cy+1)) / 4
				if center >= iso {
					emit(bottom, left)
					emit(top, right)
				} else {
					emit(top, left)
					emit(bottom, right)
				}
			}
		}
	}

	return assembleLoops(segs)
}

// msSeg is one directed marching-squares boundary segment.
type msSeg struct{ from, to vec2 }

// assembleLoops chains directed segments end-to-start into closed polygon loops.
// Segment endpoints are snapped to a fine grid for hashing; crossing points lie
// on integer rows/columns with an interpolated fractional coordinate, so a
// rounded key is stable for chaining.
func assembleLoops(segs []msSeg) [][]vec2 {
	key := func(p vec2) [2]int64 {
		const q = 1 << 20 // ~1e-6 quantization
		return [2]int64{int64(math.Round(p.X * q)), int64(math.Round(p.Y * q))}
	}
	// Map start-key -> list of segment indices beginning there.
	starts := make(map[[2]int64][]int, len(segs))
	used := make([]bool, len(segs))
	for i, s := range segs {
		k := key(s.from)
		starts[k] = append(starts[k], i)
	}

	var loops [][]vec2
	for i := range segs {
		if used[i] {
			continue
		}
		// Walk a loop starting at segment i, chaining each segment's `to` to the
		// next unused segment whose `from` matches exactly. Directions are
		// globally consistent (inside on the left), so each crossing point is the
		// `to` of exactly one segment and the `from` of exactly one segment, and
		// the chain closes back on the start point.
		startKey := key(segs[i].from)
		loop := []vec2{segs[i].from}
		cur := i
		used[cur] = true
		for {
			to := segs[cur].to
			loop = append(loop, to)
			if key(to) == startKey {
				break // closed the loop
			}
			cands := starts[key(to)]
			next := -1
			for _, c := range cands {
				if !used[c] {
					next = c
					break
				}
			}
			if next < 0 {
				break // open chain: malformed cell, drop below
			}
			used[next] = true
			cur = next
		}
		// Keep only properly closed loops (first == last).
		if len(loop) >= 4 && sameVec(loop[0], loop[len(loop)-1]) {
			loops = append(loops, loop)
		}
	}
	return loops
}

// rdp simplifies a closed polygon loop with the Ramer-Douglas-Peucker algorithm
// at tolerance eps (in the same units as the points). The loop is treated as
// closed: the first and last points are equal. A small eps removes the
// marching-squares micro-zigzag while preserving real corners.
func rdp(loop []vec2, eps float64) []vec2 {
	if len(loop) < 4 {
		return loop
	}
	// Work on the open polyline (drop the duplicated closing point) but keep the
	// loop closed by anchoring the two farthest-apart points so RDP does not
	// collapse a smooth closed loop to nothing.
	closed := sameVec(loop[0], loop[len(loop)-1])
	pts := loop
	if closed {
		pts = loop[:len(loop)-1]
	}
	n := len(pts)
	if n < 3 {
		return loop
	}
	// Anchor at index 0 and the point farthest from it, run RDP on both halves.
	far := 0
	maxD := -1.0
	for i := 1; i < n; i++ {
		d := pts[i].sub(pts[0]).len()
		if d > maxD {
			maxD = d
			far = i
		}
	}
	keep := make([]bool, n)
	keep[0] = true
	keep[far] = true
	rdpRec(pts, 0, far, eps, keep)
	rdpRec(pts, far, n, eps, keep) // wraps: treat segment far..0
	// Build result preserving order.
	out := make([]vec2, 0, n)
	for i := 0; i < n; i++ {
		if keep[i] {
			out = append(out, pts[i])
		}
	}
	if closed && len(out) > 0 {
		out = append(out, out[0]) // re-close
	}
	return out
}

// rdpRec marks points to keep between indices lo and hi (hi exclusive, with hi
// possibly == n meaning wrap to index 0) whose perpendicular distance to the
// chord exceeds eps.
func rdpRec(pts []vec2, lo, hi int, eps float64, keep []bool) {
	n := len(pts)
	a := pts[lo]
	b := pts[hi%n]
	// Find the farthest point strictly between lo and hi.
	maxD := -1.0
	idx := -1
	for i := lo + 1; i < hi; i++ {
		d := perpDist(pts[i%n], a, b)
		if d > maxD {
			maxD = d
			idx = i
		}
	}
	if idx >= 0 && maxD > eps {
		keep[idx%n] = true
		rdpRec(pts, lo, idx, eps, keep)
		rdpRec(pts, idx, hi, eps, keep)
	}
}

// perpDist returns the perpendicular distance from p to the segment a-b.
func perpDist(p, a, b vec2) float64 {
	ab := b.sub(a)
	l := ab.len()
	if l < 1e-12 {
		return p.sub(a).len()
	}
	// |cross(ab, ap)| / |ab|
	ap := p.sub(a)
	return math.Abs(ab.cross(ap)) / l
}

func sameVec(a, b vec2) bool {
	return math.Abs(a.X-b.X) < 1e-9 && math.Abs(a.Y-b.Y) < 1e-9
}

// loopToContour converts a closed polygon loop (points in normalized space) into
// a contour of line edges.
func loopToContour(loop []vec2) contour {
	var c contour
	n := len(loop)
	if n < 2 {
		return c
	}
	// Drop a duplicated closing point if present.
	end := n
	if sameVec(loop[0], loop[n-1]) {
		end = n - 1
	}
	for i := 0; i < end; i++ {
		p0 := loop[i]
		p1 := loop[(i+1)%end]
		if sameVec(p0, p1) {
			continue
		}
		c.edges = append(c.edges, edge{kind: kindLine, p: [4]vec2{p0, p1}})
	}
	return c
}

// rasterToShape traces img's alpha silhouette and returns a vector shape in
// em-normalized space (the silhouette scaled so its source extent maps to 0..1
// in X, Y-up to match the font convention) together with the source-pixel
// bounding box used for sizing. eps is the RDP tolerance in source pixels.
//
// It returns the shape, the em-space bounds, and the number of contours found.
func rasterToShape(img image.Image, eps float64) (sh shape, minX, minY, maxX, maxY float64, ok bool) {
	a, w, h := alphaField(img)
	loops := traceContours(a, w, h, 0.5)
	if len(loops) == 0 {
		return shape{}, 0, 0, 0, 0, false
	}

	// Source extent for normalization: the padded grid spans 0..w, 0..h in grid
	// units, but the actual silhouette lives within [1, w-1] x [1, h-1] (the
	// unpadded image). Normalize by the unpadded source size so distances are in
	// "image-relative em" units, and flip Y so +Y is up (font convention).
	srcW := float64(w - 2)
	srcH := float64(h - 2)
	scale := 1.0 / math.Max(srcW, srcH)

	conv := func(p vec2) vec2 {
		// shift out the 1px border, normalize, flip Y.
		x := (p.X - 1) * scale
		y := (p.Y - 1) * scale
		return vec2{x, -y}
	}
	epsNorm := eps // RDP runs in grid (pixel) space before conversion

	for _, loop := range loops {
		simp := rdp(loop, epsNorm)
		if len(simp) < 4 {
			continue
		}
		// Convert points to normalized em space.
		cv := make([]vec2, len(simp))
		for i, p := range simp {
			cv[i] = conv(p)
		}
		c := loopToContour(cv)
		if len(c.edges) >= 3 {
			sh.contours = append(sh.contours, c)
		}
	}
	if len(sh.contours) == 0 {
		return shape{}, 0, 0, 0, 0, false
	}

	minX, minY, maxX, maxY = sh.bounds()
	return sh, minX, minY, maxX, maxY, true
}

// MSDFFromAlpha builds a true 3-channel MSDF (with sharp corners) from img's
// alpha silhouette and returns it as an outSize x outSize RGBA image encoded the
// same way the font atlas is: RGB = MSDF (median-of-three), A = true SDF (for
// outline/glow). pxRange is the spread in output pixels.
//
// Unlike SDFFromAlpha (single-channel, rounds convex corners), this vectorizes
// the silhouette via marching squares + RDP and runs it through the font MSDF
// pipeline, so star tips, roof apexes and gear/envelope corners stay crisp.
func MSDFFromAlpha(img image.Image, outSize int, pxRange float64) *image.RGBA {
	if outSize < 1 {
		outSize = 1
	}
	if pxRange <= 0 {
		pxRange = 4
	}

	out := image.NewRGBA(image.Rect(0, 0, outSize, outSize))
	// pxRange in normalized em units (one cell of outSize spans the normalized
	// extent of the larger source dimension, which maps to 1.0).
	emRange := pxRange / float64(outSize)
	bg := encodeDist(-emRange*2, pxRange, emRange)
	for i := 0; i < len(out.Pix); i += 4 {
		out.Pix[i+0] = bg
		out.Pix[i+1] = bg
		out.Pix[i+2] = bg
		out.Pix[i+3] = bg
	}

	// RDP tolerance: small (sub-pixel) so micro-zigzag is removed but corners
	// survive. ~0.75 source pixels.
	sh, minX, minY, maxX, maxY, ok := rasterToShape(img, 0.75)
	if !ok {
		return out // empty silhouette: fully-outside field
	}

	sh.colorEdges(cornerAngleThreshold)

	// Expand bounds by the field range so the spread fits, then map the expanded
	// em rectangle onto the full outSize x outSize cell.
	minX -= emRange
	minY -= emRange
	maxX += emRange
	maxY += emRange

	field := computeMSDF(&sh, outSize, outSize, minX, minY, maxX, maxY)
	emPerTexel := (maxX - minX) / float64(outSize)
	errorCorrect(field, outSize, outSize, emPerTexel)

	for py := 0; py < outSize; py++ {
		for px := 0; px < outSize; px++ {
			cd := field[py*outSize+px]
			o := out.PixOffset(px, py)
			out.Pix[o+0] = encodeDist(cd.r, pxRange, emRange)
			out.Pix[o+1] = encodeDist(cd.g, pxRange, emRange)
			out.Pix[o+2] = encodeDist(cd.b, pxRange, emRange)
			out.Pix[o+3] = encodeDist(cd.a, pxRange, emRange)
		}
	}
	return out
}
