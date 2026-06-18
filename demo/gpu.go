package main

// Condensed Vulkan context, adapted from chime/gpu (gpu.go + swapchain.go).
// It sets up instance (with surface extensions + validation), device, swapchain,
// depth buffer, a color+depth render pass, and a frames-in-flight Begin/End loop.
// Self-contained: no chime imports. The window is the sdl3 *sdl.Window directly.

import (
	"fmt"
	"math"

	sdl "github.com/christerso/sdl3"
	"github.com/christerso/vulkan-go/vk"
)

// framesInFlight is the number of frames the CPU may work ahead.
const framesInFlight = 2

type frameData struct {
	cmd            vk.CommandBuffer
	imageAvailable vk.Semaphore
	inFlight       vk.Fence
}

// gpuContext owns the Vulkan device and swapchain.
type gpuContext struct {
	win         *sdl.Window
	instance    vk.Instance
	messenger   vk.DebugMessenger
	hasMsgr     bool
	surface     vk.SurfaceKHR
	pd          vk.PhysicalDevice
	device      vk.Device
	queue       vk.Queue
	gfxFamily   uint32
	cmdPool     vk.CommandPool
	renderPass  vk.RenderPass
	format      vk.Format
	colorSpace  uint32
	depthFormat vk.Format
	present     vk.PresentMode
	clearColor  [4]float32

	sc     *swapchain
	frames [framesInFlight]frameData
	frame  int
}

// frame is the recording context for one frame.
type frame struct {
	Cmd    vk.CommandBuffer
	Extent vk.Extent2D
	Slot   int // frames-in-flight index, for per-frame caller resources

	imageIndex uint32
}

// newGPU creates a Vulkan context for the given SDL window.
func newGPU(win *sdl.Window, appName string, validate bool, clear [4]float32) (*gpuContext, error) {
	if err := vk.Load(); err != nil {
		return nil, err
	}
	c := &gpuContext{win: win, clearColor: clear}

	exts := append(win.VulkanInstanceExtensions(), vk.ExtDebugUtils)
	var layers []string
	if validate {
		layers = []string{vk.ValidationLayer}
	}
	var err error
	c.instance, err = vk.CreateInstance(vk.InstanceConfig{
		ApplicationName: appName,
		EngineName:      "msdf-demo",
		Extensions:      exts,
		Layers:          layers,
	})
	if err != nil {
		return nil, err
	}
	if validate {
		if c.messenger, err = c.instance.CreateDebugMessenger(); err == nil {
			c.hasMsgr = true
		}
	}

	surf, err := win.VulkanCreateSurface(uintptr(c.instance))
	if err != nil {
		c.destroy()
		return nil, err
	}
	c.surface = vk.SurfaceKHR(surf)

	devices, err := c.instance.EnumeratePhysicalDevices()
	if err != nil || len(devices) == 0 {
		c.destroy()
		return nil, fmt.Errorf("gpu: no Vulkan devices")
	}
	c.pd = devices[0]
	c.gfxFamily, err = c.pd.GraphicsFamily()
	if err != nil {
		c.destroy()
		return nil, err
	}
	if !c.pd.SurfaceSupport(c.gfxFamily, c.surface) {
		c.destroy()
		return nil, fmt.Errorf("gpu: graphics queue cannot present")
	}
	c.device, c.queue, err = c.pd.CreateDevice(vk.DeviceConfig{
		GraphicsFamily: c.gfxFamily,
		Extensions:     []string{"VK_KHR_swapchain"},
	})
	if err != nil {
		c.destroy()
		return nil, err
	}

	c.format, c.colorSpace = c.chooseFormat()
	c.present = c.choosePresentMode()
	c.depthFormat = vk.FormatD32Sfloat

	c.renderPass, err = c.device.CreateColorDepthRenderPass(c.format, c.depthFormat)
	if err != nil {
		c.destroy()
		return nil, err
	}
	c.cmdPool, err = c.device.CreateCommandPool(c.gfxFamily)
	if err != nil {
		c.destroy()
		return nil, err
	}
	cmds, err := c.device.AllocateCommandBuffers(c.cmdPool, framesInFlight)
	if err != nil {
		c.destroy()
		return nil, err
	}
	for i := 0; i < framesInFlight; i++ {
		c.frames[i].cmd = cmds[i]
		if c.frames[i].imageAvailable, err = c.device.CreateSemaphore(); err != nil {
			c.destroy()
			return nil, err
		}
		if c.frames[i].inFlight, err = c.device.CreateFence(true); err != nil {
			c.destroy()
			return nil, err
		}
	}
	if c.sc, err = createSwapchain(c); err != nil {
		c.destroy()
		return nil, err
	}
	return c, nil
}

func (c *gpuContext) Device() vk.Device                 { return c.device }
func (c *gpuContext) PhysicalDevice() vk.PhysicalDevice { return c.pd }
func (c *gpuContext) Queue() vk.Queue                   { return c.queue }
func (c *gpuContext) CommandPool() vk.CommandPool       { return c.cmdPool }
func (c *gpuContext) RenderPass() vk.RenderPass         { return c.renderPass }
func (c *gpuContext) waitIdle()                         { _ = c.device.WaitIdle() }

// begin waits for the next frame slot, acquires a swapchain image, and starts
// recording the render pass. ok=false means the swapchain was recreated; skip.
func (c *gpuContext) begin() (frame, bool, error) {
	fd := &c.frames[c.frame]
	_ = c.device.WaitFence(fd.inFlight, math.MaxUint64)

	imgIndex, res := c.device.AcquireNextImage(c.sc.handle, fd.imageAvailable, math.MaxUint64)
	if res == vk.ErrorOutOfDateKHR {
		return frame{}, false, c.recreate()
	}
	if !res.Ok() && res != vk.SuboptimalKHR {
		return frame{}, false, fmt.Errorf("gpu: acquire: %s", res)
	}
	_ = c.device.ResetFence(fd.inFlight)

	cmd := fd.cmd
	_ = cmd.Reset()
	_ = cmd.Begin(0)
	area := vk.Rect2D{Extent: c.sc.extent}
	cmd.BeginRenderPass(c.renderPass, c.sc.framebuffers[imgIndex], area, []vk.ClearValue{
		vk.ClearColor(c.clearColor[0], c.clearColor[1], c.clearColor[2], c.clearColor[3]),
		vk.ClearDepthStencil(1.0, 0),
	})
	cmd.SetViewport(vk.Viewport{Width: float32(c.sc.extent.Width), Height: float32(c.sc.extent.Height), MaxDepth: 1})
	cmd.SetScissor(area)
	return frame{Cmd: cmd, Extent: c.sc.extent, Slot: c.frame, imageIndex: imgIndex}, true, nil
}

// end finishes the render pass, submits, and presents.
func (c *gpuContext) end(f frame) error {
	fd := &c.frames[c.frame]
	f.Cmd.EndRenderPass()
	if err := f.Cmd.End(); err != nil {
		return err
	}
	if err := c.queue.Submit(vk.SubmitConfig{
		Wait:      fd.imageAvailable,
		WaitStage: vk.StageColorAttachmentOutput,
		Command:   f.Cmd,
		Signal:    c.sc.renderFinished[f.imageIndex],
		Fence:     fd.inFlight,
	}); err != nil {
		return err
	}
	res := c.queue.Present(c.sc.handle, f.imageIndex, c.sc.renderFinished[f.imageIndex])
	if res == vk.ErrorOutOfDateKHR || res == vk.SuboptimalKHR {
		if err := c.recreate(); err != nil {
			return err
		}
	}
	c.frame = (c.frame + 1) % framesInFlight
	return nil
}

func (c *gpuContext) recreate() error {
	_ = c.device.WaitIdle()
	c.sc.destroy(c.device)
	sc, err := createSwapchain(c)
	if err != nil {
		return err
	}
	c.sc = sc
	return nil
}

func (c *gpuContext) chooseFormat() (vk.Format, uint32) {
	formats, _ := c.pd.SurfaceFormats(c.surface)
	for _, f := range formats {
		if f.Format == vk.FormatB8G8R8A8Unorm && f.ColorSpace == vk.ColorSpaceSRGBNonlinear {
			return f.Format, f.ColorSpace
		}
	}
	if len(formats) > 0 {
		return formats[0].Format, formats[0].ColorSpace
	}
	return vk.FormatB8G8R8A8Unorm, vk.ColorSpaceSRGBNonlinear
}

func (c *gpuContext) choosePresentMode() vk.PresentMode {
	modes, _ := c.pd.SurfacePresentModes(c.surface)
	for _, m := range modes {
		if m == vk.PresentModeMailbox {
			return m
		}
	}
	return vk.PresentModeFIFO
}

func (c *gpuContext) destroy() {
	if c.device != 0 {
		_ = c.device.WaitIdle()
	}
	if c.sc != nil {
		c.sc.destroy(c.device)
		c.sc = nil
	}
	for i := range c.frames {
		c.device.DestroySemaphore(c.frames[i].imageAvailable)
		c.device.DestroyFence(c.frames[i].inFlight)
	}
	c.device.DestroyCommandPool(c.cmdPool)
	c.device.DestroyRenderPass(c.renderPass)
	if c.device != 0 {
		c.device.Destroy()
	}
	if c.surface != 0 {
		c.instance.DestroySurface(c.surface)
	}
	if c.hasMsgr {
		c.messenger.Destroy()
	}
	if c.instance != 0 {
		c.instance.Destroy()
	}
}

// swapchain bundles the swapchain and its per-image resources.
type swapchain struct {
	handle         vk.SwapchainKHR
	extent         vk.Extent2D
	images         []vk.Image
	views          []vk.ImageView
	depth          vk.AllocImage
	depthView      vk.ImageView
	framebuffers   []vk.Framebuffer
	renderFinished []vk.Semaphore
}

func createSwapchain(c *gpuContext) (*swapchain, error) {
	caps, err := c.pd.SurfaceCapabilities(c.surface)
	if err != nil {
		return nil, err
	}
	extent := caps.CurrentExtent
	if extent.Width == 0xFFFFFFFF {
		pw, ph := c.win.SizeInPixels()
		extent = vk.Extent2D{
			Width:  clampU32(uint32(pw), caps.MinImageExtent.Width, caps.MaxImageExtent.Width),
			Height: clampU32(uint32(ph), caps.MinImageExtent.Height, caps.MaxImageExtent.Height),
		}
	}
	minCount := caps.MinImageCount + 1
	if caps.MaxImageCount > 0 && minCount > caps.MaxImageCount {
		minCount = caps.MaxImageCount
	}

	sc := &swapchain{extent: extent}
	sc.handle, err = c.device.CreateSwapchain(vk.SwapchainConfig{
		Surface:       c.surface,
		MinImageCount: minCount,
		Format:        c.format,
		ColorSpace:    c.colorSpace,
		Extent:        extent,
		PresentMode:   c.present,
		PreTransform:  caps.CurrentTransform,
	})
	if err != nil {
		return nil, err
	}
	sc.images, err = c.device.SwapchainImages(sc.handle)
	if err != nil {
		sc.destroy(c.device)
		return nil, err
	}
	for _, img := range sc.images {
		view, err := c.device.CreateImageView(img, c.format, vk.AspectColor)
		if err != nil {
			sc.destroy(c.device)
			return nil, err
		}
		sc.views = append(sc.views, view)
	}
	sc.depth, err = c.device.CreateImage2D(c.pd, c.depthFormat, extent, vk.ImageUsageDepthStencilAttachment)
	if err != nil {
		sc.destroy(c.device)
		return nil, err
	}
	sc.depthView, err = c.device.CreateImageView(sc.depth.Image, c.depthFormat, vk.AspectDepth)
	if err != nil {
		sc.destroy(c.device)
		return nil, err
	}
	for _, view := range sc.views {
		fb, err := c.device.CreateFramebuffer(c.renderPass, []vk.ImageView{view, sc.depthView}, extent)
		if err != nil {
			sc.destroy(c.device)
			return nil, err
		}
		sc.framebuffers = append(sc.framebuffers, fb)
		sem, err := c.device.CreateSemaphore()
		if err != nil {
			sc.destroy(c.device)
			return nil, err
		}
		sc.renderFinished = append(sc.renderFinished, sem)
	}
	return sc, nil
}

func (sc *swapchain) destroy(device vk.Device) {
	for _, sem := range sc.renderFinished {
		device.DestroySemaphore(sem)
	}
	for _, fb := range sc.framebuffers {
		device.DestroyFramebuffer(fb)
	}
	device.DestroyImageView(sc.depthView)
	device.DestroyImage(sc.depth)
	for _, v := range sc.views {
		device.DestroyImageView(v)
	}
	device.DestroySwapchain(sc.handle)
	*sc = swapchain{}
}

func clampU32(v, lo, hi uint32) uint32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
