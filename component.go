package main

import (
	"context"
	"image"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
)

// Only touching artwork shares a sampling grid. Keep both component order
// and stacking order stable, including when a late layer bridges two groups.
func (scene *canvasScene) components(clearance float64) []*canvasScene {
	if len(scene.layers) == 1 {
		return []*canvasScene{scene}
	}
	labels := make([]int, len(scene.layers))
	var groups []*canvasScene
	for start := range scene.layers {
		if labels[start] != 0 {
			continue
		}
		id := len(groups) + 1
		labels[start] = id
		queue := []int{start}
		for len(queue) > 0 {
			l := scene.layers[queue[0]]
			queue = queue[1:]
			for j, r := range scene.layers {
				if labels[j] != 0 || l.lineArt || r.lineArt {
					continue
				}
				dx := max(0, l.x-r.x-r.w, r.x-l.x-l.w)
				dy := max(0, l.y-r.y-r.h, r.y-l.y-l.h)
				if math.Hypot(dx, dy) <= clearance+1e-9 {
					labels[j] = id
					queue = append(queue, j)
				}
			}
		}
		var layers []artworkLayer
		for i, label := range labels {
			if label == id {
				layers = append(layers, scene.layers[i])
			}
		}
		groups = append(groups, sceneFor(layers))
	}
	return groups
}

type plotComponent struct {
	trace *traceResult
	frame artworkLayer
	scene *canvasScene
}

type componentTrace struct {
	scene     *canvasScene
	opt       traceOptions
	tolerance float64
	details   *traceDetails
	drawing   *rasterDrawing
	result    *traceResult
	work      *componentWork
}

// Only pressure changes can reuse the same separated centerlines.
type rasterDrawing struct {
	strokes   []rasterStroke
	underlay  *ui.Bitmap
	unmatched int
}

type componentCache []componentTrace

// UI owns the work bindings. Only the serialized trace worker reads or writes
// the intermediate result; a new request can keep it before it has finished.
type componentWork struct {
	ctx      context.Context
	cancel   context.CancelFunc
	computed componentTrace
}

func (cache componentCache) schedule(ctx context.Context, pending componentCache) {
	for i := range cache {
		c := &cache[i]
		if c.result != nil {
			continue
		}
		for j := range pending {
			if pending[j].work != nil && c.matches(pending[j]) {
				c.work, pending[j].work = pending[j].work, nil
				break
			}
		}
		if c.work == nil {
			workCtx, cancel := context.WithCancel(ctx)
			c.work = &componentWork{workCtx, cancel, *c}
		}
	}
	pending.cancelWork()
}

func (cache componentCache) cancelWork() {
	for _, c := range cache {
		if c.work != nil {
			c.work.cancel()
		}
	}
}

func (cache componentCache) tones() pressureTones {
	tones := cache[0].opt.Pressure
	if !cache[0].opt.Adaptive {
		return tones
	}
	var hist hatchHistogram
	for _, c := range cache {
		if c.details != nil {
			for i, n := range c.details.histogram {
				hist[i] += n
			}
		}
	}
	return hist.tones(tones)
}

func sameLocalScene(a, b *canvasScene) bool {
	if len(a.layers) != len(b.layers) {
		return false
	}
	for i, l := range a.layers {
		r := b.layers[i]
		if l.lineArt != r.lineArt || l.src != r.src || l.pre != r.pre || l.w != r.w || l.h != r.h || math.Abs((l.x-a.frame.x)-(r.x-b.frame.x)) > 1e-9 || math.Abs((l.y-a.frame.y)-(r.y-b.frame.y)) > 1e-9 {
			return false
		}
	}
	return true
}

func (in traceInput) components() componentCache {
	scene := in.scene
	if scene == nil {
		scene = sceneFor([]artworkLayer{{id: in.layerID, lineArt: in.lineArt, src: in.image, pre: in.options.Preprocess, w: in.options.WidthMM, h: in.options.HeightMM}})
	}
	var out componentCache
	for _, group := range scene.components(in.options.PenWidthMM) {
		opt := in.options
		opt.WidthMM, opt.HeightMM = group.frame.w, group.frame.h
		if len(group.layers) == 1 {
			opt.Preprocess = group.layers[0].pre
		}
		if group.isLineArt() {
			opt = traceOptions{
				WidthMM: opt.WidthMM, HeightMM: opt.HeightMM, Preprocess: opt.Preprocess,
				PenWidthMM: opt.PenWidthMM, MinStrokeMM: opt.MinStrokeMM, ContourPasses: 1,
				Pressure: opt.Pressure, Adaptive: opt.Adaptive, HSL: opt.HSL,
				StrokeStyle:        opt.StrokeStyle,
				OriginalResolution: opt.OriginalResolution,
			}
			if svgArtworkFromImage(group.layers[0].src) == nil {
				opt.EdgeThreshold = in.options.EdgeThreshold
				if in.linePalette != nil {
					opt.HSL = in.linePalette
				}
			}
		} else {
			if in.scene != nil {
				fix := group.mapCorrection(in.correction)
				opt.Override, opt.OverrideClass = fix.box, fix.class
			}
			if !opt.Mode.hasHatching() && !opt.Hatch {
				opt.HSL = nil
			}
		}
		var tolerance float64
		if slices.ContainsFunc(group.layers, func(l artworkLayer) bool { return svgArtworkFromImage(l.src) != nil }) {
			tolerance = in.vectorTolerance
			if !slices.ContainsFunc(group.layers, func(l artworkLayer) bool { return svgArtworkFromImage(l.src) == nil }) {
				opt.OriginalResolution = false
			}
		}
		out = append(out, componentTrace{scene: group, opt: opt, tolerance: tolerance})
	}
	return out
}

func (c componentTrace) matches(old componentTrace) bool {
	if c.tolerance != old.tolerance || !sameLocalScene(c.scene, old.scene) {
		return false
	}
	x, y := c.opt, old.opt
	// Derived extents and mapped correction coordinates can differ by a few ulps after translation.
	x.WidthMM, x.HeightMM = y.WidthMM, y.HeightMM
	if x.Override != y.Override {
		a, b := x.Override, y.Override
		if max(math.Abs(a.minX-b.minX), math.Abs(a.maxX-b.maxX), math.Abs(a.minY-b.minY), math.Abs(a.maxY-b.maxY)) > 1e-12 {
			return false
		}
		x.Override = b
	}
	return x == y
}

func (cache componentCache) reuse(old componentCache) bool {
	all := true
	for i, c := range cache {
		for _, v := range old {
			if v.result == nil {
				continue
			}
			if c.matches(v) {
				cache[i].details, cache[i].drawing = v.details, v.drawing
				cache[i].result = v.result
				break
			}
			if v.drawing != nil && cache[i].drawing == nil {
				v.opt.Pressure, v.opt.Adaptive = c.opt.Pressure, c.opt.Adaptive
				if c.matches(v) {
					cache[i].drawing = v.drawing
				}
			}
		}
		if cache[i].result == nil {
			all = false
		}
	}
	if all && len(cache) > 0 && cache[0].opt.Adaptive && len(cache) != len(old) {
		tones := cache.tones()
		for _, c := range cache {
			if c.details != nil && c.result.tones != tones {
				return false
			}
		}
	}
	return all
}

func (c *componentTrace) compute(ctx context.Context, full *scaleCache) error {
	if c.scene.isLineArt() {
		return c.computeLineArt(ctx)
	}
	stats, _ := ctx.Value(geometryStatsKey{}).(*geometryStats)
	var raster image.Image
	var vectors [][]point
	var spans []vectorSpan
	var err error
	opt := c.opt
	// Vectors inside a single image are clearance guides, not a reason to
	// resample that image or change its hatch phase.
	scene := c.scene
	for i, l := range scene.layers {
		if svgArtworkFromImage(l.src) != nil {
			continue
		}
		f := scene.frame
		if l.x == f.x && l.y == f.y && l.w == f.w && l.h == f.h &&
			!slices.ContainsFunc(scene.layers[i+1:], func(r artworkLayer) bool { return svgArtworkFromImage(r.src) == nil }) {
			raster, opt.Preprocess = l.src, l.pre
			scene = &canvasScene{layers: slices.Concat(scene.layers[:i], scene.layers[i+1:]), frame: f}
		}
		break
	}
	if len(scene.layers) > 0 {
		if stats != nil {
			stats.compose++
		}
		var composite image.Image
		composite, vectors, err = scene.composeLayers(ctx, opt, c.tolerance, 4096, &spans)
		if composite != nil {
			raster = composite
		}
		if err != nil {
			return err
		}
	}
	r := &traceResult{HasImage: true, Paths: vectors, ContourCount: len(vectors), vectorSpans: spans}
	if raster != nil {
		r.underlay, err = traceUnderlay(ctx, raster, opt.Preprocess)
		if err != nil {
			return err
		}
		d := &traceDetails{measure: opt.Adaptive, vectorContours: vectors, scene: c.scene}
		var n int
		if stats != nil {
			stats.trace++
			if d.measure {
				stats.measure++
			}
		}
		lines, err := full.traceArtwork(ctx, raster, opt, &n, d)
		if err != nil {
			return err
		}
		r.Paths = append(vectors, lines...)
		r.ContourCount += n
		r.ids, r.levels, r.tones, r.inks = d.ids, d.levels, d.tones, d.inks
		if d.generate != nil {
			c.details = d
		}
		if d.mask != nil {
			r.classes = ui.NewBitmap(d.mask)
		}
	}
	c.result = r
	return nil
}

func traceUnderlay(ctx context.Context, raster image.Image, pre preprocessOptions) (*ui.Bitmap, error) {
	small, err := scaleRaster(ctx, raster, 640, false, false)
	if err != nil {
		return nil, err
	}
	underlay, err := buildPreprocessPreview(ctx, small, pre)
	if err != nil {
		return nil, err
	}
	return ui.NewBitmap(underlay), nil
}

func (cache componentCache) resolve(ctx context.Context, full *scaleCache) error {
	for i := range cache {
		if err := ctx.Err(); err != nil {
			return err
		}
		c := &cache[i]
		if w := c.work; w != nil {
			if w.computed.result == nil {
				if err := w.computed.compute(w.ctx, full); err != nil {
					return err
				}
			}
			c.result, c.details, c.drawing, c.work = w.computed.result, w.computed.details, w.computed.drawing, nil
		} else if c.result == nil {
			if err := c.compute(ctx, full); err != nil {
				return err
			}
		}
	}
	tones := cache.tones()
	for i := range cache {
		c := &cache[i]
		if c.details == nil || c.result.tones == tones {
			continue
		}
		h, ids, levels, mask, err := c.details.generate(ctx, tones)
		if err != nil {
			return err
		}
		r := *c.result
		r.Paths = append(slices.Clip(r.Paths[:r.ContourCount]), h...)
		r.ids, r.levels, r.tones = ids, levels, tones
		if mask != nil {
			r.classes = ui.NewBitmap(mask)
		}
		c.result = &r
	}
	return ctx.Err()
}

func (cache componentCache) publish(scene *canvasScene) traceResult {
	result := traceResult{HasImage: true, parts: make([]plotComponent, len(cache))}
	if scene != nil {
		result.frame = scene.frame
	}
	for i, c := range cache {
		r := c.result
		result.parts[i] = plotComponent{r, c.scene.frame, c.scene}
		result.unmatched += r.unmatched
		if r.tones.Count > 0 {
			result.tones = r.tones
		}
		if result.classes == nil {
			result.classes = r.classes
		}
		if len(cache) == 1 {
			result.Paths, result.ContourCount, result.ids, result.levels = r.Paths, r.ContourCount, r.ids, r.levels
			result.inks = r.inks
			result.lineInks, result.lineTones = r.lineInks, r.lineTones
		}
	}
	return result
}

// Match the live grouping against the published one. Changed overlap invalidates
// just those groups; a rigid move changes the drawing transform, never the points.
func (a *appState) drawMovingParts(p *ui.Painter, bed previewBedLayout, offset point, v plotPreview) {
	parts := a.editingParts
	if a.outputParts != nil {
		parts = a.outputParts
	}
	var images, shapes []artworkLayer
	for i := range a.layers {
		l := a.displayLayer(i)
		if l.hidden {
			continue
		}
		if isRectangle(l.src) && a.outputParts == nil {
			shapes = append(shapes, l)
		} else {
			images = append(images, l)
		}
		if l.border.enabled {
			border := l.borderLayer()
			if a.outputParts == nil {
				shapes = append(shapes, border)
			} else {
				images = append(images, border)
			}
		}
	}
	if len(images) == 0 {
		images, shapes = shapes, nil
	}
	groups := sceneFor(images).components(v.Config.PenWidth)
	for i := range shapes {
		groups = append(groups, sceneFor(shapes[i:i+1]))
	}
	indices := make([]int, len(groups))
	for i, group := range groups {
		index := slices.IndexFunc(parts, func(part plotComponent) bool {
			return group.layers[0].id == part.scene.layers[0].id && sameLocalScene(group, part.scene)
		})
		indices[i] = index
		if index < 0 {
			a.drawOriginals(p, bed, offset, group.layers)
			continue
		}
		part := parts[index]
		box := group.frame.box(bed, offset)
		if a.showClasses.Peek() && part.trace.classes != nil {
			p.Image(part.trace.classes, box, ui.FillBox)
		} else if a.showUnderlay.Peek() && part.trace.underlay != nil {
			drawUnderlay(p, part.trace.underlay, box, false)
		}
	}
	// Finish every bitmap before drawing ink: a later white underlay
	// must not erase another component's strokes.
	for i, index := range indices {
		if index < 0 {
			continue
		}
		group, part := groups[i], parts[index]
		sub := v.componentPreview(index)
		moved := bed
		moved.x += float32(group.frame.x-part.frame.x) * bed.scale
		moved.y -= float32(group.frame.y-part.frame.y) * bed.scale
		drawInkPaths(p, sub, moved, 0, 0, 0, a.showContours.Peek(), a.showHatches.Peek(), a.arcFitting.Peek(), float32(v.Config.PenWidth)*bed.scale, inkView{})
	}
}
