package msdf

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
)

// IconGlyph is the atlas placement of one icon: its name and UV rectangle
// (0..1) of the distance-field cell within the atlas image.
type IconGlyph struct {
	Name           string
	U0, V0, U1, V1 float32
}

// IconAtlas is a generated single-channel-SDF icon atlas. The RGB channels each
// hold the same SDF value (so the median-of-three shader degenerates correctly)
// and the alpha channel holds the same SDF for outline/glow effects.
type IconAtlas struct {
	Image    *image.RGBA
	Icons    map[string]IconGlyph
	PxRange  float64
	CellSize int
}

// GenerateIconAtlas turns each named image into a cellSize x cellSize SDF cell,
// shelf-packs the cells into one RGBA atlas, and records per-icon UV rects. Nil
// images are skipped. pxRange is the SDF spread in cell pixels; padding is the
// gap (in texels) between packed cells.
func GenerateIconAtlas(named map[string]image.Image, cellSize int, pxRange float64, padding int) (*IconAtlas, error) {
	if cellSize <= 0 {
		return nil, fmt.Errorf("msdf: cellSize must be > 0")
	}
	if pxRange <= 0 {
		pxRange = 4
	}
	if padding < 0 {
		padding = 0
	}

	// Collect non-nil icons in a stable order (sorted by name) so packing and
	// UVs are deterministic.
	names := make([]string, 0, len(named))
	for name, img := range named {
		if img == nil {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	// MSDF every icon up front. The MSDF path vectorizes the silhouette so sharp
	// convex corners (star tips, roof apex, gear/envelope corners) are preserved;
	// RGB holds the median-of-three MSDF and A holds the true single-channel SDF.
	cells := make(map[string]*image.RGBA, len(names))
	for _, name := range names {
		cells[name] = MSDFFromAlpha(named[name], cellSize, pxRange)
	}

	// Shelf-pack equal cellSize squares into a roughly square atlas.
	n := len(names)
	if n == 0 {
		img := image.NewRGBA(image.Rect(0, 0, 1, 1))
		return &IconAtlas{
			Image:    img,
			Icons:    map[string]IconGlyph{},
			PxRange:  pxRange,
			CellSize: cellSize,
		}, nil
	}

	cols := int(math.Ceil(math.Sqrt(float64(n))))
	if cols < 1 {
		cols = 1
	}
	rows := (n + cols - 1) / cols

	cellStride := cellSize + padding
	atlasW := padding + cols*cellStride
	atlasH := padding + rows*cellStride
	if atlasW < 1 {
		atlasW = 1
	}
	if atlasH < 1 {
		atlasH = 1
	}

	img := image.NewRGBA(image.Rect(0, 0, atlasW, atlasH))
	// Background = fully outside: encode a large negative distance so empty atlas
	// regions decode below 0.5. emRange mirrors the per-cell MSDF encoding (one
	// cell spans pxRange/cellSize in normalized em units).
	emRange := pxRange / float64(cellSize)
	bg := encodeDist(-emRange*2, pxRange, emRange)
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i+0] = bg
		img.Pix[i+1] = bg
		img.Pix[i+2] = bg
		img.Pix[i+3] = bg
	}

	out := &IconAtlas{
		Image:    img,
		Icons:    make(map[string]IconGlyph, n),
		PxRange:  pxRange,
		CellSize: cellSize,
	}

	for i, name := range names {
		col := i % cols
		row := i / cols
		ox := padding + col*cellStride
		oy := padding + row*cellStride

		cell := cells[name]
		for py := 0; py < cellSize; py++ {
			for px := 0; px < cellSize; px++ {
				so := cell.PixOffset(px, py)
				do := img.PixOffset(ox+px, oy+py)
				img.Pix[do+0] = cell.Pix[so+0]
				img.Pix[do+1] = cell.Pix[so+1]
				img.Pix[do+2] = cell.Pix[so+2]
				img.Pix[do+3] = cell.Pix[so+3]
			}
		}

		out.Icons[name] = IconGlyph{
			Name: name,
			U0:   float32(ox) / float32(atlasW),
			V0:   float32(oy) / float32(atlasH),
			U1:   float32(ox+cellSize) / float32(atlasW),
			V1:   float32(oy+cellSize) / float32(atlasH),
		}
	}

	return out, nil
}

// LoadPNGIcons loads "<name>_free_interface_icon.png" (falling back to
// "<name>.png") from dir for each requested name, decoding via image/png.
// Missing files are skipped (not fatal) and simply absent from the returned
// map. A returned error indicates a real decode/IO failure on a file that does
// exist.
func LoadPNGIcons(dir string, names []string) (map[string]image.Image, error) {
	out := make(map[string]image.Image, len(names))
	for _, name := range names {
		candidates := []string{
			filepath.Join(dir, name+"_free_interface_icon.png"),
			filepath.Join(dir, name+".png"),
		}
		var path string
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				path = c
				break
			}
		}
		if path == "" {
			continue // missing: skip
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("msdf: open %s: %w", path, err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("msdf: decode %s: %w", path, err)
		}
		out[name] = img
	}
	return out, nil
}

// ReconstructIcon renders the icon named name at outW x outH by sampling the
// atlas MSDF with the median-of-three rule and applying coverage =
// smoothstep(0.5-w, 0.5+w, median). The result is grayscale coverage (255 =
// inside/ink, 0 = outside). This is the CPU equivalent of the MSDF fragment
// shader; the median-of-three keeps sharp corners crisp. Returns a blank image
// for an unknown icon.
func (a *IconAtlas) ReconstructIcon(name string, outW, outH int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, outW, outH))
	g, ok := a.Icons[name]
	if !ok || g.U1 <= g.U0 || g.V1 <= g.V0 {
		return img
	}

	atlasW := a.Image.Bounds().Dx()
	atlasH := a.Image.Bounds().Dy()

	sx0 := float64(g.U0) * float64(atlasW)
	sy0 := float64(g.V0) * float64(atlasH)
	srcW := (float64(g.U1) - float64(g.U0)) * float64(atlasW)
	srcH := (float64(g.V1) - float64(g.V0)) * float64(atlasH)

	// Half antialiasing band in normalized distance: one output pixel covers
	// `scale` source texels; pxRange texels span the full 0..1 range.
	scale := srcW / float64(outW)
	if scale <= 0 {
		scale = 1
	}
	w := 0.5 * scale / a.PxRange
	if w < 1e-4 {
		w = 1e-4
	}

	for py := 0; py < outH; py++ {
		for px := 0; px < outW; px++ {
			fx := sx0 + (float64(px)+0.5)/float64(outW)*srcW - 0.5
			fy := sy0 + (float64(py)+0.5)/float64(outH)*srcH - 0.5
			med := a.sampleIconMedian(fx, fy)
			cov := smoothstep(0.5-w, 0.5+w, med)
			img.SetGray(px, py, color.Gray{Y: uint8(math.Round(cov * 255))})
		}
	}
	return img
}

// sampleIconMedian bilinearly samples the atlas RGB channels at texel
// coordinate (fx,fy) and returns the median-of-three (the MSDF shape value) in
// normalized 0..1 distance space where 0.5 is the edge. Each channel is
// interpolated independently, then the median is taken — the standard MSDF
// reconstruction that preserves sharp corners.
func (a *IconAtlas) sampleIconMedian(fx, fy float64) float64 {
	w := a.Image.Bounds().Dx()
	h := a.Image.Bounds().Dy()
	x0 := int(math.Floor(fx))
	y0 := int(math.Floor(fy))
	tx := fx - float64(x0)
	ty := fy - float64(y0)

	get := func(x, y int) (float64, float64, float64) {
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
		return float64(p[o]) / 255, float64(p[o+1]) / 255, float64(p[o+2]) / 255
	}

	r00, g00, b00 := get(x0, y0)
	r10, g10, b10 := get(x0+1, y0)
	r01, g01, b01 := get(x0, y0+1)
	r11, g11, b11 := get(x0+1, y0+1)

	lerp := func(a, b, t float64) float64 { return a + (b-a)*t }
	bilerp := func(v00, v10, v01, v11 float64) float64 {
		return lerp(lerp(v00, v10, tx), lerp(v01, v11, tx), ty)
	}
	r := bilerp(r00, r10, r01, r11)
	g := bilerp(g00, g10, g01, g11)
	b := bilerp(b00, b10, b01, b11)
	return median3(r, g, b)
}
