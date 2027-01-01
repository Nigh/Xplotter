package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"path/filepath"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
)

type previewFlow struct {
	hslEdit          *ui.Signal[*hslEditor]
	hslSource        *ui.Memo[*hslSource]
	preprocessPinned *ui.Signal[bool]
	lastColorParts   []plotComponent
	thumbnails       map[image.Image]*previewThumbnail
	showLengths      *ui.Signal[bool]
	showSurface      *ui.Signal[bool]
	surface          *ui.Memo[surfacePreview]
	lengths          *ui.Memo[*lengthGroups]
	importVersion    uint64
	playing          *ui.Signal[bool]
	playEnd          *ui.Signal[int] // Exclusive output path index; zero shows the entire job.
}

func (a *appState) initPreviewFlow() {
	ui.Watch(a.onlyLineArt, func(only, _ bool) {
		if only && (a.inkTool.Peek() == "指定单轮廓" || a.inkTool.Peek() == "清除单轮廓") {
			a.inkTool.Set(inkTools[0])
		}
	})
	a.hslEdit = ui.NewSignal[*hslEditor](nil)
	a.hslSource = ui.NewMemo(a.originalHSLSource)
	ui.Watch(a.hslSource.Get, func(src, prev *hslSource) {
		if d := a.hslEdit.Peek(); d != nil && prev != nil {
			if d.picker.down && d.picker.picked {
				d.undoPick()
				d.mode.Set(d.picker.startMode)
			}
			d.forgetSamples()
			d.picker.hover.Set(hslSwatch{})
		}
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
	// A range draft belongs to this palette and editor. Contour edits alone
	// don't change the palette, so they don't discard a draft.
	ui.Watch(func() *hslPalette { return a.inks.Get().palette }, func(_, _ *hslPalette) { a.hslEdit.Set(nil) })
	ui.Watch(func() bool {
		return a.editorTab.Get() == 0 && a.openInks.Get()
	}, func(visible, _ bool) {
		if !visible {
			a.hslEdit.Set(nil)
		}
	})
	a.preprocessPinned = ui.NewSignal(false)
	ui.WatchFunc(a.canPreviewColor, func(available, _ bool) {
		if !available && !a.updatingLayers {
			a.preprocessPinned.Set(false)
			a.preprocessHeld.Set(false)
		}
	}, nil)
	a.showLengths = ui.NewSignal(false)
	a.showSurface = ui.NewSignal(false)
	a.surface = ui.NewMemo(func() surfacePreview {
		if !a.showSurface.Get() || a.finalPreview.Get() || a.testingSquare() || a.selectingHSL() || !a.levelActive() {
			return surfacePreview{}
		}
		return makeSurfacePreview(a.level.Get())
	})
	ui.Watch(a.surface.Get, func(_, _ surfacePreview) {
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
	a.playing = ui.NewSignal(false)
	a.playEnd = ui.NewSignal(0)
	a.lengths = ui.NewMemo(func() *lengthGroups {
		if !a.showLengths.Get() || a.finalPreview.Get() || a.testingSquare() || a.previewBusy.Get() || a.colorPreviewActive() {
			return nil
		}
		return groupLengths(a.displayPreview(), a.playEnd.Get(), a.showContours.Get(), a.showHatches.Get(), a.arcFitting.Get())
	})
}

func (a *appState) canPreviewColor() bool {
	if a.layerRevision != nil {
		a.layerRevision.Get()
	}
	if a.image == nil || a.scanning != nil && a.scanning.Get() {
		return false
	}
	src := a.image.Get()
	return src != nil && svgArtworkFromImage(src) == nil && (len(a.layers) == 0 || !a.layers[a.selected.Get()].hidden)
}

func (a *appState) selectingHSL() bool {
	return a.hslEdit != nil && a.hslEdit.Get() != nil
}

func (a *appState) colorPreviewActive() bool {
	return a.selectingHSL() || a.canPreviewColor() && (a.preprocessHeld != nil && a.preprocessHeld.Get() || a.preprocessPinned != nil && a.preprocessPinned.Get())
}

func (a *appState) clearColorFrames() {
	a.lastColorParts = nil
	a.underlayFrame = artworkLayer{}
	a.underlayBitmap.Set(nil)
}

// A stale tone is useful during a drag; a stale placement or stack is not.
func sameColorLayout(x, y traceInput) bool {
	if x.image == nil || x.image != y.image || x.lineArt != y.lineArt || x.lineArt && x.layerID != y.layerID {
		return false
	}
	if x.scene == nil || y.scene == nil {
		return x.scene == y.scene && x.options.Preprocess.RotateSteps == y.options.Preprocess.RotateSteps && x.options.WidthMM == y.options.WidthMM && x.options.HeightMM == y.options.HeightMM
	}
	return slices.EqualFunc(x.scene.layers, y.scene.layers, func(l, r artworkLayer) bool {
		return l.lineArt == r.lineArt && l.src == r.src && l.pre.RotateSteps == r.pre.RotateSteps && l.x == r.x && l.y == r.y && l.w == r.w && l.h == r.h
	})
}

func (a *appState) displayPreview() plotPreview {
	if a.changingPen != nil && a.changingPen.Get() && a.colorRun != nil {
		return a.colorRun.preview
	}
	if a.adjustingContact() {
		return a.editGeometry
	}
	return a.preview.Get()
}

type surfacePreview struct {
	bitmap *ui.Bitmap
	legend string
}

func makeSurfacePreview(m levelMap) surfacePreview {
	b, _ := plotBounds(defaultPlotConfig())
	first, last := point{b.minX, b.maxY}, point{b.maxX, b.minY}
	lo, hi := m.heightRange(b)
	base := m.contact(first) - m.height(first)
	const size = 512
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	legend := fmt.Sprintf("纸面接触 Z %.3f mm · 绘制区等高", base+lo)
	if hi > lo {
		legend = fmt.Sprintf("纸面接触 Z（含外推）· 蓝低 %.3f 至红高 %.3f mm · 等高距 %.4f mm", base+lo, base+hi, (hi-lo)/8)
	}
	var above [size]int
	for y := range size {
		left := -1
		for x := range size {
			band := 4
			if hi > lo {
				z := m.height(point{first.x + float64(x)*(last.x-first.x)/(size-1), first.y + float64(y)*(last.y-first.y)/(size-1)})
				band = min(7, max(0, int((z-lo)*8/(hi-lo))))
			}
			c := color.NRGBA{uint8(30 + 30*band), uint8(85 + 30*min(band, 7-band)), uint8(240 - 30*band), 130}
			if x > 0 && left != band || y > 0 && above[x] != band {
				c = color.NRGBA{24, 45, 65, 210}
			}
			img.SetNRGBA(x, y, c)
			left, above[x] = band, band
		}
	}
	return surfacePreview{ui.NewBitmap(img), legend}
}

type previewThumbnail struct {
	bitmap *ui.Bitmap
	ink    bool
}

func makeThumbnail(src image.Image) *previewThumbnail {
	if svgArtworkFromImage(src) != nil {
		return nil
	}
	b := src.Bounds()
	if side := max(b.Dx(), b.Dy()); side > 640 {
		scale := 640 / float64(side)
		dst := image.NewRGBA(image.Rect(0, 0, max(1, int(math.Round(float64(b.Dx())*scale))), max(1, int(math.Round(float64(b.Dy())*scale)))))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
		src, b = dst, dst.Bounds()
	}
	t := &previewThumbnail{bitmap: ui.NewBitmap(src)}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, blue, alpha := src.At(x, y).RGBA()
			if min(r, g, blue) < alpha {
				t.ink = true
				return t
			}
		}
	}
	return t
}

func (a *appState) thumbnail(src image.Image, prepared *previewThumbnail) *previewThumbnail {
	if t := a.thumbnails[src]; t != nil {
		return t
	}
	if prepared == nil {
		prepared = makeThumbnail(src)
	}
	if prepared != nil {
		if a.thumbnails == nil {
			a.thumbnails = make(map[image.Image]*previewThumbnail)
		}
		a.thumbnails[src] = prepared
	}
	return prepared
}

// Draw source artwork, never paths from an earlier revision. Rotation is a
// painter transform, so the same thumbnail serves all four orientations.
func (a *appState) drawOriginals(p *ui.Painter, bed previewBedLayout, offset point, layers []artworkLayer) bool {
	ink := false
	for _, l := range layers {
		if l.hidden {
			continue
		}
		box := l.box(bed, offset)
		steps := l.pre.RotateSteps & 3
		center := box.Center()
		if steps%2 != 0 {
			box.W, box.H = box.H, box.W
			box.X, box.Y = center.X-box.W/2, center.Y-box.H/2
		}
		paint := func() {
			if art := svgArtworkFromImage(l.src); art != nil {
				var points [][2]float32
				for i, path := range art.Paths {
					col := s.Hex("#173143")
					if l.lineArt {
						rgb, ok := art.stroke(i)
						if !ok {
							continue
						}
						col = s.RGB(rgb.r, rgb.g, rgb.b)
					}
					points = points[:0]
					for _, v := range path {
						points = append(points, [2]float32{box.X + float32(v.x/art.Width)*box.W, box.Y + float32(v.y/art.Height)*box.H})
					}
					if len(points) > 1 {
						p.StrokePolyline(points, 1.5, col)
						ink = true
					}
				}
			} else {
				t := a.thumbnail(l.src, nil)
				p.Image(t.bitmap, box, ui.FillBox)
				ink = ink || t.ink
			}
		}
		if steps == 0 {
			paint()
		} else {
			p.Transform(ui.Rotation(float32(90*steps)).Around(center.X, center.Y), paint)
		}
	}
	return ink
}

func (a *appState) drawCurrentOriginals(p *ui.Painter, bed previewBedLayout, offset point) bool {
	if len(a.layers) == 0 {
		x, y, scale := a.displayedImagePlacement()
		src := a.image.Peek()
		steps := a.rotateSteps.Peek()
		w, h := imageRatios(rotatedDimensions(src.Bounds().Dx(), src.Bounds().Dy(), steps))
		l := artworkLayer{src: src, x: x, y: y, w: w * scale, h: h * scale}
		l.pre.RotateSteps = steps
		return a.drawOriginals(p, bed, offset, []artworkLayer{l})
	}
	ink := false
	colorOnly := a.colorPreviewActive()
	for i := range a.layers {
		l := a.displayLayer(i)
		if l.hidden || colorOnly && !a.colorPreviewLayer(l) {
			continue
		}
		ink = a.drawOriginals(p, bed, offset, []artworkLayer{l}) || ink
		if l.border.enabled && !colorOnly {
			p.Border(l.outer().box(bed, offset), s.Hex("#173143"), 1.5, 0)
			ink = true
		}
	}
	return ink
}

func (a *appState) colorPreviewLayer(l artworkLayer) bool {
	if a.primaryLineArt() {
		return l.id == a.layers[a.selected.Peek()].id
	}
	return !l.lineArt && svgArtworkFromImage(l.src) == nil
}

// A held adjustment previews only its color source. Never compose a line
// drawing into another layer's white background.
func (in traceInput) colorUnderlay(ctx context.Context) (*ui.Bitmap, artworkLayer, error) {
	var regular []artworkLayer
	for _, l := range in.scene.layers {
		if in.lineArt && l.id == in.layerID {
			bmp, err := traceUnderlay(ctx, l.src, l.pre)
			return bmp, l, err
		}
		if !in.lineArt && !l.lineArt && svgArtworkFromImage(l.src) == nil {
			regular = append(regular, l)
		}
	}
	scene := sceneFor(regular)
	in.options.OriginalResolution = false // Only the live color thumbnail is capped.
	raster, _, err := scene.compose(ctx, in.options, 0, 640)
	if err != nil {
		return nil, artworkLayer{}, err
	}
	return ui.NewBitmap(raster), scene.frame, nil
}

func drawUnderlay(p *ui.Painter, bmp *ui.Bitmap, box ui.Rect, colorOnly bool) {
	p.Image(bmp, box, ui.FillBox)
	if !colorOnly {
		p.Fill(box, s.RGBA(255, 255, 255, 115.0/255), 0)
	}
}

func (a *appState) drawPreviewBitmaps(p *ui.Painter, bed previewBedLayout, offset point, box ui.Rect, classes, underlay, colorOnly bool) bool {
	if !classes && !underlay {
		return false
	}
	parts := a.outputParts
	if a.adjustingContact() {
		parts = a.editingParts
	}
	single := false
	if (colorOnly || parts == nil) && a.traceResult != nil {
		result := a.traceResult.Peek()
		parts = result.parts
		single = result.frame.w == 0
		if colorOnly && len(parts) == 0 {
			if bmp := a.underlayBitmap.Peek(); bmp != nil {
				if a.underlayFrame.w > 0 {
					box = a.underlayFrame.box(bed, offset)
				}
				drawUnderlay(p, bmp, box, true)
				return true
			}
			parts = a.lastColorParts
			single = a.traceSource.scene == nil
		}
	}
	drawn := false
	for _, part := range parts {
		if colorOnly && part.scene != nil && (part.scene.isLineArt() || a.primaryLineArt()) && !a.colorPreviewLayer(part.scene.layers[0]) {
			continue
		}
		dst := box
		if !single {
			dst = part.frame.box(bed, offset)
		}
		if classes && part.trace.classes != nil {
			p.Image(part.trace.classes, dst, ui.FillBox)
		} else if underlay && part.trace.underlay != nil {
			drawUnderlay(p, part.trace.underlay, dst, colorOnly)
		} else {
			continue
		}
		drawn = true
	}
	return drawn
}

func (a *appState) pruneThumbnails() {
	for src := range a.thumbnails {
		if !slices.ContainsFunc(a.layers, func(l artworkLayer) bool { return l.src == src }) {
			delete(a.thumbnails, src)
		}
	}
}

func (a *appState) finishImport(version uint64, path string, img image.Image, err error) {
	a.publishImport(version, path, img, nil, err, false)
}

func (a *appState) publishImport(version uint64, path string, img image.Image, thumbnail *previewThumbnail, err error, replace bool) {
	if version != a.importVersion || a.scanning.Peek() {
		return
	}
	if err != nil {
		a.editorError.Set(filepath.Base(path) + "：" + err.Error())
		a.editorStatus.Set("导入图片失败")
		return
	}
	a.finishImageDrag(false)
	a.updatingLayers = true
	a.sheetDone.Set(false)
	if replace {
		a.layers = nil
		a.selection = nil
		a.thumbnails = nil
		a.correction.Set(imageCorrection{})
		a.correctionTool.Set(correctionTools[0])
		a.placementXY.Set(point{plotHomeX, plotHomeY})
		a.inkTool.Set(inkTools[0])
		a.clearContours()
		if m := a.measured.Peek(); m != nil && len(m.pens) > 1 {
			a.measured.Set(nil)
		}
		a.finalPreview.Set(false)
		a.preprocessPinned.Set(false)
		a.showContours.Set(true)
		a.showHatches.Set(true)
	} else {
		a.saveLayer()
	}
	a.thumbnail(img, thumbnail)
	if a.image.Peek() != nil {
		a.rotateSteps.Set(0)
		a.resetPreprocess()
	}
	a.resetPreviewZoom()
	a.clipApproved.Set(false)
	a.clearColorFrames()
	bounds := img.Bounds()
	dw, dh := rotatedDimensions(bounds.Dx(), bounds.Dy(), a.rotateSteps.Peek())
	placement := fitImageToPaper(dw, dh, a.plotConfig())
	a.imageX.Set(placement.X)
	a.imageY.Set(placement.Y)
	a.imageScale.Set(placement.Scale)
	a.rectWidth.Set(placement.Scale)
	a.rectHeight.Set(placement.Scale)
	// Publish the slot before either signal can synchronously notify observers.
	a.nextLayerID++
	a.layers = append(a.layers, artworkLayer{id: a.nextLayerID, src: img})
	a.selection = map[int]bool{len(a.layers) - 1: true}
	a.border.Set(imageBorder{linked: !isRectangle(img)})
	a.selected.Set(len(a.layers) - 1)
	a.imageName.Set(filepath.Base(path))
	a.image.Set(img)
	a.saveLayer()
	a.layersChanged()
	if isRectangle(img) {
		a.imageInfo.Set("矩形 · 拖动右下角自由缩放")
	} else if svg := svgArtworkFromImage(img); svg != nil {
		a.imageInfo.Set(fmt.Sprintf("SVG 矢量图 · %d 条路径", len(svg.Paths)))
	}
	a.editorError.Set("")
}

// A trace publishes a fresh immutable path set. Feeds, path order and view
// navigation do not affect which portions are cut away.
func sameClipGeometry(a, b previewInput) bool {
	if len(a.result.parts) != 0 || len(b.result.parts) != 0 {
		if !slices.Equal(a.result.parts, b.result.parts) {
			return false
		}
	} else if len(a.result.Paths) == 0 || len(b.result.Paths) == 0 || &a.result.Paths[0] != &b.result.Paths[0] {
		return false
	}
	x, y := a.config, b.config
	ax, bx := x.placementOffset(), y.placementOffset()
	ab, _ := plotBounds(x)
	bb, _ := plotBounds(y)
	return ab == bb && x.ImageX+ax.x == y.ImageX+bx.x && x.ImageY+ax.y == y.ImageY+bx.y &&
		x.ImageScale == y.ImageScale && x.PenWidth == y.PenWidth && x.MinStrokeMM == y.MinStrokeMM && x.ArcTolerance == y.ArcTolerance
}

// Omit the initial approach and final return. A pen change visits the
// machine center, which never moves with the artwork.
func (v plotPreview) eachTravel(x, y, scale float64, visit func(point, point)) {
	for i := 1; i < len(v.Paths); i++ {
		prev, next := v.Paths[i-1], v.Paths[i]
		if len(prev) == 0 || len(next) == 0 {
			continue
		}
		from := transformPreviewPoint(prev[len(prev)-1], v.Config, x, y, scale)
		to := transformPreviewPoint(next[0], v.Config, x, y, scale)
		if v.penIndex(i-1) != v.penIndex(i) {
			home := point{plotHomeX, plotHomeY}
			visit(from, home)
			from = home
		}
		visit(from, to)
	}
}

func previewMotion(v plotPreview) (lifts int, travelMM float64) {
	v.eachTravel(0, 0, 0, func(a, b point) { travelMM += math.Hypot(b.x-a.x, b.y-a.y) })
	return len(v.Paths), travelMM
}

func (c plotConfig) inkColor(index int, fallback s.Color) s.Color {
	if c.inks == nil {
		return fallback
	}
	return s.Hex(c.inks.pen(index).Hex)
}

type inkView struct {
	band  *s.Color
	focus string
}

func (v *plotPreview) pathVisible(i int, contours, hatches bool) bool {
	if contours == hatches {
		return contours
	}
	contour := i < len(v.ContourPaths)
	if len(v.RegionIDs) != 0 {
		contour = v.RegionIDs[i] == 0
	}
	return contour == contours
}

func (v plotPreview) pressureBand(i int) int {
	level := 0
	if len(v.PathZ) > 0 {
		for level+1 < v.Config.Pressure.Count && v.PathZ[i] != v.Config.pressureZ(level) {
			level++
		}
	}
	return level
}

// Component previews are in local path order, not necessarily grouped by pen.
func drawInkPaths(p *ui.Painter, v plotPreview, bed previewBedLayout, x, y, scale float64, contours, hatches, fit bool, width float32, view inkView) {
	cfg := v.Config
	n := 1
	if len(v.PenIndices) != 0 {
		n = len(cfg.inks.colors)
	}
	batches := make([][4][][2]float32, n)
	for i := range v.Paths {
		if !v.pathVisible(i, contours, hatches) {
			continue
		}
		level := v.pressureBand(i)
		var arcs [][]fittedArc
		if fit && i < len(v.ArcPaths) {
			arcs = v.ArcPaths[i : i+1]
		}
		batch := &batches[v.penIndex(i)][level]
		*batch = appendPreviewPaths(*batch, v.Paths[i:i+1], arcs, cfg, x, y, scale, bed)
	}
	// Draw the mounted pen last so a later color cannot cover its outline.
	focus := -1
	if view.focus != "" && cfg.inks != nil {
		focus = cfg.inks.index(view.focus)
	}
	for i := range batches {
		index := i
		if focus >= 0 {
			index = passSlot(focus, len(batches)-1-i)
		}
		for level, points := range batches[index] {
			if len(points) == 0 {
				continue
			}
			w := cfg.strokeWidth(index, level, width, bed.scale)
			ink := cfg.inkColor(index, s.Hex("#173143"))
			if view.band != nil {
				ink = *view.band
			} else if focus >= 0 && index != focus {
				ink = s.Hex("#d6dce1")
			}
			p.StrokePolyline(points, w, ink)
		}
	}
}

func (a *appState) resetPlayback() {
	a.playing.Set(false)
	a.playEnd.Set(0)
}

// Advance one contiguous run, not all strokes with the same ID. A later
// visit to a region must play where the printer actually returns to it.
func (a *appState) advancePlayback() {
	if a.preview.Peek().orderDirty && a.prepareShapeOutput(a.advancePlayback) {
		return
	}
	v := a.preview.Peek()
	ids := v.RegionIDs
	i := a.playEnd.Peek()
	if i == len(ids) {
		i = 0
	}
	end := i + 1
	for end < len(ids) && ids[end] == ids[i] && v.penIndex(end) == v.penIndex(i) {
		end++
	}
	a.playEnd.Set(end)
	if end == len(ids) {
		a.playing.Set(false)
	}
}

const (
	noLineRules  = "启用的画笔尚未分配颜色，请添加颜色范围或只启用一支笔"
	noSVGStrokes = "未找到可绘制的描边，请检查 SVG 描边或切回矢量路径"
)

func (a *appState) lineArtNotice() string {
	if !a.hasLineArt() {
		return ""
	}
	if a.multiColor.Get() && len(a.drawingInks.Get().rules) == 0 {
		return noLineRules
	}
	if a.primaryLineArt() {
		l := a.layers[a.selected.Get()]
		if art := svgArtworkFromImage(l.src); !l.hidden && art != nil && art.strokeProblem == "" {
			found := false
			for i, path := range art.Paths {
				if _, ok := art.stroke(i); ok && len(path) > 1 {
					found = true
					break
				}
			}
			if !found {
				return noSVGStrokes
			}
		}
	}
	if n := a.traceResult.Get().unmatched; n > 0 {
		return fmt.Sprintf("线稿有 %d 段未覆盖，不绘制", n)
	}
	return ""
}

func (a *appState) emptyLineMessage() string {
	if !a.hasLineArt() {
		return ""
	}
	if problem := a.traceResult.Get().Error; problem != "" {
		return problem
	}
	if a.multiColor.Get() && len(a.drawingInks.Get().rules) == 0 {
		return noLineRules
	}
	if a.traceResult.Get().unmatched > 0 {
		return "线稿颜色未覆盖，请检查全局 HSL 范围"
	}
	if a.lineArtNotice() == noSVGStrokes {
		return noSVGStrokes
	}
	if a.onlyLineArt() {
		return "未找到可绘制的线条，请检查原图、前处理和最小落笔长度"
	}
	return ""
}

func previewControls(a *appState) {
	ui.Watch(a.showLengths.Get, func(_, _ bool) { a.canvas.Repaint() })
	ui.Watch(a.playEnd.Get, func(_, _ int) { a.canvas.Repaint() })
	ui.Watch(func() int {
		if !a.playing.Get() {
			return 0
		}
		return a.playEnd.Get()
	}, func(end, _ int) {
		if end != 0 {
			ui.OnCleanup(a.ctx.After(450*time.Millisecond, a.advancePlayback))
		}
	})
	info := func() string {
		if d := a.hslEdit.Get(); d != nil {
			if _, problem := d.readBounds(); problem != "" {
				return "范围无效，暂时显示原图"
			}
			switch d.mode.Get() {
			case hslMask:
				return "白色为选区，黑色为未选区域"
			case hslOriginal:
				return "原图 · 不受图像前处理影响"
			default:
				return "选区保留原色，其余变暗 · 保存后更新分笔"
			}
		}
		if msg := a.previewError.Get(); msg != "" {
			return msg
		}
		if a.colorPreviewActive() {
			msg := "彩色预览 · 仅显示前处理结果"
			if a.previewBusy.Get() {
				msg += " · 路径计算中"
			}
			return msg
		}
		if a.previewBusy.Get() {
			return "正在计算最终路径… 当前预览不用于输出"
		}
		if a.scanning.Get() {
			if a.inPressureLab() {
				if a.labContact.Get() >= 0 {
					return "从上到下 · 点击样线选档，绿色为已选"
				}
				return "笔压扫描 · 点击选起点，拖动方框调整位置"
			}
			if a.calibrationMode.Get() == adjustContact {
				if a.changingPen.Get() {
					return fmt.Sprintf("第 %d 框 · 位置已锁定，画纸保持原位", a.probeSlot.Get()+1)
				}
				return adjustContactTitle
			}
			if a.calibrationMode.Get() == verifyPressure {
				surface := "平面"
				if a.levelActive() {
					surface = "已调平"
				}
				return fmt.Sprintf("验证笔压 · %d 档 · %s", a.pressureLevels(), surface)
			}
			m := a.levelFrame()
			return fmt.Sprintf("画纸调平 · 5 × 5 · %.1f × %.1f mm", m.W, m.H)
		}
		if a.multiColor.Get() && a.inkTool.Get() != inkTools[0] && !a.finalPreview.Get() {
			if info := a.inkInfo.Get(); info != "" {
				return info
			}
			return a.inkTool.Get() + " · " + a.inkTarget.Get()
		}
		if a.image.Get() == nil {
			return "工作区 256 × 256 mm · 安全边距 5 mm"
		}
		if a.allHidden() {
			return "所有图层已隐藏"
		}
		v := a.preview.Get()
		if v.OutSegments > 0 {
			if len(v.Paths) == 0 {
				return "全部越界，请移动图像或适配纸张"
			}
			if a.clipApproved.Get() {
				return fmt.Sprintf("越界 %d 段 · 已同意跳过这些笔迹", v.OutSegments)
			}
			return fmt.Sprintf("越界 %d 段 · 请调整布局或确认允许裁切", v.OutSegments)
		}
		if msg := a.lineArtNotice(); msg != "" {
			return msg
		}
		return fmt.Sprintf("图像 %.1f × %.1f mm", v.Config.ImageWidth, v.Config.ImageHeight)
	}
	ui.Row().Style(s.Height(22), s.NoShrink(true), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(info).Style(s.FontSize(13), s.MinWidth(0), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"), s.TextColor(func() s.Color {
			if !a.selectingHSL() && (a.previewError.Get() != "" || !a.colorPreviewActive() && !a.previewBusy.Get() && a.preview.Get().OutSegments > 0) {
				return s.Palette.Danger
			}
			return s.Palette.Text
		})).Tooltip(info)
		ui.Show(func() bool {
			return !a.scanning.Get() && a.multiColor.Get() && a.inkTool.Get() != inkTools[0] && !a.finalPreview.Get() && !a.colorPreviewActive()
		}, func() {
			ui.Button("退出分配").Style(s.Height(22), s.Padding(1, 6), s.FontSize(12)).Tooltip("恢复拖动与缩放图片，保留分配").OnClick(func() { a.inkTool.Set(inkTools[0]) })
		})
		ui.Show(func() bool {
			return !a.colorPreviewActive() && !a.previewBusy.Get() && !a.testingSquare() && (!a.multiColor.Get() || a.inkTool.Get() == inkTools[0] || a.finalPreview.Get()) && len(a.preview.Get().Paths) > 0
		}, func() {
			strokes := ui.NewMemo(func() string {
				v := a.preview.Get()
				var arcs [][]fittedArc
				if a.arcFitting.Get() {
					arcs = v.ContourArcPaths
				}
				segments, _ := segmentCountWithArcs(context.Background(), v.ContourPaths, arcs)
				return fmt.Sprintf("轮廓 %d 笔 / %d 段 · 排线 %d 笔", len(v.ContourPaths), segments, len(v.HatchPaths))
			})
			ui.Text(strokes).Style(hintStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).Tooltip(func() string {
				return strokes.Get() + "\n每笔从落笔到抬笔。圆弧拟合可减少运动段数，不合并独立笔迹。"
			})
			ui.Text(func() string {
				if a.preview.Get().orderDirty {
					return "空驶更新中"
				}
				lifts, travel := previewMotion(a.preview.Get())
				return fmt.Sprintf("抬笔 %d 次 · 空驶 %.1f mm", lifts, travel)
			}).Style(hintStyle, s.MaxLines(1)).Tooltip("不含起始定位和完成后归位")
		})
	})
	ui.Row().Style(s.Height(36), s.NoShrink(true), s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Show(a.selectingHSL, func() {
			ui.Text("Ctrl + 拖动平移 · Ctrl + 滚轮缩放").Style(hintStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
			ui.Button("定位到色谱").OnClick(func() { a.hslEdit.Peek().panel.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start}) })
		})
		ui.Show(func() bool { return !a.selectingHSL() && a.colorPreviewActive() }, func() {
			ui.Text("拖动平移 · Ctrl + 滚轮缩放").Style(hintStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
			ui.Show(a.preprocessPinned, func() { ui.Button("返回路径").OnClick(func() { a.preprocessPinned.Set(false) }) })
		})
		ui.Show(func() bool { return !a.colorPreviewActive() }, func() {
			legend := func() bool { return a.showLengths.Get() && !a.finalPreview.Get() && !a.testingSquare() }
			ui.Show(func() bool { return !legend() }, func() {
				ui.Text("Ctrl + 滚轮缩放 · Ctrl + 拖动平移").Style(hintStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
			})
			ui.Show(legend, func() {
				for i, band := range lengthBands {
					ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Box().Style(s.Width(14), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(band.color))
						ui.Text(func() string {
							g := a.lengths.Get()
							if g == nil {
								return band.label
							}
							return fmt.Sprintf("%s · %d 笔", band.label, len(g[i].paths))
						}).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(band.color), s.MaxLines(1), s.Ellipsis("…")).Tooltip(band.label)
					})
				}
			})
			regions := func() bool { return !a.scanning.Get() && !a.previewBusy.Get() && len(a.preview.Get().RegionIDs) > 0 }
			ui.Show(func() bool { return !regions() && !legend() }, func() {
				ui.Text("预览开关不影响输出").Style(hintStyle)
			})
			ui.Show(regions, func() {
				ui.Button(func() string {
					if a.playing.Get() {
						return "暂停预演"
					}
					return "区域播放"
				}).OnClick(func() {
					a.playing.Set(!a.playing.Peek())
					if a.playing.Peek() {
						a.advancePlayback()
					}
				})
				ui.Button("下一块").Disabled(a.playing).OnClick(a.advancePlayback)
				ui.Button("看全部").Disabled(func() bool { return a.playEnd.Get() == 0 }).OnClick(a.resetPlayback)
				ui.Text(func() string {
					end := a.playEnd.Get()
					ids := a.preview.Get().RegionIDs
					if end == 0 || end > len(ids) {
						return "按输出顺序"
					}
					label := "轮廓"
					if ids[end-1] != 0 {
						label = fmt.Sprintf("区域 %d", ids[end-1])
					}
					return fmt.Sprintf("%s · %d/%d 笔", label, end, len(ids))
				}).Style(hintStyle, s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
			})
		})
	})
}

var lengthBands = [...]struct {
	label     string
	color     s.Color
	minPixels float32
}{
	{"<1 mm", s.Hex("#bb1166"), 3},
	{"1–<3 mm", s.Hex("#ad5000"), 2.5},
	{"3–<10 mm", s.Hex("#007970"), 1.8},
	{"≥10 mm", s.Hex("#536686"), 1},
}

type lengthGroups [len(lengthBands)]struct {
	z     []float64
	pens  []int
	paths [][]point
	arcs  [][]fittedArc
}

// Retain references to the visible clipped strokes, never change output order.
func groupLengths(v plotPreview, end int, contours, hatches, fit bool) *lengthGroups {
	g := new(lengthGroups)
	add := func(paths [][]point, arcs [][]fittedArc, ordered bool) {
		for i, line := range paths {
			if ordered && !v.pathVisible(i, contours, hatches) {
				continue
			}
			var fitted []fittedArc
			if fit && i < len(arcs) {
				fitted = arcs[i]
			}
			mm := strokeLength(line, fitted)
			index := 0
			switch {
			case mm >= 10:
				index = 3
			case mm >= 3:
				index = 2
			case mm >= 1:
				index = 1
			}
			group := &g[index]
			group.paths = append(group.paths, line)
			if len(v.PenIndices) != 0 {
				group.pens = append(group.pens, v.PenIndices[i])
			}
			if v.Config.Pressure.Count > 1 && len(v.PathZ) > 0 {
				group.z = append(group.z, v.PathZ[i])
			}
			if fit {
				group.arcs = append(group.arcs, fitted)
			}
		}
	}
	if end > 0 && end < len(v.Paths) || v.Config.Pressure.Count > 1 && len(v.PathZ) > 0 || len(v.PenIndices) != 0 {
		if end <= 0 || end > len(v.Paths) {
			end = len(v.Paths)
		}
		add(v.Paths[:end], v.ArcPaths, true)
	} else {
		if contours {
			add(v.ContourPaths, v.ContourArcPaths, false)
		}
		if hatches {
			add(v.HatchPaths, v.HatchArcPaths, false)
		}
	}
	return g
}

// The layer slices are not in print order; use the ordered paths and their
// fitted arcs for a partial preview, leaving the published preview intact.
func appendPlayedPaths(v plotPreview, end int, contours, hatches, fit bool, x, y, scale float64, bed previewBedLayout) [][2]float32 {
	if !contours && !hatches {
		return nil
	}
	var arcs [][]fittedArc
	if fit {
		arcs = v.ArcPaths[:end]
	}
	capacity := previewPathPointCount(v.Paths[:end]) + previewArcExtraPointCount(arcs, v.Config, scale, bed)
	dst := make([][2]float32, 0, capacity)
	if contours && hatches {
		return appendPreviewPaths(dst, v.Paths[:end], arcs, v.Config, x, y, scale, bed)
	}
	for i, id := range v.RegionIDs[:end] {
		if (id == 0) != contours {
			continue
		}
		var strokeArcs [][]fittedArc
		if fit {
			strokeArcs = arcs[i : i+1]
		}
		dst = appendPreviewPaths(dst, v.Paths[i:i+1], strokeArcs, v.Config, x, y, scale, bed)
	}
	return dst
}
