package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"slices"
)

// Rule zero is reserved for monochrome output. During extraction band holds
// the mean gray; before publication it becomes a shared pressure index.
type lineInk struct {
	rule int
	band uint8
}

func (c *componentTrace) computeLineArt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	opt := c.opt.withDefaults()
	if opt.WidthMM <= 0 || opt.HeightMM <= 0 || !finiteTrace(opt.WidthMM) || !finiteTrace(opt.HeightMM) {
		return errors.New("trace: image dimensions must be finite and positive")
	}
	if opt.EdgeThreshold < 0 || !finiteTrace(opt.EdgeThreshold) {
		return errors.New("trace: edge threshold cannot be negative")
	}
	if opt.MinStrokeMM < 0 || !finiteTrace(opt.MinStrokeMM) {
		return errors.New("trace: min stroke length cannot be negative")
	}
	if opt.PenWidthMM <= 0 || !finiteTrace(opt.PenWidthMM) {
		return errors.New("trace: invalid pen width")
	}
	if err := opt.Pressure.validate(); err != nil {
		return err
	}
	src := c.scene.layers[0].src
	r := &traceResult{HasImage: true}
	if art := svgArtworkFromImage(src); art != nil {
		if err := r.traceStrokes(ctx, art, opt, c.tolerance); err != nil {
			return err
		}
	} else {
		if c.drawing == nil {
			drawing, err := traceDrawing(ctx, src, opt)
			if err != nil {
				return err
			}
			c.drawing = drawing
		}
		r.underlay, r.unmatched = c.drawing.underlay, c.drawing.unmatched
		r.Paths = make([][]point, len(c.drawing.strokes))
		r.lineInks = make([]lineInk, len(r.Paths))
		for i, stroke := range c.drawing.strokes {
			if i&8191 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			r.Paths[i], r.lineInks[i] = stroke.points, stroke.ink
		}
	}
	r.ContourCount = len(r.Paths)
	r.lineTones = opt.Pressure
	if opt.Adaptive {
		var hist hatchHistogram
		for i, ink := range r.lineInks {
			if i&8191 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			hist[ink.band]++
		}
		r.lineTones = hist.tones(opt.Pressure)
	}
	for i, ink := range r.lineInks {
		if i&8191 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		r.lineInks[i].band = r.lineTones.level(float64(ink.band))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.result = r
	return nil
}

func (r *traceResult) addLine(path []point, rule int, gray float64) {
	r.Paths = append(r.Paths, path)
	r.lineInks = append(r.lineInks, lineInk{rule, uint8(min(254, max(0, math.Round(gray))))})
}

func (r *traceResult) traceStrokes(ctx context.Context, art *svgArtwork, opt traceOptions, tolerance float64) error {
	if art.strokeProblem != "" {
		return errors.New(art.strokeProblem)
	}
	span := vectorSpan{passes: 1}
	paths, err := traceSVGLayer(ctx, *art, opt, tolerance, &span)
	if err != nil {
		return err
	}
	r.Paths = paths[:0]
	sources := span.sources
	span.sources = sources[:0]
	multi := opt.StrokeStyle == "自适应多线"
	if multi {
		// Each path can have a different pass count. Don't overwrite unread
		// centerlines or source indices when a stroke expands.
		r.Paths = nil
		span.sources = make([]int, 0, len(paths))
	}
	for i := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		index := i
		if sources != nil {
			index = sources[i]
		}
		rgb, ok := art.stroke(index)
		if !ok {
			continue
		}
		rule := 0
		if opt.HSL != nil {
			rule = opt.HSL.match(rgb)
			if rule == 0 {
				r.unmatched++
				continue
			}
		}
		if span.sources == nil && index != len(r.Paths) {
			span.sources = make([]int, len(r.Paths), len(paths))
			for j := range span.sources {
				span.sources[j] = j
			}
		}
		lanes := paths[i : i+1]
		if multi {
			width := art.strokeWidths[index] * max(opt.WidthMM, opt.HeightMM) / max(art.Width, art.Height)
			opt.ContourPasses = int(min(3, max(1, math.Floor(width/opt.PenWidthMM))))
			lanes, err = expandContours(ctx, lanes, opt)
			if err != nil {
				return err
			}
		}
		gray := .299*float64(rgb.r) + .587*float64(rgb.g) + .114*float64(rgb.b)
		for _, lane := range lanes {
			if span.sources != nil {
				span.sources = append(span.sources, index)
			}
			r.addLine(lane, rule, gray)
		}
	}
	if !multi {
		clear(paths[len(r.Paths):])
	}
	span.end = len(r.Paths)
	r.vectorSpans = []vectorSpan{span}
	return nil
}

// A partially covered pixel moves toward the paper color without changing
// the ratios of the three ink channels. Don't smooth across a different hue.
func inkBlend(c, ink tracePixel, invert bool) bool {
	paper := 255
	if invert {
		paper = 0
	}
	d, full := int(lineContrast(c, invert)), int(lineContrast(ink, invert))
	if d == 0 || full == 0 || d > full+3 {
		return false
	}
	close := func(a, b uint8) bool {
		diff := (paper-int(a))*full - (paper-int(b))*d
		return diff >= -3*full && diff <= 3*full
	}
	return close(c.r, ink.r) && close(c.g, ink.g) && close(c.b, ink.b)
}

type rasterStroke struct {
	points []point
	ink    lineInk
}

func traceDrawing(ctx context.Context, src image.Image, opt traceOptions) (*rasterDrawing, error) {
	if src == nil {
		return nil, errors.New("trace: nil image")
	}
	b := src.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 || b.Dx() > traceMaxPixels/b.Dy() {
		return nil, fmt.Errorf("trace: image dimensions %dx%d exceed limit", b.Dx(), b.Dy())
	}
	if err := validatePreprocessOptions(opt.Preprocess); err != nil {
		return nil, err
	}
	d := new(rasterDrawing)
	if opt.HSL == nil {
		if err := d.traceLayer(ctx, src, opt, 0); err != nil {
			return nil, err
		}
	} else {
		separation, err := separateLineInks(ctx, src, opt)
		if err != nil {
			return nil, err
		}
		for id, used := range separation.used {
			if !used {
				continue
			}
			layer := &linePlane{lineSeparation: separation, id: int32(id)}
			if err := d.traceLayer(ctx, layer, opt, id-1); err != nil {
				return nil, err
			}
		}
		// Keep source order for contour inspection. The plotter groups
		// these by physical pen after applying the per-range levels.
		slices.SortStableFunc(d.strokes, func(a, b rasterStroke) int {
			p, q := a.points[0], b.points[0]
			if p.y != q.y {
				return cmp.Compare(q.y, p.y)
			}
			return cmp.Compare(p.x, q.x)
		})
	}
	var err error
	d.underlay, err = traceUnderlay(ctx, src, opt.Preprocess)
	return d, err
}

func (d *rasterDrawing) traceLayer(ctx context.Context, src image.Image, opt traceOptions, owner int) error {
	if stats, _ := ctx.Value(geometryStatsKey{}).(*geometryStats); stats != nil {
		stats.trace++
	}
	paths, pixel, sample, err := lineRaster(ctx, src, opt)
	if err != nil {
		return err
	}
	if opt.HSL != nil && owner == 0 {
		d.unmatched += len(paths)
		return nil
	}
	// Always collapse collinear samples, even on coarse originals. Absorb
	// subpixel stairs, but never move a turn by more than a third of a nib.
	tolerance := min(opt.PenWidthMM/3, pixel*.75)
	grouped := owner > 0 && opt.HSL.groups != nil && slices.Contains(opt.HSL.groups[owner+2:], int32(owner+1))
	// Only ranges on this physical pen can change its pressure selection.
	// An interpolated point on paper can never change the pen.
	selection := func(s lineSample, fallback int) int {
		if grouped && !s.paper {
			if n := opt.HSL.match(s.rgb); n != 0 && opt.HSL.groups[n+1] == int32(owner+1) {
				return n
			}
		}
		return fallback
	}
	type run struct {
		start       int
		rule        int
		sum, length float64
	}
	var runs []run
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(path) < 2 {
			continue
		}
		prev := sample(path[0])
		runs = append(runs[:0], run{rule: selection(prev, owner)})
		for i := 1; i < len(path); i++ {
			if i&4095 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			p, q := path[i], path[i-1]
			next := sample(p)
			half := math.Hypot(p.x-q.x, p.y-q.y) * .5
			r := &runs[len(runs)-1]
			r.sum += prev.gray * half
			r.length += half
			if n := selection(next, r.rule); n != r.rule {
				runs = append(runs, run{start: i, rule: n})
				r = &runs[len(runs)-1]
			}
			r.sum += next.gray * half
			r.length += half
			prev = next
		}
		// The starting pixel of a loop is arbitrary, not a pen lift.
		// Integrate the two halves of a wrapped pressure range together.
		last := len(runs) - 1
		wrap := last > 0 && runs[0].rule == runs[last].rule && samePoint(path[0], path[len(path)-1])
		var seam, firstSeam point
		for k, r := range runs {
			if r.length == 0 {
				continue
			}
			line := path
			if len(runs) > 1 {
				end := len(path)
				if k+1 < len(runs) {
					end = runs[k+1].start
				}
				prevSeam := seam
				if end < len(path) {
					a, b := path[end-1], path[end]
					seam = point{(a.x + b.x) / 2, (a.y + b.y) / 2}
				}
				if wrap && k == 0 {
					firstSeam = seam
					continue
				}
				size := end - r.start + 2
				if wrap && k == last {
					size += runs[1].start - 1
				}
				line = make([]point, 0, size)
				if k > 0 {
					line = append(line, prevSeam)
				}
				line = append(line, path[r.start:end]...)
				if end < len(path) {
					line = append(line, seam)
				}
				if wrap && k == last {
					line = append(line, path[1:runs[1].start]...)
					line = append(line, firstSeam)
					r.sum += runs[0].sum
					r.length += runs[0].length
				}
			}
			line, err = simplify(ctx, line, tolerance)
			if err != nil {
				return err
			}
			d.strokes = append(d.strokes, rasterStroke{line, lineInk{r.rule, uint8(min(254, max(0, math.Round(r.sum/r.length))))}})
		}
	}
	return nil
}
