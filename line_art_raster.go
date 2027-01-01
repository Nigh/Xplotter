package main

import (
	"context"
	"image"
	"image/color"
	"math"
	"slices"
)

func lineForeground(rgb tracePixel, invert bool) bool {
	return lineContrast(rgb, invert) > 12
}

func lineContrast(rgb tracePixel, invert bool) uint8 {
	if invert {
		return max(rgb.r, rgb.g, rgb.b)
	}
	return 255 - min(rgb.r, rgb.g, rgb.b)
}

// Area averaging can wash out a one-pixel stroke entirely. Pool the most
// visible ink instead, assigning each source pixel to exactly one cell.
// Keep its alpha and color together for both tracing and pen selection.
func reduceLineArt(ctx context.Context, src image.Image, w, h int, invert bool) (image.Image, error) {
	b := src.Bounds()
	read := rasterReader(src)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := range w {
			best := -1
			var ink color.RGBA64
			for sy := y * b.Dy() / h; sy < (y+1)*b.Dy()/h; sy++ {
				if sy&1023 == 0 && ctx.Err() != nil {
					return nil, ctx.Err()
				}
				for sx := x * b.Dx() / w; sx < (x+1)*b.Dx()/w; sx++ {
					if sx&4095 == 0 && ctx.Err() != nil {
						return nil, ctx.Err()
					}
					c := read(b.Min.X+sx, b.Min.Y+sy)
					if c.A == 0 {
						continue
					}
					d := int(c.A) - int(min(c.R, c.G, c.B))
					if invert {
						d = int(max(c.R, c.G, c.B))
					}
					if d > best {
						best, ink = d, c
					}
				}
			}
			dst.SetRGBA64(x, y, ink)
		}
	}
	return dst, nil
}

// JPEG ringing and scanned paper produce a ragged, nearly white fringe.
// Treat it as paper relative to nearby dense ink, not relative to a fixed
// global gray. Do not erode isolated faint lines or true alpha fades.
func paperFringe(r traceRaster, i int) bool {
	c := r.pix[i]
	d := int(lineContrast(c, false))
	if d >= 102 || max(c.r, c.g, c.b)-min(c.r, c.g, c.b) > 12 {
		return false
	}
	limit := max(32, d*5/2)
	x, y := i%r.w, i/r.w
	// Require a solid 2x2 patch: the adjacent darker section of a
	// one-pixel hairline must not erase the rest of that line.
	radius := 2
	if d < 40 {
		radius = 8
	}
	for dy := max(1-y, -radius); dy < min(radius, r.h-2-y); dy += 2 {
		row := i + dy*r.w
		for dx := max(1-x, -radius); dx < min(radius, r.w-2-x); dx += 2 {
			j := row + dx
			if int(lineContrast(r.pix[j], false)) > limit &&
				int(lineContrast(r.pix[j+1], false)) > limit &&
				int(lineContrast(r.pix[j+r.w], false)) > limit &&
				int(lineContrast(r.pix[j+r.w+1], false)) > limit {
				return true
			}
		}
	}
	return false
}

// Contrast across the normal to a thin stroke. Looking beyond the adjacent
// sample also catches a ridge straddling two rows of anti-aliased pixels.
func ridgeContrast(r traceRaster, i, radius int) float64 {
	v := r.lum[i]
	var contrast float64
	x, y := i%r.w, i/r.w
	for n := 1; n <= radius; n++ {
		horizontal, vertical := x > n && x < r.w-1-n, y > n && y < r.h-1-n
		across := func(d int) { contrast = max(contrast, min(r.lum[i-d], r.lum[i+d])-v) }
		if horizontal {
			across(n)
		}
		if vertical {
			across(n * r.w)
		}
		if horizontal && vertical {
			across(n * (r.w - 1))
			across(n * (r.w + 1))
		}
	}
	return contrast
}

// Skeletons preserve narrow strokes but collapse solid regions to unrelated
// medial axes. Keep the inside silhouette and RGB ridges of broad fills instead.
func lineContours(ctx context.Context, r traceRaster, mask, weak []bool, threshold float64) error {
	w, h := r.w, r.h
	minSide := int(math.Round(12 * r.pixelScale()))
	var fill []bool
	err := visitMaskComponents(ctx, mask, w, h, func(indices []int) {
		// Hysteresis: keep weak pixels only in a component containing
		// definite ink. An isolated paper texture must not become a stroke.
		if weak != nil {
			seed := false
			for _, i := range indices {
				if !weak[i] {
					seed = true
					break
				}
			}
			if !seed {
				for _, i := range indices {
					mask[i] = false
				}
				return
			}
		}
		if len(indices) < minSide*minSide/2 {
			return
		}
		x0, y0, x1, y1 := w, h, 0, 0
		for j, i := range indices {
			if j&8191 == 0 && ctx.Err() != nil {
				return
			}
			x, y := i%w, i/w
			x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x+1), max(y1, y+1)
		}
		dx, dy := x1-x0, y1-y0
		// An elongated bar or an open loop is a stroke, not a solid patch.
		if min(dx, dy) < minSide || max(dx, dy) >= 3*min(dx, dy) || len(indices)*2 < dx*dy {
			return
		}
		if fill == nil {
			fill = make([]bool, len(mask))
		}
		for _, i := range indices {
			fill[i] = true
		}
	})
	if err != nil || fill == nil {
		return err
	}
	edges := rgbEdges(ctx, r.pix, w, h, threshold)
	if err := ctx.Err(); err != nil {
		return err
	}
	for i, on := range fill {
		if i&8191 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if !on {
			continue
		}
		x, y := i%w, i/w
		mask[i] = x > 1 && !fill[i-1] || x < w-2 && !fill[i+1] || y > 1 && !fill[i-w] || y < h-2 && !fill[i+w]
		// A stroke on tinted paper has two gradient edges. Preserve its
		// interior through low-gradient bends, then thin it only once.
		if !mask[i] && ridgeContrast(r, i, 3) >= max(6., threshold*.15) {
			mask[i] = true
		}
	}
	for i, edge := range edges {
		if i&8191 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if !edge || !fill[i] || mask[i] || i%w == 1 || i%w == w-2 || i < 2*w || i >= (h-2)*w {
			continue
		}
		// A one-pixel dark stroke in a colored fill has a gradient on both
		// sides. Snap both responses to its ink rather than drawing rails.
		best := i
		for _, j := range [...]int{i - 1, i + 1, i - w, i + w} {
			if fill[j] && r.lum[j] < r.lum[best] {
				best = j
			}
		}
		mask[best] = true
	}
	return nil
}

type lineSample struct {
	gray  float64
	rgb   tracePixel
	paper bool
}

// A one-pixel paper gap can separate a hatch from an outline. Keep the
// native grid for modest line drawings, even when printing a small copy.
func lineTraceSide(b image.Rectangle, opt traceOptions) int {
	return max(traceSide(b, opt), min(traceMaxSide, max(b.Dx(), b.Dy())))
}

// Guo-Hall may replace an already one-pixel T by a diagonal shortcut
// depending on its orientation. Keep its common vertex in all four rotations.
var penThinPhases = func() [256]uint8 {
	phases := thinPhases
	const axes = 1<<0 | 1<<2 | 1<<4 | 1<<6
	for d := 0; d < 8; d += 2 {
		phases[axes&^(1<<d)] = 0
	}
	return phases
}()

func lineRaster(ctx context.Context, source image.Image, opt traceOptions) ([][]point, float64, func(point) lineSample, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, nil, err
	}
	src := source
	b := src.Bounds()
	rw, rh := b.Dx(), b.Dy()
	pre := opt.Preprocess
	side := lineTraceSide(b, opt)
	if side < max(rw, rh) {
		scale := float64(side) / float64(max(rw, rh))
		rw, rh = max(1, int(math.Round(float64(rw)*scale))), max(1, int(math.Round(float64(rh)*scale)))
		scaled, err := reduceLineArt(ctx, src, rw, rh, pre.Invert)
		if err != nil {
			return nil, 0, nil, err
		}
		src = scaled
	}
	rotated, err := rotateImage90(ctx, src, pre.RotateSteps)
	if err != nil {
		return nil, 0, nil, err
	}
	pre.RotateSteps = 0
	// Trace original coverage. Exposure, sharpening and denoising affect
	// pressure, not ownership or the existence of a pale colored stroke.
	read := rasterReader(rotated)
	origin := rotated.Bounds().Min
	r, err := toneRaster(ctx, rotated.Bounds(), preprocessOptions{}, func(x, y int) tracePixel {
		c := read(x, y)
		if c.A == 0 {
			return tracePixel{255, 255, 255}
		}
		rgb := lineRGB(c)
		if pre.Invert {
			return tracePixel{255 - rgb.r, 255 - rgb.g, 255 - rgb.b}
		}
		return rgb
	})
	if err != nil {
		return nil, 0, nil, err
	}
	mask := make([]bool, len(r.pix))
	// A line is deposited ink, not a pair of image gradients. Threshold
	// the body by its strongest channel, so bright yellow is not lost.
	// A narrow ridge on lighter paper needs less contrast than a flat fill.
	body := max(14., opt.EdgeThreshold*.6)
	ridge := max(7., opt.EdgeThreshold*opt.EdgeThreshold/850)
	low := max(2., ridge*.35)
	var weak []bool
	for y := range r.h - 2 {
		if err := ctx.Err(); err != nil {
			return nil, 0, nil, err
		}
		for x := range r.w - 2 {
			i := (y+1)*r.w + x + 1
			strength := float64(lineContrast(r.pix[i], false))
			if strength < low {
				continue
			}
			mask[i] = strength >= body
			if !mask[i] {
				delta := ridgeContrast(r, i, 2)
				mask[i] = delta >= low
				if mask[i] && delta < ridge {
					if weak == nil {
						weak = make([]bool, len(mask))
					}
					weak[i] = true
				}
			}
			if mask[i] && paperFringe(r, i) && read(origin.X+x, origin.Y+y).A == 65535 {
				mask[i] = false
			}
		}
	}
	if err := lineContours(ctx, r, mask, weak, opt.EdgeThreshold); err != nil {
		return nil, 0, nil, err
	}
	r.pix = nil
	w, h := opt.WidthMM, opt.HeightMM
	sx, sy := w/float64(r.w-2), h/float64(r.h-2)
	pixel := min(sx, sy)
	index := func(p point) int { return hatchPixelIndex(r, p.x, h-p.y, w, h) }
	skeleton := slices.Clone(mask)
	if err := thinMask(ctx, skeleton, r.w, r.h, &penThinPhases); err != nil {
		return nil, 0, nil, err
	}
	junctions := make(penJunctions)
	paths := traceSkeleton(ctx, skeleton, r.w, r.h, w, h, junctions)
	if err := ctx.Err(); err != nil {
		return nil, 0, nil, err
	}
	// Thinning pulls the ends of short, thick strokes inward. Recover
	// their original caps before measuring lengths or bridging tiny gaps.
	for i, path := range paths {
		if i&4095 == 0 && ctx.Err() != nil {
			return nil, 0, nil, ctx.Err()
		}
		if samePoint(path[0], path[len(path)-1]) {
			continue
		}
		capAt := func(end, inside point) point {
			id := index(end)
			if _, branch := junctions[id]; branch {
				return end
			}
			return penCap(end, inside, id, mask, skeleton, r.w, sx, sy)
		}
		last := len(path) - 1
		k := min(4, last)
		path[0], path[last] = capAt(path[0], path[k]), capAt(path[last], path[last-k])
	}
	sample := func(p point) lineSample {
		i := index(p)
		c := read(origin.X+i%r.w-1, origin.Y+i/r.w-1)
		rgb := lineRGB(c)
		return lineSample{gray: r.lum[i], rgb: rgb, paper: c.A == 0 || lineContrast(rgb, pre.Invert) == 0}
	}
	gap := min(2*max(sx, sy), max(min(.18, opt.PenWidthMM*.45), min(pixel, opt.PenWidthMM)))
	search := min(2*opt.PenWidthMM, gap+2*max(sx, sy))
	if len(paths) > 0 && pixel <= search {
		// Inspect the same input as thinning, at its original resolution.
		// A removed color must be indistinguishable from transparent paper.
		layers := inkLayers{{sx: 1, sy: 1, rotation: -opt.Preprocess.RotateSteps, bounds: b, read: rasterReader(source)}}
		canJoin := func(a, b point) bool {
			if _, ok := junctions[index(a)]; ok {
				return false
			}
			if _, ok := junctions[index(b)]; ok {
				return false
			}
			length := math.Hypot(a.x-b.x, a.y-b.y)
			first, last := sample(a), sample(b)
			if first.rgb != last.rgb && !inkBlend(first.rgb, last.rgb, pre.Invert) && !inkBlend(last.rgb, first.rgb, pre.Invert) {
				return false
			}
			from, to := point{a.x / w, 1 - a.y/h}, point{b.x / w, 1 - b.y/h}
			blank := 0.
			return layers.walkPixels(from, to, func(u, v, span float64) bool {
				if ctx.Err() != nil {
					return false
				}
				rgb, _, ax, _ := layers.at(u, v)
				if ax < 0 || lineContrast(rgb, pre.Invert) == 0 {
					blank += span * length
					return blank <= gap+1e-9
				}
				return rgb == first.rgb || rgb == last.rgb
			})
		}
		paths, err = assemblePolylines(ctx, paths, search, canJoin)
		if err != nil {
			return nil, 0, nil, err
		}
	}
	// A dot has no graph edge. Draw a short stroke wholly inside its own
	// pixel, never join it to a nearby mark or bypass the minimum length.
	if length := min(sx*.5, opt.PenWidthMM*.5); length >= opt.MinStrokeMM {
		for i, on := range skeleton {
			if i&8191 == 0 && ctx.Err() != nil {
				return nil, 0, nil, ctx.Err()
			}
			if !on || skeleton[i-r.w] || strokeBranches(skeleton, i, r.w) != 0 {
				continue
			}
			x, y := (float64(i%r.w)-.5)*sx, h-(float64(i/r.w)-.5)*sy
			paths = append(paths, []point{{x - length/2, y}, {x + length/2, y}})
		}
	}
	paths, err = junctions.filter(ctx, paths, index, opt.MinStrokeMM, opt.PenWidthMM)
	if err != nil || len(paths) == 0 {
		return nil, pixel, nil, err
	}
	if opt.StrokeStyle == "自适应多线" {
		// Offset only accepted centerlines. Extra lanes must never join a
		// neighboring stroke or decide whether the original passes the cutoff.
		d := make([]uint16, len(mask))
		for i, on := range mask {
			if i&16383 == 0 && ctx.Err() != nil {
				return nil, 0, nil, ctx.Err()
			}
			if on {
				d[i] = 65534
			}
		}
		for id := range junctions {
			d[id] = 0
		}
		if err := inkDistances(ctx, d, r.w); err != nil {
			return nil, 0, nil, err
		}
		for _, path := range paths {
			if err := ctx.Err(); err != nil {
				return nil, 0, nil, err
			}
			paths = offsetStrokes(paths, path, r, opt, nil, d, sx, sy)
		}
	}
	if pre.Brightness != 0 || pre.Contrast != 1 || pre.Gamma != 1 || pre.Denoise != 0 || pre.Sharpen != 0 {
		r.lum = nil
		tones, err := buildTraceRaster(ctx, rotated, pre)
		if err != nil {
			return nil, 0, nil, err
		}
		r.lum = tones.lum
	}
	return paths, pixel, sample, nil
}

// Follow the terminal tangent only through this pen's contiguous foreground.
// Stop at the first paper pixel or another centerline; never extrapolate from
// an adjacent pen. The one-pixel empty frame terminates every ray.
func penCap(end, inside point, id int, mask, skeleton []bool, w int, sx, sy float64) point {
	dx, dy := (end.x-inside.x)/sx, (inside.y-end.y)/sy
	scale := max(math.Abs(dx), math.Abs(dy))
	if scale == 0 {
		return end
	}
	dx, dy = dx/scale, dy/scale
	result := end
	for step := 1; step <= 32; step++ {
		x, y := int(math.Round(dx*float64(step))), int(math.Round(dy*float64(step)))
		next := id + y*w + x
		if !mask[next] || skeleton[next] {
			break
		}
		result = point{end.x + float64(x)*sx, end.y - float64(y)*sy}
	}
	return result
}
