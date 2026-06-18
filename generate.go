package msdf

import "math"

// chanDist holds the three MSDF signed-distance channels plus the true
// single-channel signed distance (a) for one texel, all in em units.
type chanDist struct {
	r, g, b float64
	a       float64 // true SDF: signed distance to the nearest edge of any color
}

// channelPerEdge: does this edge's color include the given channel bit?
func edgeHasChannel(c edgeColor, ch edgeColor) bool { return c&ch != 0 }

// computeMSDF rasterizes the shape into an w*h field of (r,g,b) signed distances
// in em units. The cell maps em-space rectangle [minX,maxX]x[minY,maxY] onto the
// pixel grid. Y is flipped: pixel row 0 = top = maxY.
func computeMSDF(s *shape, w, h int, minX, minY, maxX, maxY float64) []chanDist {
	out := make([]chanDist, w*h)
	dx := (maxX - minX) / float64(w)
	dy := (maxY - minY) / float64(h)

	for py := 0; py < h; py++ {
		// pixel center, Y flipped (row 0 is top)
		ey := maxY - (float64(py)+0.5)*dy
		for px := 0; px < w; px++ {
			ex := minX + (float64(px)+0.5)*dx
			p := vec2{ex, ey}

			// For each channel, track the closest edge (by true distance) whose
			// color includes that channel, plus the orthogonality for tie-break.
			// aD tracks the overall nearest edge of any color (true SDF).
			var rD, gD, bD, aD float64 = math.Inf(1), math.Inf(1), math.Inf(1), math.Inf(1)
			var rOrtho, gOrtho, bOrtho, aOrtho float64

			for ci := range s.contours {
				c := &s.contours[ci]
				for ei := range c.edges {
					e := &c.edges[ei]
					d, _, _ := e.signedDistance(p)
					ortho := computeOrtho(e, p)
					if better(d, ortho, aD, aOrtho) {
						aD, aOrtho = d, ortho
					}
					if edgeHasChannel(e.color, colRed) {
						if better(d, ortho, rD, rOrtho) {
							rD, rOrtho = d, ortho
						}
					}
					if edgeHasChannel(e.color, colGreen) {
						if better(d, ortho, gD, gOrtho) {
							gD, gOrtho = d, ortho
						}
					}
					if edgeHasChannel(e.color, colBlue) {
						if better(d, ortho, bD, bOrtho) {
							bD, bOrtho = d, ortho
						}
					}
				}
			}

			// Determine true inside/outside via nonzero winding, and apply a
			// consistent sign to all four channels.
			inside := s.contains(p)
			sgn := 1.0
			if !inside {
				sgn = -1.0
			}
			out[py*w+px] = chanDist{
				r: sgn * rD,
				g: sgn * gD,
				b: sgn * bD,
				a: sgn * aD,
			}
		}
	}
	return out
}

// computeOrtho returns how orthogonal the closest approach is (1 = perpendicular
// hit, 0 = grazing). Used to break ties between equidistant edges at corners,
// preferring the edge the point faces squarely.
func computeOrtho(e *edge, p vec2) float64 {
	t := e.nearestParam(p)
	cp := e.point(t)
	delta := p.sub(cp).norm()
	dir := e.direction(t).norm()
	return math.Abs(dir.cross(delta))
}

// better reports whether candidate (d,ortho) beats current best (bd,bortho).
// Closer distance wins; on a near-tie, the more orthogonal hit wins.
func better(d, ortho, bd, bortho float64) bool {
	const eps = 1e-6
	if d < bd-eps {
		return true
	}
	if d > bd+eps {
		return false
	}
	return ortho > bortho
}

// contains reports whether p is inside the shape using the nonzero winding rule
// with a ray cast along +X.
func (s *shape) contains(p vec2) bool {
	wind := 0
	for ci := range s.contours {
		c := &s.contours[ci]
		for ei := range c.edges {
			wind += edgeRayCrossings(&c.edges[ei], p)
		}
	}
	return wind != 0
}

// edgeRayCrossings counts signed crossings of a horizontal ray from p going +X
// against the polyline approximation of the edge. +1 for upward crossing, -1
// for downward.
func edgeRayCrossings(e *edge, p vec2) int {
	const n = 12
	wind := 0
	prev := e.point(0)
	for k := 1; k <= n; k++ {
		cur := e.point(float64(k) / n)
		wind += segmentRayCross(prev, cur, p)
		prev = cur
	}
	return wind
}

func segmentRayCross(a, b, p vec2) int {
	// Standard nonzero winding ray cast to +X.
	if a.Y <= p.Y {
		if b.Y > p.Y { // upward crossing
			if isLeft(a, b, p) > 0 {
				return 1
			}
		}
	} else {
		if b.Y <= p.Y { // downward crossing
			if isLeft(a, b, p) < 0 {
				return -1
			}
		}
	}
	return 0
}

// isLeft >0 if p is left of directed line a->b.
func isLeft(a, b, p vec2) float64 {
	return (b.X-a.X)*(p.Y-a.Y) - (p.X-a.X)*(b.Y-a.Y)
}
