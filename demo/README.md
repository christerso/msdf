# msdf zoom demo

A self-contained MSDF text zoom showcase. It is the canonical example of three
packages working together with **no cgo**:

- [github.com/christerso/msdf](https://github.com/christerso/msdf) — pure-Go MTSDF
  atlas generation (`msdf.Generate`).
- [github.com/christerso/vulkan-go](https://github.com/christerso/vulkan-go) — a
  purego Vulkan binding (`vk`).
- [github.com/christerso/sdl3](https://github.com/christerso/sdl3) — a purego
  SDL3 binding for windowing and the Vulkan surface.

## What it shows

At startup the demo **generates an MTSDF atlas live** from a serif font
(Noto Serif, falling back to DejaVu Serif) via `msdf.Generate` — nothing is
committed to disk. The atlas (RGB = multi-channel SDF, A = true SDF) is uploaded
as a mipmapped Vulkan texture with a trilinear sampler.

It then lays out a wide 2D field of serif labels and runs a single smooth,
time-based, continuous zoom in and out on a fixed focal point. The fragment
shader uses the Chlumsky screen-px-range MSDF formula (median-of-three) so a
glyph stays razor sharp at any magnification, while the mipmapped trilinear
sampler keeps minified text smooth instead of crawling.

- **Zoomed in:** a few serif glyphs fill the screen with razor-sharp edges —
  clean serifs, smooth thick/thin curves, no fraying, no blur. This is the MSDF
  proof.

  ![deep zoom](preview_zoom_in.png)

- **Zoomed out:** many small serif labels, smooth and anti-aliased thanks to the
  mip chain — no crawl, no jaggies.

  ![wide view](preview_zoom_out.png)

## How to run

From the repository root (with the Go workspace active):

```
go run ./demo
```

Or from this directory:

```
go run .
```

Press Escape or close the window to quit.

### Flags

- `-frames N` — exit after N frames (`0`, the default, runs until the window is
  closed).
- `-validate` — enable the Vulkan validation layer (default `true`).

## Layout

- `main.go` — font load + atlas generation, the SDL window, the label field, and
  the time-based zoom camera.
- `gpu.go` — condensed Vulkan context: instance (with surface extensions +
  validation), device, swapchain, depth, color+depth render pass, and the
  frames-in-flight Begin/End loop.
- `text.go` — the MSDF text renderer: uploads the generated atlas as a mipmapped
  texture, builds the alpha-blended 2D pipeline, and batches glyph quads.
- `shaders/msdf.{vert,frag}` — the MSDF shaders, compiled to SPIR-V with `glslc`
  and embedded with `go:embed`.

To rebuild the shaders after editing them:

```
glslc shaders/msdf.vert -o shaders/msdf.vert.spv
glslc shaders/msdf.frag -o shaders/msdf.frag.spv
```
