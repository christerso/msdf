package msdf

import "math"

// contour is a closed loop of edges.
type contour struct {
	edges []edge
}

// shape is a glyph outline: a set of contours in em-normalized space, Y up.
type shape struct {
	contours []contour
}

// winding returns +1 if the contour is counter-clockwise, -1 if clockwise,
// using the signed area (shoelace) over a polyline approximation of the edges.
func (c *contour) winding() int {
	if len(c.edges) == 0 {
		return 0
	}
	var area float64
	for i := range c.edges {
		e := &c.edges[i]
		// Sample each edge to approximate the area contribution.
		const n = 8
		prev := e.point(0)
		for k := 1; k <= n; k++ {
			cur := e.point(float64(k) / n)
			area += prev.cross(cur)
			prev = cur
		}
	}
	if area > 0 {
		return 1
	}
	if area < 0 {
		return -1
	}
	return 0
}

// isCorner reports whether the angle between two edge directions is sharp
// enough to be treated as a corner. crossThreshold corresponds to ~3 degrees.
func isCorner(inDir, outDir vec2, crossThreshold float64) bool {
	a := inDir.norm()
	b := outDir.norm()
	d := a.dot(b)
	// Concave / reversing direction (dot <= 0) is always a corner.
	if d <= 0 {
		return true
	}
	// Otherwise a corner if the turn (|cross|) exceeds the threshold.
	return math.Abs(a.cross(b)) > crossThreshold
}

// colorEdges assigns each edge a 2-channel color following Chlumsky's method.
// At every corner the color switches so the two edges meeting there share
// exactly one channel; smooth joins keep the color.
func (s *shape) colorEdges(angleThreshold float64) {
	crossThreshold := math.Sin(angleThreshold)
	for ci := range s.contours {
		c := &s.contours[ci]
		n := len(c.edges)
		if n == 0 {
			continue
		}
		if n == 1 {
			// Single-edge contour: split into thirds with rotating colors so
			// all three channels are exercised (teardrop fallback).
			s.contours[ci] = splitIntoThirds(c.edges[0])
			continue
		}

		// Find corner indices (edge i is a corner if the join between edge i-1
		// and edge i is sharp).
		corners := make([]int, 0, n)
		for i := 0; i < n; i++ {
			prev := &c.edges[(i-1+n)%n]
			cur := &c.edges[i]
			if isCorner(prev.direction(1), cur.direction(0), crossThreshold) {
				corners = append(corners, i)
			}
		}

		switch len(corners) {
		case 0:
			// Smooth closed loop (e.g. 'O'): single color all around. Use white
			// minus nothing won't preserve sharpness, but there are no corners.
			// Per the reference, a smooth contour gets two alternating colors;
			// we use a single non-white color so the field is consistent.
			for i := range c.edges {
				c.edges[i].color = colWhite
			}
		case 1:
			// One corner (teardrop-like): split the loop into three colored arcs.
			s.contours[ci] = colorTeardrop(c.edges, corners[0])
		default:
			// General case: walk corner-to-corner segments, alternating between
			// two colors that share one channel at each corner.
			colorByCorners(c.edges, corners)
		}
	}
}

// colors that share exactly one channel pairwise. We alternate between two of
// them along the contour, switching at each corner.
var altColors = [2]edgeColor{colMagenta, colYellow} // share R

// colorByCorners assigns colors so adjacent segments (separated by a corner)
// differ and share exactly one channel.
func colorByCorners(edges []edge, corners []int) {
	n := len(edges)
	// Build segments: each runs from one corner up to (not including) the next.
	// Assign alternating colors; if there is an odd number of corners, the seam
	// gets a third color to avoid two equal-colored segments meeting.
	numSeg := len(corners)
	// Choose three colors that pairwise share one channel.
	palette := [3]edgeColor{colYellow, colCyan, colMagenta}
	colorIdx := 0
	for sIdx := 0; sIdx < numSeg; sIdx++ {
		start := corners[sIdx]
		end := corners[(sIdx+1)%numSeg]
		// Pick color for this segment.
		col := palette[colorIdx%3]
		// Advance the palette; for the last segment when count is odd, ensure it
		// differs from the first segment's color by skipping ahead.
		if sIdx == numSeg-1 && numSeg%2 == 1 {
			// last segment of odd count: use the third color so neither the
			// previous nor the first segment matches.
			col = palette[2]
		}
		// Walk edges from start to end (wrapping).
		for i := start; ; i = (i + 1) % n {
			edges[i].color = col
			if (i+1)%n == end {
				break
			}
		}
		colorIdx++
	}
}

// colorTeardrop handles a contour with exactly one corner. The loop is divided
// into three arcs that cycle through three colors so corners stay sharp.
func colorTeardrop(edges []edge, corner int) contour {
	n := len(edges)
	palette := [3]edgeColor{colYellow, colCyan, colMagenta}
	// Distribute the n edges (starting at the corner) into three roughly equal
	// arcs.
	for k := 0; k < n; k++ {
		idx := (corner + k) % n
		third := (k * 3) / n // 0,1,2
		if third > 2 {
			third = 2
		}
		edges[idx].color = palette[third]
	}
	return contour{edges: edges}
}

// splitIntoThirds splits a single edge into three sub-edges with rotating
// colors (fallback for single-edge contours).
func splitIntoThirds(e edge) contour {
	a := subEdge(e, 0, 1.0/3.0)
	b := subEdge(e, 1.0/3.0, 2.0/3.0)
	c := subEdge(e, 2.0/3.0, 1.0)
	a.color = colYellow
	b.color = colCyan
	c.color = colMagenta
	return contour{edges: []edge{a, b, c}}
}

// subEdge extracts the portion of e for t in [t0,t1] as a new edge of the same
// kind, using de Casteljau subdivision.
func subEdge(e edge, t0, t1 float64) edge {
	switch e.kind {
	case kindLine:
		return edge{kind: kindLine, p: [4]vec2{e.point(t0), e.point(t1)}}
	case kindQuad:
		p0 := e.point(t0)
		p2 := e.point(t1)
		// Control point: intersection of tangents, approximated via midpoint
		// derivative. Use the standard split formula.
		tm := (t0 + t1) / 2
		mid := e.point(tm)
		// Solve for p1 such that quad(0.5)=mid given endpoints p0,p2:
		// mid = 0.25 p0 + 0.5 p1 + 0.25 p2 => p1 = 2*mid - 0.5*(p0+p2)
		p1 := mid.mul(2).sub(p0.add(p2).mul(0.5))
		return edge{kind: kindQuad, p: [4]vec2{p0, p1, p2}}
	default: // cubic
		p0 := e.point(t0)
		p3 := e.point(t1)
		// Derivatives at the ends scaled by (t1-t0) give the cubic control pts.
		d0 := e.direction(t0).mul((t1 - t0) / 3.0)
		d3 := e.direction(t1).mul((t1 - t0) / 3.0)
		p1 := p0.add(d0)
		p2 := p3.sub(d3)
		return edge{kind: kindCubic, p: [4]vec2{p0, p1, p2, p3}}
	}
}
