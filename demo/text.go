package main

// MSDF text renderer, adapted from chime/text (font.go + renderer.go). Instead
// of loading a baked PNG+JSON atlas, it takes a live *msdf.Atlas (RGB = MSDF,
// A = true SDF) generated at startup, uploads it as a mipmapped 2D texture with
// a trilinear sampler, and draws batched glyph quads with the Chlumsky
// screen-px-range shader. Self-contained: no chime imports.

import (
	_ "embed"
	"fmt"
	"unsafe"

	"github.com/christerso/msdf"
	"github.com/christerso/vulkan-go/vk"
)

//go:embed shaders/msdf.vert.spv
var msdfVert []byte

//go:embed shaders/msdf.frag.spv
var msdfFrag []byte

// glyph is a single glyph's atlas placement and layout metrics in em units.
type glyph struct {
	u0, v0, u1, v1 float32
	pl, pb, pr, pt float32
	adv            float32
}

// font holds the uploaded atlas texture and parsed glyph metrics.
type font struct {
	device  vk.Device
	image   vk.AllocImage
	view    vk.ImageView
	sampler vk.Sampler
	pxRange float32
	glyphs  map[rune]glyph
}

// uploadFont uploads a generated atlas as a mipmapped 2D texture with a
// trilinear sampler (maxLod = mip count). The full mip chain plus trilinear
// sampling kills the shimmer/crawl on minified text while magnification still
// reads mip 0 (razor-sharp zoomed-in glyphs).
func uploadFont(ctx *gpuContext, atlas *msdf.Atlas) (*font, error) {
	b := atlas.Image.Bounds()
	w, h := b.Dx(), b.Dy()

	d := ctx.Device()
	img, view, mipLevels, err := d.CreateTexture2DMipmapped(ctx.PhysicalDevice(), ctx.Queue(), ctx.CommandPool(),
		uint32(w), uint32(h), atlas.Image.Pix)
	if err != nil {
		return nil, fmt.Errorf("text: upload atlas: %w", err)
	}
	sampler, err := d.CreateSampler(vk.SamplerConfig{
		MagFilter:    vk.FilterLinear,
		MinFilter:    vk.FilterLinear,
		MipmapMode:   vk.SamplerMipmapModeLinear,
		AddressModeU: vk.SamplerAddressModeClampToEdge,
		AddressModeV: vk.SamplerAddressModeClampToEdge,
		AddressModeW: vk.SamplerAddressModeClampToEdge,
		MaxLod:       float32(mipLevels),
	})
	if err != nil {
		d.DestroyImageView(view)
		d.DestroyImage(img)
		return nil, fmt.Errorf("text: create sampler: %w", err)
	}

	f := &font{
		device:  d,
		image:   img,
		view:    view,
		sampler: sampler,
		pxRange: float32(atlas.PxRange),
		glyphs:  make(map[rune]glyph, len(atlas.Glyphs)),
	}
	// The atlas generator emits V0 = top row in Vulkan texture space already, so
	// the metrics map straight across to the renderer's quad convention.
	for r, g := range atlas.Glyphs {
		f.glyphs[r] = glyph{
			u0: g.U0, v0: g.V0, u1: g.U1, v1: g.V1,
			pl: g.PlaneL, pb: g.PlaneB, pr: g.PlaneR, pt: g.PlaneT,
			adv: g.Advance,
		}
	}
	return f, nil
}

func (f *font) destroy() {
	f.device.DestroySampler(f.sampler)
	f.device.DestroyImageView(f.view)
	f.device.DestroyImage(f.image)
}

// vertex is one glyph-quad corner: screen-pixel position, atlas UV, RGBA color.
type vertex struct {
	x, y       float32
	u, v       float32
	r, g, b, a float32
}

// pushConstant carries the ortho transform (screen px -> clip, Y down) and the
// atlas pxRange for the screen-px-range fragment formula.
type pushConstant struct {
	scaleX, scaleY   float32
	offsetX, offsetY float32
	pxRange          float32
	pad0, pad1, pad2 float32
}

// renderer batches glyph quads for one frame and draws them with the MSDF
// pipeline (2D, ortho, alpha blend, combined-image-sampler descriptor).
type renderer struct {
	device     vk.Device
	font       *font
	layout     vk.PipelineLayout
	descLayout vk.DescriptorSetLayout
	descPool   vk.DescriptorPool
	dset       vk.DescriptorSet
	pipeline   vk.Pipeline
	vs, fs     vk.ShaderModule

	maxGlyphs int
	vbufs     [framesInFlight]vk.AllocBuffer
	scratch   []vertex

	screenW, screenH float32
}

func newRenderer(ctx *gpuContext, f *font, maxGlyphs int) (*renderer, error) {
	d := ctx.Device()
	pd := ctx.PhysicalDevice()
	r := &renderer{device: d, font: f, maxGlyphs: maxGlyphs}
	r.scratch = make([]vertex, 0, maxGlyphs*6)

	var err error
	r.vs, err = d.CreateShaderModule(msdfVert)
	if err != nil {
		return nil, err
	}
	r.fs, err = d.CreateShaderModule(msdfFrag)
	if err != nil {
		return nil, err
	}

	r.descLayout, err = d.CreateDescriptorSetLayout([]vk.DescriptorBinding{
		{Binding: 0, Type: vk.DescriptorCombinedImageSampler, Count: 1, Stages: vk.ShaderStageFragment},
	})
	if err != nil {
		return nil, err
	}
	pushSize := uint32(unsafe.Sizeof(pushConstant{}))
	r.layout, err = d.CreatePipelineLayout([]vk.DescriptorSetLayout{r.descLayout},
		vk.ShaderStageVertex|vk.ShaderStageFragment, pushSize)
	if err != nil {
		return nil, err
	}

	r.pipeline, err = d.CreateGraphicsPipeline(vk.GraphicsPipelineConfig{
		Layout:       r.layout,
		RenderPass:   ctx.RenderPass(),
		VertexShader: r.vs,
		FragShader:   r.fs,
		Bindings: []vk.VertexInputBinding{
			{Binding: 0, Stride: uint32(unsafe.Sizeof(vertex{})), InputRate: vk.VertexInputRateVertex},
		},
		Attributes: []vk.VertexInputAttribute{
			{Location: 0, Binding: 0, Format: vk.FormatR32G32Sfloat, Offset: 0},
			{Location: 1, Binding: 0, Format: vk.FormatR32G32Sfloat, Offset: 8},
			{Location: 2, Binding: 0, Format: vk.FormatR32G32B32A32Sfloat, Offset: 16},
		},
		Topology:    vk.TopologyTriangleList,
		PolygonMode: vk.PolygonFill,
		CullMode:    vk.CullNone,
		FrontFace:   vk.FrontFaceCounterClockwise,
		DepthTest:   false,
		DepthWrite:  false,
		Blend:       true,
	})
	if err != nil {
		return nil, err
	}

	r.descPool, err = d.CreateDescriptorPool(1, map[vk.DescriptorType]uint32{
		vk.DescriptorCombinedImageSampler: 1,
	})
	if err != nil {
		return nil, err
	}
	r.dset, err = d.AllocateDescriptorSet(r.descPool, r.descLayout)
	if err != nil {
		return nil, err
	}
	d.UpdateImageDescriptor(r.dset, 0, f.view, f.sampler)

	vbufSize := vk.DeviceSize(maxGlyphs * 6 * int(unsafe.Sizeof(vertex{})))
	for i := 0; i < framesInFlight; i++ {
		r.vbufs[i], err = d.CreateBuffer(pd, vk.BufferConfig{
			Size:       vbufSize,
			Usage:      vk.BufferUsageVertexBuffer,
			Properties: vk.MemoryHostVisible | vk.MemoryHostCoherent,
			Map:        true,
		})
		if err != nil {
			return nil, err
		}
	}
	return r, nil
}

// begin starts a new batch for a frame with the given screen size in pixels.
func (r *renderer) begin(screenW, screenH float32) {
	r.screenW = screenW
	r.screenH = screenH
	r.scratch = r.scratch[:0]
}

// measure returns the advance width of s in screen pixels at pixelHeight.
func (r *renderer) measure(s string, pixelHeight float32) float32 {
	var w float32
	for _, ch := range s {
		g, ok := r.font.glyphs[ch]
		if !ok {
			continue
		}
		w += g.adv * pixelHeight
	}
	return w
}

// text appends glyph quads for s. (x,y) is the pen baseline in screen pixels
// (top-left origin); pixelHeight is the em size in pixels; col is RGBA.
func (r *renderer) text(s string, x, y, pixelHeight float32, col [4]float32) {
	pen := x
	for _, ch := range s {
		g, ok := r.font.glyphs[ch]
		if !ok {
			continue
		}
		if len(r.scratch)+6 > cap(r.scratch) {
			return
		}
		// Glyph quad in em units (baseline origin, Y up) -> screen pixels
		// (top-left origin, Y down).
		x0 := pen + g.pl*pixelHeight
		x1 := pen + g.pr*pixelHeight
		y0 := y - g.pt*pixelHeight
		y1 := y - g.pb*pixelHeight

		c := col
		v00 := vertex{x0, y0, g.u0, g.v0, c[0], c[1], c[2], c[3]}
		v10 := vertex{x1, y0, g.u1, g.v0, c[0], c[1], c[2], c[3]}
		v11 := vertex{x1, y1, g.u1, g.v1, c[0], c[1], c[2], c[3]}
		v01 := vertex{x0, y1, g.u0, g.v1, c[0], c[1], c[2], c[3]}

		r.scratch = append(r.scratch, v00, v10, v11, v00, v11, v01)
		pen += g.adv * pixelHeight
	}
}

// flush uploads the batched vertices and records the draw into the frame.
func (r *renderer) flush(f frame) {
	n := len(r.scratch)
	if n == 0 {
		return
	}
	vk.CopyToMapped(r.vbufs[f.Slot].Mapped, asBytes(r.scratch))

	pc := pushConstant{
		scaleX:  2.0 / r.screenW,
		scaleY:  2.0 / r.screenH,
		offsetX: -1.0,
		offsetY: -1.0,
		pxRange: r.font.pxRange,
	}
	cmd := f.Cmd
	cmd.BindPipeline(r.pipeline)
	cmd.BindDescriptorSet(r.layout, 0, r.dset)
	cmd.PushConstants(r.layout, vk.ShaderStageVertex|vk.ShaderStageFragment, 0,
		unsafe.Pointer(&pc), uint32(unsafe.Sizeof(pc)))
	cmd.BindVertexBuffer(r.vbufs[f.Slot].Buffer, 0)
	cmd.Draw(uint32(n), 1, 0, 0)
}

func (r *renderer) destroy() {
	d := r.device
	for i := 0; i < framesInFlight; i++ {
		d.DestroyBuffer(r.vbufs[i])
	}
	d.DestroyDescriptorPool(r.descPool)
	d.DestroyPipeline(r.pipeline)
	d.DestroyPipelineLayout(r.layout)
	d.DestroyDescriptorSetLayout(r.descLayout)
	d.DestroyShaderModule(r.vs)
	d.DestroyShaderModule(r.fs)
}

func asBytes[T any](s []T) []byte {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), len(s)*int(unsafe.Sizeof(s[0])))
}
