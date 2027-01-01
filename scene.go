package main

import (
	"context"
	"fmt"
	"image"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
)

type artworkLayer struct {
	id         uint64
	src        image.Image
	name       string
	pre        preprocessOptions
	x, y, w, h float64
	hidden     bool
	lineArt    bool
	border     imageBorder
}

type imageBorder struct {
	enabled, linked          bool
	left, top, right, bottom float64
}

func (l artworkLayer) outer() artworkLayer {
	if b := l.border; b.enabled {
		l.x -= b.left
		l.y -= b.bottom
		l.w += b.left + b.right
		l.h += b.top + b.bottom
	}
	return l
}

// Imported layers count up from one. Give their generated frames distinct
// identities counting down, including while editing them as separate shapes.
func (l artworkLayer) borderLayer() artworkLayer {
	r := l.outer()
	return artworkLayer{id: ^l.id, src: rectangleImage, x: r.x, y: r.y, w: r.w, h: r.h}
}

type sceneState struct {
	nextLayerID                 uint64
	layers                      []artworkLayer // Import order, back to front. Active layer uses live editor values.
	traceSource                 traceInput
	outputReady                 bool
	editGeometry, finalGeometry plotPreview
	underlayFrame               artworkLayer
	selected                    *ui.Signal[int]
	selection                   map[int]bool
	layerRevision               *ui.Signal[int]
	updatingLayers              bool
	border                      *ui.Signal[imageBorder]
	rectWidth, rectHeight       *ui.Signal[float64]
}

func isRectangle(src image.Image) bool {
	v, ok := src.(*svgPreviewImage)
	return ok && v.rectangle
}

func (a *appState) addRectangle() {
	if a.scanning.Peek() {
		return
	}
	a.finishImport(a.importVersion, "矩形", rectangleImage, nil)
}

var rectangleImage = newRectangleImage()

func newRectangleImage() image.Image {
	src := newSVGPreviewImage(svgArtwork{Width: 1, Height: 1, Paths: [][]point{{{0, 0}, {1, 0}, {1, 1}, {0, 1}, {0, 0}}}}).(*svgPreviewImage)
	src.rectangle = true
	return src
}

func (a *appState) currentPreprocess() preprocessOptions {
	return preprocessOptions{
		RotateSteps: a.rotateSteps.Get(), Brightness: a.brightness.Get(),
		Contrast: a.contrast.Get(), Gamma: a.gamma.Get(),
		Denoise: a.denoise.Get(), Sharpen: a.sharpen.Get(),
		Invert: a.invert.Get(), ProtectBW: a.protectBW.Get(),
	}
}

func (a *appState) placedLayer(pre preprocessOptions) artworkLayer {
	src := a.image.Get()
	w, h := imageRatios(rotatedDimensions(src.Bounds().Dx(), src.Bounds().Dy(), pre.RotateSteps))
	scale := a.imageScale.Get()
	w, h = w*scale, h*scale
	if isRectangle(src) {
		w, h = a.rectWidth.Get(), a.rectHeight.Get()
	}
	return artworkLayer{src: src, pre: pre, x: a.imageX.Get(), y: a.imageY.Get(), w: w, h: h}
}

func (a *appState) activeLayer() artworkLayer {
	l := a.placedLayer(a.currentPreprocess())
	l.name = a.imageName.Get()
	if len(a.layers) > 0 {
		saved := a.layers[a.selected.Get()]
		l.id, l.hidden, l.lineArt = saved.id, saved.hidden, saved.lineArt
		l.border = a.border.Get()
	}
	return l
}

func (a *appState) saveLayer() {
	if len(a.layers) > 0 {
		a.layers[a.selected.Peek()] = a.activeLayer()
	}
}
func (a *appState) selectLayer(i int) {
	if a.layersLocked() {
		return
	}
	a.saveLayer()
	a.selection = map[int]bool{i: true}
	a.activateLayer(i)
}
func (a *appState) activateLayer(i int) {
	a.finishImageDrag(false)
	a.updatingLayers = true
	a.selected.Set(i)
	l := a.layers[i]
	a.border.Set(l.border)
	a.image.Set(l.src)
	a.imageName.Set(l.name)
	a.imageX.Set(l.x)
	a.imageY.Set(l.y)
	a.imageScale.Set(max(l.w, l.h))
	a.rectWidth.Set(l.w)
	a.rectHeight.Set(l.h)
	a.rotateSteps.Set(l.pre.RotateSteps)
	a.brightness.Set(l.pre.Brightness)
	a.contrast.Set(l.pre.Contrast)
	a.gamma.Set(l.pre.Gamma)
	a.denoise.Set(l.pre.Denoise)
	a.sharpen.Set(l.pre.Sharpen)
	a.invert.Set(l.pre.Invert)
	a.protectBW.Set(l.pre.ProtectBW)
	a.imageInfo.Set(fmt.Sprintf("画布对象 %d / %d", i+1, len(a.layers)))
	a.layersChanged()
}
func (a *appState) deleteLayer() {
	if a.layersLocked() {
		return
	}
	a.finishImageDrag(false)
	a.saveLayer()
	primary, nearest, distance := a.selected.Peek(), 0, len(a.layers)
	n := 0
	for i, l := range a.layers {
		if a.selection[i] {
			continue
		}
		if d := max(i-primary, primary-i); d <= distance {
			distance, nearest = d, n
		}
		a.layers[n] = l
		n++
	}
	a.updatingLayers = true
	a.layers = slices.Delete(a.layers, n, len(a.layers))
	a.pruneInks()
	a.pruneThumbnails()
	clear(a.selection)
	if n > 0 {
		a.selection[nearest] = true
		a.activateLayer(nearest)
		return
	}
	a.selected.Set(0)
	a.image.Set(nil)
	a.imageName.Set("未导入图片")
	a.imageInfo.Set("")
	a.correction.Set(imageCorrection{})
	a.resetPreprocess()
	a.rotateSteps.Set(0)
	a.layersChanged()
}
func (a *appState) hasLineArt() bool {
	a.layerRevision.Get()
	return slices.ContainsFunc(a.layers, func(l artworkLayer) bool { return !l.hidden && l.lineArt })
}

func (a *appState) primaryLineArt() bool {
	a.layerRevision.Get()
	return len(a.layers) > 0 && a.layers[a.selected.Get()].lineArt
}

func (a *appState) onlyLineArt() bool {
	if !a.hasLineArt() {
		return false
	}
	for i, l := range a.layers {
		if i == a.selected.Get() {
			l.border = a.border.Get()
		}
		if !l.hidden && (!l.lineArt || l.border.enabled) {
			return false
		}
	}
	return true
}

func (a *appState) hasRegularRaster() bool {
	a.layerRevision.Get()
	if len(a.layers) == 0 {
		return a.hasRaster()
	}
	return slices.ContainsFunc(a.layers, func(l artworkLayer) bool {
		return !l.hidden && !l.lineArt && svgArtworkFromImage(l.src) == nil
	})
}

func (scene *canvasScene) isLineArt() bool {
	return scene != nil && len(scene.layers) == 1 && scene.layers[0].lineArt
}

func (a *appState) hasRaster() bool {
	src := a.image.Get()
	a.layerRevision.Get()
	if len(a.layers) == 0 {
		return svgArtworkFromImage(src) == nil
	}
	for _, l := range a.layers {
		if !l.hidden && svgArtworkFromImage(l.src) == nil {
			return true
		}
	}
	return false
}

func (l artworkLayer) box(b previewBedLayout, offset point) ui.Rect {
	return ui.Rect{X: b.x + float32(l.x+offset.x)*b.scale, Y: b.y + (b.size-float32(l.y+l.h+offset.y))*b.scale, W: float32(l.w) * b.scale, H: float32(l.h) * b.scale}
}
func (a *appState) pickLayer(p ui.Point, b previewBedLayout, offset point) bool {
	a.saveLayer()
	for i := len(a.layers) - 1; i >= 0; i-- {
		if a.layers[i].hidden {
			continue
		}
		box := a.layers[i].outer().box(b, offset)
		if insideLayer(p, box) {
			if !a.selection[i] {
				a.selection = map[int]bool{i: true}
			}
			if i != a.selected.Peek() {
				a.activateLayer(i)
			}
			return true
		}
	}
	return len(a.layers) == 0 && insideLayer(p, a.activeLayer().box(b, offset))
}

type canvasScene struct {
	layers []artworkLayer
	frame  artworkLayer
}

func (a *appState) snapshotScene() *canvasScene {
	a.layerRevision.Get()
	if len(a.layers) == 0 || len(a.layers) == 1 && !isRectangle(a.image.Get()) && !a.border.Get().enabled {
		return nil
	}
	active := a.selected.Get()
	layers := make([]artworkLayer, 0, len(a.layers))
	for i, l := range a.layers {
		if i == active {
			l = a.activeLayer()
		}
		if l.hidden {
			continue
		}
		layers = append(layers, l)
		if l.border.enabled {
			layers = append(layers, l.borderLayer())
		}
	}
	return sceneFor(layers)
}

func sceneFor(layers []artworkLayer) *canvasScene {
	if len(layers) == 0 {
		return nil
	}
	first := layers[0]
	f := artworkLayer{x: first.x, y: first.y, w: first.w, h: first.h}
	for _, l := range layers[1:] {
		right, top := max(f.x+f.w, l.x+l.w), max(f.y+f.h, l.y+l.h)
		f.x, f.y = min(f.x, l.x), min(f.y, l.y)
		f.w, f.h = right-f.x, top-f.y
	}
	return &canvasScene{layers, f}
}

func (scene *canvasScene) mapCorrection(fix imageCorrection) imageCorrection {
	f := scene.frame
	for _, l := range scene.layers {
		if l.src != fix.src || l.pre.RotateSteps != fix.rotation {
			continue
		}
		x := func(v float64) float64 { return (l.x - f.x + v*l.w) / f.w }
		y := func(v float64) float64 { return (f.y + f.h - l.y - l.h + v*l.h) / f.h }
		fix.box = rect{x(fix.box.minX), y(fix.box.minY), x(fix.box.maxX), y(fix.box.maxY)}
		return fix
	}
	return imageCorrection{}
}

// Raster layers share one physical pixel grid. SVG and rectangles stay exact contours.
func (scene *canvasScene) compose(ctx context.Context, opt traceOptions, tolerance float64, limit int) (image.Image, [][]point, error) {
	return scene.composeLayers(ctx, opt, tolerance, limit, nil)
}

// Track spans by vector-layer order, not IDs: a trace can be reused for a
// different import, and a full-size bitmap may bypass composition altogether.
func (scene *canvasScene) composeLayers(ctx context.Context, opt traceOptions, tolerance float64, limit int, spans *[]vectorSpan) (image.Image, [][]point, error) {
	f := scene.frame
	var scale float64
	if opt.OriginalResolution {
		// Use the densest source grid so placement never shrinks a bitmap.
		// Vector guides can extend the frame but have no raster density.
		for _, l := range scene.layers {
			if svgArtworkFromImage(l.src) != nil {
				continue
			}
			b := l.src.Bounds()
			w, h := rotatedDimensions(b.Dx(), b.Dy(), l.pre.RotateSteps)
			scale = max(scale, float64(w)/l.w, float64(h)/l.h)
		}
		w, h := math.Max(1, math.Round(f.w*scale)), math.Max(1, math.Round(f.h*scale))
		if !finiteTrace(w) || !finiteTrace(h) || w > traceMaxPixels/h {
			return nil, nil, fmt.Errorf("原分辨率合成超过 %d 万像素，请调整图层尺寸或关闭「按原分辨率处理」", traceMaxPixels/10000)
		}
	} else {
		size := image.Rect(0, 0, max(1, int(math.Round(4096*f.w/max(f.w, f.h)))), max(1, int(math.Round(4096*f.h/max(f.w, f.h)))))
		side := min(limit, traceSide(size, opt))
		scale = float64(side) / max(f.w, f.h)
	}
	px := func(v float64) int { return int(math.Round(v * scale)) }
	var canvas *image.RGBA
	var vectors [][]point
	for _, l := range scene.layers {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if art := svgArtworkFromImage(l.src); art != nil {
			local := opt
			local.WidthMM, local.HeightMM, local.Preprocess = l.w, l.h, l.pre
			var span *vectorSpan
			if spans != nil {
				*spans = append(*spans, vectorSpan{passes: max(1, local.ContourPasses)})
				span = &(*spans)[len(*spans)-1]
			}
			paths, err := traceSVGLayer(ctx, *art, local, tolerance, span)
			if err != nil {
				return nil, nil, err
			}
			for _, line := range paths {
				for i := range line {
					line[i].x += l.x - f.x
					line[i].y += l.y - f.y
				}
			}
			vectors = append(vectors, paths...)
			if span != nil {
				span.end = len(vectors)
			}
			continue
		}
		if canvas == nil {
			canvas = image.NewRGBA(image.Rect(0, 0, max(1, px(f.w)), max(1, px(f.h))))
			draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
		}
		x, y := px(l.x-f.x), px(f.y+f.h-l.y-l.h)
		dst := image.Rect(x, y, max(x+1, px(l.x+l.w-f.x)), max(y+1, px(f.y+f.h-l.y)))
		w, h := rotatedDimensions(dst.Dx(), dst.Dy(), l.pre.RotateSteps)
		if err := validatePreprocessOptions(l.pre); err != nil {
			return nil, nil, err
		}
		var scaled *image.NRGBA
		var err error
		if b := l.src.Bounds(); b.Dx() > w || b.Dy() > h {
			scaled, err = reduceRaster(ctx, l.src, w, h, opt.Mode != modeRealisticSketch, l.pre.Invert, true)
			if err != nil {
				return nil, nil, err
			}
		} else {
			scaled = image.NewNRGBA(image.Rect(0, 0, w, h))
			if b.Dx() == w && b.Dy() == h {
				draw.Draw(scaled, scaled.Bounds(), l.src, b.Min, draw.Src)
			} else {
				draw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), l.src, b, draw.Src, nil)
			}
		}
		rotated, err := rotateImage90(ctx, scaled, l.pre.RotateSteps)
		if err != nil {
			return nil, nil, err
		}
		src := rotated.(*image.NRGBA)
		if err := processLayer(ctx, src, l.pre); err != nil {
			return nil, nil, err
		}
		draw.Draw(canvas, dst, src, image.Point{}, draw.Over)
	}
	if canvas == nil {
		return nil, vectors, nil
	}
	return canvas, vectors, nil
}

// The scaled buffer belongs to this layer. Map straight RGB without touching
// alpha, allocating a padded raster only for filters that need neighboring pixels.
func processLayer(ctx context.Context, src *image.NRGBA, pre preprocessOptions) error {
	if pre.Denoise == 0 && pre.Sharpen == 0 {
		lut := buildToneLUT(pre)
		for y := range src.Rect.Dy() {
			if err := ctx.Err(); err != nil {
				return err
			}
			row := src.Pix[y*src.Stride : y*src.Stride+4*src.Rect.Dx()]
			for i := 0; i < len(row); i += 4 {
				c := tracePixel{row[i], row[i+1], row[i+2]}
				out := tracePixel{lut[c.r], lut[c.g], lut[c.b]}
				if pre.ProtectBW {
					out = protectTone(c, out, pre.Invert)
				}
				row[i], row[i+1], row[i+2] = out.r, out.g, out.b
			}
		}
		return nil
	}
	r, err := toneRaster(ctx, src.Bounds(), pre, func(x, y int) tracePixel {
		c := src.NRGBAAt(x, y)
		return tracePixel{c.R, c.G, c.B}
	})
	if err != nil {
		return err
	}
	for y := range src.Rect.Dy() {
		if err := ctx.Err(); err != nil {
			return err
		}
		row := src.Pix[y*src.Stride:]
		for x, c := range r.pix[(y+1)*r.w+1 : (y+2)*r.w-1] {
			row[4*x], row[4*x+1], row[4*x+2] = c.r, c.g, c.b
		}
	}
	return nil
}
