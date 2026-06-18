# msdf

Multi-channel signed distance field text and icon rendering for Go. Pure Go, no
cgo. Generates MTSDF atlases from TrueType/OpenType fonts and SDF/MSDF atlases
from raster icons, so text and icons stay crisp at any scale from one small
atlas.

Text stays sharp when magnified far past the atlas resolution:

![zoom](demo/preview_zoom_in.png)

The same atlas reconstructs filled glyphs, outlines, and glows from its channels:

![effects](preview_effects.png)

Raster icons become scalable distance-field icons with preserved corners:

![icons](preview_icons.png)

## What it does

- **MTSDF font atlases.** `Generate` produces a 4-channel atlas: RGB is a
  multi-channel SDF (sharp corners via the median-of-three rule) and the alpha
  channel is a true SDF (for outlines, glows, and soft shadows). Includes the
  msdfgen-style error-correction pass, so the field is safe under GPU bilinear
  filtering (no frayed edges when magnified).
- **Image SDF/MSDF icons.** `SDFFromAlpha` and `MSDFFromAlpha` turn a
  transparent PNG's alpha mask into a distance field. `MSDFFromAlpha` traces the
  silhouette to vector contours first, so icon corners stay sharp.
- **Atlas packing and metrics.** Glyph UVs, plane bounds, and advances for
  layout; named icon atlases for UI use.

The core package depends only on `golang.org/x/image` (font parsing). No cgo.

## Install

```
go get github.com/christerso/msdf
```

## Font usage

```go
atlas, err := msdf.Generate(fontData, msdf.ASCII(), msdf.Options{
    GlyphSize: 96,
    PxRange:   6,
    Padding:   2,
})
// atlas.Image is the RGBA MTSDF atlas; atlas.Glyphs maps runes to UVs/metrics.
```

Render with the standard MSDF shader (median of the RGB channels, screen-pixel
range from the derivative of the texture coordinate). The alpha channel gives a
true SDF for outline and glow effects.

## Icon usage

```go
imgs, _ := msdf.LoadPNGIcons("icons", []string{"home", "search", "settings"})
atlas, _ := msdf.GenerateIconAtlas(imgs, 64, 6, 2)
// atlas.Icons["home"] holds the UV rect; render through the same MSDF shader.
```

## Demo

`demo/` is a self-contained zoom showcase that generates a Noto Serif atlas at
startup and renders a smooth continuous zoom with Vulkan. It uses
[vulkan-go](https://github.com/christerso/vulkan-go) and
[sdl3](https://github.com/christerso/sdl3), so it is a working example of the
three libraries together. See `demo/README.md`.

![small text](demo/preview_zoom_out.png)

## API

Fonts:
- `Generate(fontData []byte, runes []rune, opt Options) (*Atlas, error)`
- `ASCII() []rune`
- `Atlas{Image *image.RGBA; Glyphs map[rune]Glyph; PxRange float64; LineHeight, Ascent, Descent float32}`
- `Glyph{Rune; U0,V0,U1,V1; PlaneL,PlaneB,PlaneR,PlaneT; Advance}`
- `(*Atlas) ReconstructGlyph(r rune, w, h int) *image.Gray`
- `(*Atlas) SampleGlyph(r rune, u, v float64) (median, alpha float64, ok bool)`

Icons:
- `SDFFromAlpha(img image.Image, outSize int, pxRange float64) *image.RGBA`
- `MSDFFromAlpha(img image.Image, outSize int, pxRange float64) *image.RGBA`
- `GenerateIconAtlas(named map[string]image.Image, cellSize int, pxRange float64, padding int) (*IconAtlas, error)`
- `LoadPNGIcons(dir string, names []string) (map[string]image.Image, error)`
- `IconAtlas{Image; Icons map[string]IconGlyph; PxRange; CellSize}`, `(*IconAtlas) ReconstructIcon(name string, w, h int) *image.Gray`

## License

MIT. See LICENSE.
