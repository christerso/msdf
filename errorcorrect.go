package msdf

import "math"

// median3 returns the median of three values (the MSDF reconstruction rule).
func median3(a, b, c float64) float64 {
	return math.Max(math.Min(a, b), math.Min(math.Max(a, b), c))
}

// errorCorrect implements msdfgen's distance-field error correction.
//
// MSDF artifacts ("nicks") arise where the three channels disagree so much that
// the median-of-three, when bilinearly interpolated between adjacent texels,
// crosses the 0.5 threshold spuriously — producing a flip the true outline does
// not have. We detect such texels by comparing the median against the true SDF
// (channel a): where a channel's stored distance would make the interpolated
// median clash with a neighbor while the true distance does not, that texel is
// flagged and all three of its channels are reset to the true distance. This
// keeps corners sharp everywhere except the few clashing texels, which become
// locally single-channel — exactly the msdfgen tradeoff.
//
// field is the texel grid (w*h). pxRange is the spread in texels; emPerTexel
// converts em distance to texel distance. threshold is the clash tolerance in
// texels (msdfgen default ~1.0 of the diagonal).
func errorCorrect(field []chanDist, w, h int, emPerTexel float64) {
	if w < 2 || h < 2 {
		return
	}
	idx := func(x, y int) int { return y*w + x }

	flagged := make([]bool, w*h)

	// 8-neighbour offsets (orthogonal + diagonal). Bilinear sampling on the GPU
	// interpolates between a texel and each of these, so a clash with any of
	// them can tear the rendered edge.
	offs := [8][2]int{
		{1, 0}, {-1, 0}, {0, 1}, {0, -1},
		{1, 1}, {1, -1}, {-1, 1}, {-1, -1},
	}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := idx(x, y)
			a := field[i]
			for _, o := range offs {
				nx, ny := x+o[0], y+o[1]
				if nx < 0 || ny < 0 || nx >= w || ny >= h {
					continue
				}
				b := field[idx(nx, ny)]
				if clashes(a, b) {
					ma := median3(a.r, a.g, a.b)
					mb := median3(b.r, b.g, b.b)
					// Prefer to flag the texel whose median sign disagrees with its
					// own true SDF (channel a/.a) — that is the genuinely corrupted
					// one. If both or neither disagree, fall back to flagging the
					// one closer to the spurious edge (smaller |median|).
					aBad := (ma > 0) != (a.a > 0)
					bBad := (mb > 0) != (b.a > 0)
					switch {
					case aBad && !bBad:
						flagged[i] = true
					case bBad && !aBad:
						flagged[idx(nx, ny)] = true
					case math.Abs(ma) <= math.Abs(mb):
						flagged[i] = true
					default:
						flagged[idx(nx, ny)] = true
					}
				}
			}
		}
	}

	// Apply corrections: clashing texels collapse to the true SDF on all three
	// channels (locally single-channel SDF — exactly msdfgen's fix). This makes
	// the median monotone across the affected step so bilinear interpolation can
	// no longer flip it and tear the edge.
	for i := range field {
		if flagged[i] {
			a := field[i].a
			field[i].r = a
			field[i].g = a
			field[i].b = a
		}
	}
}

// clashes reports whether the MSDF median, bilinearly interpolated between two
// adjacent texels a and b, introduces a zero-crossing (an edge) that the true
// single-channel SDF (channel a/.a) does not — i.e. a render artifact that
// shows up under bilinear filtering.
//
// As the interpolation parameter t goes 0..1, each channel varies linearly:
// ch(t) = a.ch + t*(b.ch - a.ch). The median-of-three is piecewise linear, with
// breakpoints where two channels swap order. We walk those breakpoints in t
// order and count how many times the median crosses zero. The true distance
// (.a) is a single linear segment, so it crosses zero at most once. If the
// median crosses zero a different number of times than the true distance does,
// the MSDF has invented or destroyed an edge between these texels: a clash.
func clashes(a, b chanDist) bool {
	// Channel endpoints.
	ax := [3]float64{a.r, a.g, a.b}
	bx := [3]float64{b.r, b.g, b.b}

	// Collect candidate breakpoints in t: channel-pair order swaps and channel
	// zero-crossings, all within (0,1).
	ts := make([]float64, 0, 8)
	addT := func(t float64) {
		if t > 1e-6 && t < 1-1e-6 {
			ts = append(ts, t)
		}
	}
	for c := 0; c < 3; c++ {
		// zero crossing of this channel
		da := ax[c]
		db := bx[c]
		if (da > 0) != (db > 0) && da != db {
			addT(da / (da - db))
		}
		for d := c + 1; d < 3; d++ {
			// crossing where channel c == channel d
			na := ax[c] - ax[d]
			nb := bx[c] - bx[d]
			if (na > 0) != (nb > 0) && na != nb {
				addT(na / (na - nb))
			}
		}
	}
	ts = append(ts, 0, 1)
	sortFloats(ts)

	medAt := func(t float64) float64 {
		r := ax[0] + t*(bx[0]-ax[0])
		g := ax[1] + t*(bx[1]-ax[1])
		bb := ax[2] + t*(bx[2]-ax[2])
		return median3(r, g, bb)
	}

	// Count median zero-crossings by evaluating at the midpoints between sorted
	// breakpoints (the median is linear on each such interval).
	medCrossings := 0
	prev := medAt(ts[0])
	for k := 1; k < len(ts); k++ {
		cur := medAt(ts[k])
		if (prev > 0) != (cur > 0) {
			medCrossings++
		}
		prev = cur
	}

	// True SDF crossings: single linear segment, 0 or 1.
	truCrossings := 0
	if (a.a > 0) != (b.a > 0) {
		truCrossings = 1
	}

	return medCrossings != truCrossings
}

// sortFloats sorts a small slice ascending (insertion sort; slices are tiny).
func sortFloats(s []float64) {
	for i := 1; i < len(s); i++ {
		v := s[i]
		j := i - 1
		for j >= 0 && s[j] > v {
			s[j+1] = s[j]
			j--
		}
		s[j+1] = v
	}
}
