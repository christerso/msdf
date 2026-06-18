package msdf

import "math"

// vec2 is a 2D point/vector in em-normalized space (Y up).
type vec2 struct{ X, Y float64 }

func (a vec2) add(b vec2) vec2     { return vec2{a.X + b.X, a.Y + b.Y} }
func (a vec2) sub(b vec2) vec2     { return vec2{a.X - b.X, a.Y - b.Y} }
func (a vec2) mul(s float64) vec2  { return vec2{a.X * s, a.Y * s} }
func (a vec2) dot(b vec2) float64  { return a.X*b.X + a.Y*b.Y }
func (a vec2) cross(b vec2) float64 { return a.X*b.Y - a.Y*b.X }
func (a vec2) len() float64        { return math.Hypot(a.X, a.Y) }

func (a vec2) norm() vec2 {
	l := a.len()
	if l == 0 {
		return vec2{0, 0}
	}
	return vec2{a.X / l, a.Y / l}
}

// edgeColor is a 3-bit mask over the R,G,B channels.
type edgeColor uint8

const (
	colBlack   edgeColor = 0
	colRed     edgeColor = 0b001
	colGreen   edgeColor = 0b010
	colBlue    edgeColor = 0b100
	colYellow  edgeColor = colRed | colGreen   // R|G
	colMagenta edgeColor = colRed | colBlue    // R|B
	colCyan    edgeColor = colGreen | colBlue  // G|B
	colWhite   edgeColor = colRed | colGreen | colBlue
)

// segKind distinguishes line / quadratic / cubic edges.
type segKind uint8

const (
	kindLine segKind = iota
	kindQuad
	kindCubic
)

// edge is a single segment of a contour: a line, quadratic or cubic Bezier.
// p holds 2 (line), 3 (quad) or 4 (cubic) control points.
type edge struct {
	kind  segKind
	p     [4]vec2
	color edgeColor
}

// point evaluates the edge at parameter t in [0,1].
func (e *edge) point(t float64) vec2 {
	switch e.kind {
	case kindLine:
		return e.p[0].mul(1 - t).add(e.p[1].mul(t))
	case kindQuad:
		mt := 1 - t
		// (1-t)^2 P0 + 2(1-t)t P1 + t^2 P2
		return e.p[0].mul(mt * mt).
			add(e.p[1].mul(2 * mt * t)).
			add(e.p[2].mul(t * t))
	default: // cubic
		mt := 1 - t
		mt2 := mt * mt
		t2 := t * t
		return e.p[0].mul(mt2 * mt).
			add(e.p[1].mul(3 * mt2 * t)).
			add(e.p[2].mul(3 * mt * t2)).
			add(e.p[3].mul(t2 * t))
	}
}

// direction returns the (non-normalized) tangent at parameter t.
func (e *edge) direction(t float64) vec2 {
	switch e.kind {
	case kindLine:
		return e.p[1].sub(e.p[0])
	case kindQuad:
		// derivative: 2(1-t)(P1-P0) + 2t(P2-P1)
		a := e.p[1].sub(e.p[0]).mul(2 * (1 - t))
		b := e.p[2].sub(e.p[1]).mul(2 * t)
		d := a.add(b)
		if d.X == 0 && d.Y == 0 {
			// degenerate (P1==P0 or P1==P2): fall back to chord
			return e.p[2].sub(e.p[0])
		}
		return d
	default: // cubic
		mt := 1 - t
		a := e.p[1].sub(e.p[0]).mul(3 * mt * mt)
		b := e.p[2].sub(e.p[1]).mul(6 * mt * t)
		c := e.p[3].sub(e.p[2]).mul(3 * t * t)
		d := a.add(b).add(c)
		if d.X == 0 && d.Y == 0 {
			return e.p[3].sub(e.p[0])
		}
		return d
	}
}

// signedDistance computes the unsigned distance from p to this edge plus an
// orthogonality measure used to resolve ties at corners. Returns the closest
// distance, the (signed-by-side) value, and the parameter t.
//
// The sign is determined by which side of the edge tangent the point lies on:
// positive cross => left side. The pseudo-distance / true-distance handling for
// corner resolution is done by the caller via the dot measure.
func (e *edge) signedDistance(p vec2) (dist float64, ortho float64, t float64) {
	t = e.nearestParam(p)
	cp := e.point(t)
	delta := p.sub(cp)
	d := delta.len()
	dir := e.direction(t).norm()
	// sign by side: cross(dir, delta) > 0 means point is to the left of travel.
	sign := 1.0
	if dir.cross(delta) < 0 {
		sign = -1.0
	}
	// ortho measures how perpendicular delta is to the edge — used to pick the
	// better candidate when two edges are equidistant (corners).
	ortho = math.Abs(dir.cross(delta.norm()))
	return d, sign * d, t
}

// nearestParam finds the parameter t in [0,1] of the closest point on the edge
// to p. Lines are solved exactly; curves are solved by coarse sampling refined
// with a few Newton iterations.
func (e *edge) nearestParam(p vec2) float64 {
	if e.kind == kindLine {
		ab := e.p[1].sub(e.p[0])
		denom := ab.dot(ab)
		if denom == 0 {
			return 0
		}
		t := p.sub(e.p[0]).dot(ab) / denom
		return clampf(t, 0, 1)
	}
	// Coarse scan for the best starting parameter.
	const samples = 16
	best := 0.0
	bestD := math.Inf(1)
	for i := 0; i <= samples; i++ {
		t := float64(i) / samples
		d := e.point(t).sub(p).dot(e.point(t).sub(p))
		if d < bestD {
			bestD = d
			best = t
		}
	}
	// Newton refinement: minimize |B(t)-p|^2 => (B(t)-p)·B'(t)=0.
	t := best
	for i := 0; i < 8; i++ {
		bt := e.point(t)
		d1 := e.derivative1(t)
		d2 := e.derivative2(t)
		diff := bt.sub(p)
		num := diff.dot(d1)
		den := d1.dot(d1) + diff.dot(d2)
		if den == 0 {
			break
		}
		tn := t - num/den
		if tn < 0 {
			tn = 0
		} else if tn > 1 {
			tn = 1
		}
		if math.Abs(tn-t) < 1e-7 {
			t = tn
			break
		}
		t = tn
	}
	return t
}

func (e *edge) derivative1(t float64) vec2 { return e.direction(t) }

func (e *edge) derivative2(t float64) vec2 {
	switch e.kind {
	case kindQuad:
		// 2(P2 - 2P1 + P0)
		return e.p[2].sub(e.p[1].mul(2)).add(e.p[0]).mul(2)
	case kindCubic:
		// 6((1-t)(P2-2P1+P0) + t(P3-2P2+P1))
		a := e.p[2].sub(e.p[1].mul(2)).add(e.p[0]).mul(1 - t)
		b := e.p[3].sub(e.p[2].mul(2)).add(e.p[1]).mul(t)
		return a.add(b).mul(6)
	default:
		return vec2{0, 0}
	}
}

func clampf(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
