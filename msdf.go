// Package msdf generates multi-channel signed distance field (MTSDF) font
// atlases in pure Go. The atlas RGB channels hold a 3-channel MSDF (sharp
// corners via the median-of-three rule) and the alpha channel holds a true
// single-channel SDF of the same glyph (for outlines, glows and shadows).
//
// It parses TrueType/OpenType outlines with golang.org/x/image/font/sfnt,
// implements Chlumsky-style edge coloring and msdfgen-style error correction,
// and exposes per-glyph metrics so a renderer can draw crisp scalable text.
package msdf

import (
	"fmt"
	"image"
	"math"
	"sort"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Options controls atlas generation.
type Options struct {
	// PxRange is the distance-field spread in texels (e.g. 4). Distances are
	// divided by this when encoded to the 0..1 texel range.
	PxRange float64
	// GlyphSize is the em raster size (in texels) used for each glyph cell.
	GlyphSize int
	// Padding is the number of empty texels between packed glyphs.
	Padding int
}

// Glyph holds atlas placement and em-space metrics for one rune.
type Glyph struct {
	Rune rune
	// Atlas UV coordinates (0..1) of the glyph's distance-field quad.
	U0, V0, U1, V1 float32
	// Glyph quad in em units relative to the pen/baseline. PlaneB/T are the
	// bottom/top, with +Y up.
	PlaneL, PlaneB, PlaneR, PlaneT float32
	// Advance in em units.
	Advance float32
}

// Atlas is a generated MTSDF font atlas.
type Atlas struct {
	Image      *image.RGBA      // RGB = MSDF, A = true SDF
	Glyphs     map[rune]Glyph
	PxRange    float64
	LineHeight float32 // em units
	Ascent     float32 // em units, +Y up
	Descent    float32 // em units, negative (below baseline)
}

// ASCII returns the printable ASCII runes 0x20..0x7E.
func ASCII() []rune {
	out := make([]rune, 0, 0x7F-0x20)
	for r := rune(0x20); r <= 0x7E; r++ {
		out = append(out, r)
	}
	return out
}

const cornerAngleThreshold = 3.0 * math.Pi / 180.0 // ~3 degrees

// Generate parses the font, builds an MTSDF for each rune, packs them into one
// RGBA atlas and fills in metrics.
func Generate(fontData []byte, runes []rune, opt Options) (*Atlas, error) {
	if opt.GlyphSize <= 0 {
		return nil, fmt.Errorf("msdf: GlyphSize must be > 0")
	}
	if opt.PxRange <= 0 {
		opt.PxRange = 4
	}
	if opt.Padding < 0 {
		opt.Padding = 0
	}

	f, err := sfnt.Parse(fontData)
	if err != nil {
		return nil, fmt.Errorf("msdf: parse font: %w", err)
	}
	var buf sfnt.Buffer
	upem := float64(f.UnitsPerEm())
	if upem == 0 {
		return nil, fmt.Errorf("msdf: font reports 0 units per em")
	}
	// Load at ppem = unitsPerEm so returned 26.6 coordinates are in font units.
	// Int26_6 is fixed-point: 1 unit == 64, so shift the em count left by 6.
	ppem := fixed.Int26_6(f.UnitsPerEm()) << 6

	// Font-wide vertical metrics.
	metrics, err := f.Metrics(&buf, ppem, font.HintingNone)
	if err != nil {
		return nil, fmt.Errorf("msdf: metrics: %w", err)
	}
	ascent := float64(metrics.Ascent) / 64.0 / upem
	descent := -float64(metrics.Descent) / 64.0 / upem
	lineHeight := float64(metrics.Height) / 64.0 / upem

	// The field range expressed in em units, used to expand the glyph cell so
	// the spread fits around the outline.
	emRange := opt.PxRange / float64(opt.GlyphSize)

	type rendered struct {
		r      rune
		field  []chanDist
		w, h   int
		planeL float64
		planeB float64
		planeR float64
		planeT float64
		adv    float64
	}

	var glyphs []rendered

	for _, r := range runes {
		gi, err := f.GlyphIndex(&buf, r)
		if err != nil {
			return nil, fmt.Errorf("msdf: glyph index for %q: %w", r, err)
		}
		// Advance width.
		adv, err := f.GlyphAdvance(&buf, gi, ppem, font.HintingNone)
		if err != nil {
			return nil, fmt.Errorf("msdf: advance for %q: %w", r, err)
		}
		advEm := float64(adv) / 64.0 / upem

		segs, err := f.LoadGlyph(&buf, gi, ppem, nil)
		if err != nil {
			// Some runes (e.g. space) have no outline; that's not fatal.
			segs = nil
		}

		shp := segmentsToShape(segs, upem)

		if len(shp.contours) == 0 {
			// Blank glyph (space): no field, just record advance.
			glyphs = append(glyphs, rendered{r: r, adv: advEm})
			continue
		}

		shp.colorEdges(cornerAngleThreshold)

		// Outline bounds in em space (+Y up).
		minX, minY, maxX, maxY := shp.bounds()
		// Expand by the field range so the spread is captured.
		minX -= emRange
		minY -= emRange
		maxX += emRange
		maxY += emRange

		// Cell pixel size proportional to em extent.
		cellW := int(math.Ceil((maxX - minX) * float64(opt.GlyphSize)))
		cellH := int(math.Ceil((maxY - minY) * float64(opt.GlyphSize)))
		if cellW < 1 {
			cellW = 1
		}
		if cellH < 1 {
			cellH = 1
		}

		field := computeMSDF(&shp, cellW, cellH, minX, minY, maxX, maxY)
		emPerTexel := (maxX - minX) / float64(cellW)
		errorCorrect(field, cellW, cellH, emPerTexel)

		glyphs = append(glyphs, rendered{
			r: r, field: field, w: cellW, h: cellH,
			planeL: minX, planeB: minY, planeR: maxX, planeT: maxY,
			adv: advEm,
		})
	}

	// Pack non-empty glyph cells into one atlas using a simple shelf packer.
	var boxes []box
	for i := range glyphs {
		if glyphs[i].field != nil {
			boxes = append(boxes, box{i, glyphs[i].w, glyphs[i].h})
		}
	}
	// Tallest first improves shelf packing.
	sort.Slice(boxes, func(a, b int) bool { return boxes[a].h > boxes[b].h })

	pad := opt.Padding
	atlasW := chooseAtlasWidth(boxes, pad)
	placements := make(map[int][2]int) // glyph idx -> x,y
	cursorX, cursorY, shelfH := pad, pad, 0
	for _, b := range boxes {
		if cursorX+b.w+pad > atlasW {
			cursorX = pad
			cursorY += shelfH + pad
			shelfH = 0
		}
		placements[b.idx] = [2]int{cursorX, cursorY}
		cursorX += b.w + pad
		if b.h > shelfH {
			shelfH = b.h
		}
	}
	atlasH := cursorY + shelfH + pad
	if atlasW < 1 {
		atlasW = 1
	}
	if atlasH < 1 {
		atlasH = 1
	}

	img := image.NewRGBA(image.Rect(0, 0, atlasW, atlasH))
	// Background: pack a large negative (fully outside) distance so empty atlas
	// regions decode to "outside".
	bg := encodeDist(-emRange*2, opt.PxRange, emRange)
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i+0] = bg
		img.Pix[i+1] = bg
		img.Pix[i+2] = bg
		img.Pix[i+3] = bg
	}

	out := &Atlas{
		Image:      img,
		Glyphs:     make(map[rune]Glyph, len(glyphs)),
		PxRange:    opt.PxRange,
		LineHeight: float32(lineHeight),
		Ascent:     float32(ascent),
		Descent:    float32(descent),
	}

	for i := range glyphs {
		g := &glyphs[i]
		gl := Glyph{
			Rune:    g.r,
			Advance: float32(g.adv),
			PlaneL:  float32(g.planeL),
			PlaneB:  float32(g.planeB),
			PlaneR:  float32(g.planeR),
			PlaneT:  float32(g.planeT),
		}
		if g.field != nil {
			pos := placements[i]
			ox, oy := pos[0], pos[1]
			// Blit field into atlas, encoding em distances to 0..1 bytes.
			for py := 0; py < g.h; py++ {
				for px := 0; px < g.w; px++ {
					cd := g.field[py*g.w+px]
					o := img.PixOffset(ox+px, oy+py)
					img.Pix[o+0] = encodeDist(cd.r, opt.PxRange, emRange)
					img.Pix[o+1] = encodeDist(cd.g, opt.PxRange, emRange)
					img.Pix[o+2] = encodeDist(cd.b, opt.PxRange, emRange)
					img.Pix[o+3] = encodeDist(cd.a, opt.PxRange, emRange)
				}
			}
			gl.U0 = float32(ox) / float32(atlasW)
			gl.V0 = float32(oy) / float32(atlasH)
			gl.U1 = float32(ox+g.w) / float32(atlasW)
			gl.V1 = float32(oy+g.h) / float32(atlasH)
		}
		out.Glyphs[g.r] = gl
	}

	return out, nil
}

// encodeDist maps a signed distance (em units) to a 0..255 byte. distance==0
// maps to 0.5 (128). emRange is the em-space half-spread; the divisor converts
// em distance to the normalized texel range used by msdfgen.
func encodeDist(dEm, pxRange, emRange float64) uint8 {
	// Convert em distance to texel distance, then normalize by pxRange.
	texels := dEm / emRange * pxRange
	v := texels/pxRange + 0.5
	v = clampf(v, 0, 1)
	return uint8(math.Round(v * 255))
}

// box is one glyph cell to pack.
type box struct {
	idx  int
	w, h int
}

// chooseAtlasWidth picks a width that yields a roughly square atlas.
func chooseAtlasWidth(boxes []box, pad int) int {
	var area, maxW int
	for _, b := range boxes {
		area += (b.w + pad) * (b.h + pad)
		if b.w+2*pad > maxW {
			maxW = b.w + 2*pad
		}
	}
	w := int(math.Sqrt(float64(area)) * 1.2)
	if w < maxW {
		w = maxW
	}
	if w < 1 {
		w = 1
	}
	return w
}

// segmentsToShape converts sfnt segments (font units, Y down) into a shape in
// em-normalized space with Y up.
func segmentsToShape(segs sfnt.Segments, upem float64) shape {
	var sh shape
	var cur *contour
	var pen vec2
	var start vec2

	conv := func(p fixed.Point26_6) vec2 {
		// sfnt coords are 26.6 fixed of font units, Y increases down.
		x := float64(p.X) / 64.0 / upem
		y := float64(p.Y) / 64.0 / upem
		return vec2{x, -y} // flip to Y up
	}

	flush := func() {
		if cur != nil && len(cur.edges) > 0 {
			// Close the contour if there is a gap.
			last := cur.edges[len(cur.edges)-1].point(1)
			if last.sub(start).len() > 1e-9 {
				cur.edges = append(cur.edges, edge{kind: kindLine, p: [4]vec2{last, start}})
			}
			sh.contours = append(sh.contours, *cur)
		}
		cur = nil
	}

	for _, s := range segs {
		switch s.Op {
		case sfnt.SegmentOpMoveTo:
			flush()
			cur = &contour{}
			pen = conv(s.Args[0])
			start = pen
		case sfnt.SegmentOpLineTo:
			to := conv(s.Args[0])
			cur.edges = append(cur.edges, edge{kind: kindLine, p: [4]vec2{pen, to}})
			pen = to
		case sfnt.SegmentOpQuadTo:
			c1 := conv(s.Args[0])
			to := conv(s.Args[1])
			cur.edges = append(cur.edges, edge{kind: kindQuad, p: [4]vec2{pen, c1, to}})
			pen = to
		case sfnt.SegmentOpCubeTo:
			c1 := conv(s.Args[0])
			c2 := conv(s.Args[1])
			to := conv(s.Args[2])
			cur.edges = append(cur.edges, edge{kind: kindCubic, p: [4]vec2{pen, c1, c2, to}})
			pen = to
		}
	}
	flush()
	return sh
}

// bounds returns the em-space bounding box of the shape (+Y up).
func (s *shape) bounds() (minX, minY, maxX, maxY float64) {
	minX, minY = math.Inf(1), math.Inf(1)
	maxX, maxY = math.Inf(-1), math.Inf(-1)
	upd := func(p vec2) {
		if p.X < minX {
			minX = p.X
		}
		if p.Y < minY {
			minY = p.Y
		}
		if p.X > maxX {
			maxX = p.X
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}
	for ci := range s.contours {
		for ei := range s.contours[ci].edges {
			e := &s.contours[ci].edges[ei]
			const n = 8
			for k := 0; k <= n; k++ {
				upd(e.point(float64(k) / n))
			}
		}
	}
	if math.IsInf(minX, 1) {
		return 0, 0, 0, 0
	}
	return minX, minY, maxX, maxY
}
