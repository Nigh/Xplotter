package main

import (
	"fmt"
	"image"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	hslHighlight = iota
	hslMask
	hslOriginal
)

// Sample the regular composite or just the primary line drawing, even
// before a range has been assigned or any paths have been generated.
type hslSource struct {
	frame        artworkLayer
	layers       inkLayers
	svg          *svgArtwork
	box, visible ui.Rect // Last painted geometry, in window coordinates.
	preview      hslPreview
}

func (a *appState) originalHSLSource() *hslSource {
	if !a.selectingHSL() {
		return nil
	}
	a.layerRevision.Get()
	if a.updatingLayers || a.image.Get() == nil {
		return nil
	}
	// Tone sliders and generated borders do not change original colors.
	// Subscribe only to the active raster's placement and rotation.
	active := a.placedLayer(preprocessOptions{RotateSteps: a.rotateSteps.Get()})
	layers := a.layers
	if len(layers) == 0 {
		layers = []artworkLayer{active}
	}
	selected := a.selected.Get()
	l := layers[selected]
	active.id, active.hidden, active.lineArt = l.id, l.hidden, l.lineArt
	if active.lineArt {
		if active.hidden {
			return nil
		}
		src := &hslSource{frame: active, svg: svgArtworkFromImage(active.src)}
		if src.svg == nil {
			src.frame.pre.Invert = a.invert.Get()
			src.layers = sceneFor([]artworkLayer{active}).inkLayers()
		}
		return src
	}
	rasters := make([]artworkLayer, 0, len(layers))
	for i, l := range layers {
		if l.hidden || l.lineArt {
			continue
		}
		if i == selected {
			l = active
		}
		if svgArtworkFromImage(l.src) == nil {
			rasters = append(rasters, l)
		}
	}
	scene := sceneFor(rasters)
	if scene == nil {
		return nil
	}
	return &hslSource{frame: scene.frame, layers: scene.inkLayers()}
}

func (src *hslSource) pixel(u, v float64) hslSwatch {
	rgb, _, x, _ := src.layers.at(u, v)
	// Faint strokes retained by hysteresis are selectable too. Ignore
	// uniform paper even when a scan is slightly off-white.
	valid := x >= 0
	if valid && src.frame.lineArt && !lineForeground(rgb, src.frame.pre.Invert) {
		d := lineContrast(rgb, src.frame.pre.Invert)
		valid = false
		if d >= 2 {
			l := src.layers[0]
			w, h := rotatedDimensions(l.bounds.Dx(), l.bounds.Dy(), l.rotation)
			du, dv := 1/float64(w), 1/float64(h)
			lighter := func(x, y float64) bool {
				if x < 0 || x >= 1 || y < 0 || y >= 1 {
					return false
				}
				c, _, ax, _ := src.layers.at(x, y)
				return ax < 0 || lineContrast(c, src.frame.pre.Invert) < d
			}
			for _, dir := range [...]point{{du, 0}, {0, dv}, {du, dv}, {du, -dv}} {
				if lighter(u-dir.x, v-dir.y) && lighter(u+dir.x, v+dir.y) {
					valid = true
					break
				}
			}
		}
	}
	return hslSwatch{rgb, valid}
}

func previewHSLColor(rgb tracePixel, mode int, match bool) tracePixel {
	if mode == hslMask {
		if match {
			return tracePixel{255, 255, 255}
		}
		return tracePixel{}
	}
	if mode == hslHighlight && !match {
		gray := uint8((3*int(rgb.r) + 6*int(rgb.g) + int(rgb.b)) / 25)
		return tracePixel{gray + 34, gray + 42, gray + 54}
	}
	return rgb
}

type hslPixel struct {
	h    uint16 // 360 means no visible raster pixel.
	s, l uint8
	rgb  tracePixel
}

// Cache only the visible crop at preview resolution. Moving a range edge
// reuses both the converted pixels and the bitmap, never tracing the image.
type hslPreview struct {
	crop        ui.Rect
	pixels      []hslPixel
	front, back *image.RGBA
	bitmap      *ui.Bitmap
	bounds      hslRange
	mode        int
}

func (src *hslSource) raster(box, dst ui.Rect, b hslRange, mode int) *ui.Bitmap {
	v := &src.preview
	crop := ui.Rect{X: (dst.X - box.X) / box.W, Y: (dst.Y - box.Y) / box.H, W: dst.W / box.W, H: dst.H / box.H}
	scale := min(1.5, 800/float64(max(dst.W, dst.H)))
	w := max(1, int(math.Ceil(float64(dst.W)*scale)))
	h := max(1, int(math.Ceil(float64(dst.H)*scale)))
	if v.front == nil || v.front.Rect.Dx() != w || v.front.Rect.Dy() != h {
		r := image.Rect(0, 0, w, h)
		v.front, v.back = image.NewRGBA(r), image.NewRGBA(r)
		v.pixels = make([]hslPixel, w*h)
		v.crop = ui.Rect{}
	}
	if v.crop != crop {
		dx, dy := float64(crop.W)/float64(w), float64(crop.H)/float64(h)
		for y := range h {
			row := float64(crop.Y) + (float64(y)+.5)*dy
			for x := range w {
				c := src.pixel(float64(crop.X)+(float64(x)+.5)*dx, row)
				pix := &v.pixels[y*w+x]
				if !c.valid {
					pix.h = 360
					continue
				}
				hue, sat, light := c.rgb.hsl()
				*pix = hslPixel{uint16(hue), uint8(sat), uint8(light), c.rgb}
			}
		}
		v.crop = crop
	} else if v.bounds == b && v.mode == mode {
		return v.bitmap
	}
	for i, pix := range v.pixels {
		p := v.back.Pix[4*i : 4*i+4]
		if pix.h == 360 {
			clear(p)
			if mode == hslMask {
				p[3] = 255
			}
			continue
		}
		rgb := pix.rgb
		if mode != hslOriginal {
			rgb = previewHSLColor(rgb, mode, b.contains(int(pix.h), int(pix.s), int(pix.l)))
		}
		p[0], p[1], p[2], p[3] = rgb.r, rgb.g, rgb.b, 255
	}
	v.bounds, v.mode = b, mode
	// Bitmap.Update takes ownership of the RGBA pixels until the next update.
	v.front, v.back = v.back, v.front
	if v.bitmap == nil {
		v.bitmap = ui.NewBitmap(v.front).Pixelated()
	} else {
		v.bitmap.Update(v.front)
	}
	return v.bitmap
}

func (a *appState) drawHSLPreview(p *ui.Painter, bed previewBedLayout, offset point, viewport ui.Rect) {
	d := a.hslEdit.Peek()
	src := a.hslSource.Peek()
	if src == nil {
		label := p.ShapeText("请选中可见位图或 SVG 线稿", s.FontSize(14), 0)
		center := viewport.Center()
		p.Text(label, center.X-label.Width/2, center.Y-10, s.Hex("#465a67"))
		return
	}
	box := src.frame.box(bed, offset)
	dst := box.Intersect(viewport)
	src.box, src.visible = box, dst
	if dst.Empty() {
		return
	}
	b, problem := d.readBounds()
	mode := d.mode.Peek()
	if problem != "" || a.inks.Peek().collision(d.index, b, d.hex.Peek()) >= 0 {
		mode = hslOriginal
	}
	if mode == hslMask {
		// A white mask must not blend into the unprinted paper.
		p.Fill(viewport, s.Hex("#596572"), 0)
	}
	if art := src.svg; art != nil {
		p.Clip(dst, 0, func() {
			if mode == hslMask {
				p.Fill(dst, s.RGB(0, 0, 0), 0)
			}
			var points [][2]float32
			for i, path := range art.Paths {
				rgb, ok := art.stroke(i)
				if !ok || len(path) < 2 {
					continue
				}
				rgb = previewHSLColor(rgb, mode, b.contains(rgb.hsl()))
				points = points[:0]
				for _, q := range path {
					u, v := rotateInkPoint(q.x/art.Width, q.y/art.Height, src.frame.pre.RotateSteps)
					points = append(points, [2]float32{box.X + float32(u)*box.W, box.Y + float32(v)*box.H})
				}
				p.StrokePolyline(points, 2, s.RGB(rgb.r, rgb.g, rgb.b))
			}
		})
		return
	}
	p.Image(src.raster(box, dst, b, mode), dst, ui.FillBox)
}

func hslPreviewTools(a *appState, d *hslEditor) {
	ui.Show(func() bool { src := a.hslSource.Get(); return src != nil && src.frame.lineArt }, func() {
		ui.Text("取色：主选线稿 · 范围全局生效").Style(hintStyle)
	})
	ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
		ui.Segmented(d.mode, "选区高亮", "黑白蒙版", "原图").FillEqually().Label("取色预览").Style(s.Width(0), s.Grow(1))
		ui.Button("撤销取色").Style(s.Padding(6, 8)).Disabled(func() bool { return d.picker.count.Get() == 0 }).OnClick(d.undoPick).Tooltip("撤销上一次点击或整段拖动")
	})
	ui.Row().Style(s.Height(20), s.NoShrink(true), s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Show(func() bool { return d.picker.hover.Get().valid }, func() {
			ui.Box().Style(s.Width(16), s.Height(16), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(func() s.Color {
				c := d.picker.hover.Get().rgb
				return s.RGB(c.r, c.g, c.b)
			}))
		})
		ui.Text(func() string {
			if a.hslSource.Get() == nil {
				return "请选中可见位图或 SVG 线稿"
			}
			if c := d.picker.hover.Get(); c.valid {
				h, sat, l := c.rgb.hsl()
				return fmt.Sprintf("#%02X%02X%02X   H %d°   S %d%%   L %d%%", c.rgb.r, c.rgb.g, c.rgb.b, h, sat, l)
			}
			if d.picker.count.Get() > 0 {
				return "继续取色可扩大范围 · 重置后重新取色"
			}
			return "点击或拖动取色，首次取色替换当前范围"
		}).Style(checkboxLabelStyle, s.MinWidth(0), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
		ui.Text(func() string { return fmt.Sprintf("已取 %d 次", d.picker.count.Get()) }).Style(hintStyle, s.NoShrink(true))
	})
	ui.Watch(d.mode.Get, func(_, _ int) {
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
}
