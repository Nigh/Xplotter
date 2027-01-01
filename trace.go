package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"math/bits"
	"slices"
)

const traceMaxPixels = 32_000_000
const traceMaxSide = 1600
const traceMaxBytes = 128 << 20
const defaultMinStrokeMM = 0.5
const defaultHatchInsetMultiplier = 1.0
const minHatchInsetMultiplier = 0.5
const maxHatchInsetMultiplier = 2.0

func decodeTraceImage(src io.Reader) (image.Image, error) {
	if src == nil {
		return nil, errors.New("trace: nil image reader")
	}
	data, err := io.ReadAll(io.LimitReader(src, traceMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("trace: read image: %w", err)
	}
	if len(data) > traceMaxBytes {
		return nil, errors.New("trace: image file exceeds 128 MiB limit")
	}

	reader := bytes.NewReader(data)
	cfg, format, err := image.DecodeConfig(reader)
	if err != nil {
		return nil, fmt.Errorf("trace: inspect image: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > traceMaxPixels/cfg.Height {
		return nil, fmt.Errorf("trace: image dimensions %dx%d exceed limit", cfg.Width, cfg.Height)
	}
	img, decodedFormat, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("trace: decode %s image: %w", format, err)
	}
	if decodedFormat != format {
		return nil, fmt.Errorf("trace: image format changed during decode")
	}
	return img, nil
}

// Sample five pixels across the nib; keep enough pixels for small curves.
func traceSide(b image.Rectangle, opt traceOptions) int {
	side := max(b.Dx(), b.Dy())
	if opt.OriginalResolution {
		return side
	}
	opt = opt.withDefaults()
	target := max(opt.WidthMM, opt.HeightMM) * 5 / opt.PenWidthMM
	// Bound simultaneous gradient, Gaussian and path buffers on square images.
	limit := math.Sqrt(10_000_000 * float64(side) / float64(min(b.Dx(), b.Dy())))
	return min(side, int(min(4096, limit, max(384, math.Ceil(target)))))
}

func (r traceRaster) pixelScale() float64 {
	return max(1, float64(max(r.w, r.h)-2)/traceMaxSide)
}

type tracePixel struct{ r, g, b uint8 }
type traceRaster struct {
	w, h int
	pix  []tracePixel
	lum  []float64
}

func (opt traceOptions) hatchSpacingRange() (float64, float64) {
	lo, hi := opt.HatchSpacingMM, opt.HatchMaxSpacingMM
	if lo == 0 {
		lo = .8
	}
	if hi == 0 {
		hi = 4 * lo
	}
	return lo, hi
}

func (opt traceOptions) withDefaults() traceOptions {
	opt.Preprocess = opt.Preprocess.normalized()
	if opt.Pressure.Count == 0 {
		opt.Pressure.Count = 1
	}
	if opt.EdgeThreshold == 0 {
		opt.EdgeThreshold = 80
	}
	opt.HatchSpacingMM, opt.HatchMaxSpacingMM = opt.hatchSpacingRange()
	if opt.PenWidthMM == 0 {
		opt.PenWidthMM = 0.35
	}
	if opt.HatchInsetMultiplier == 0 {
		opt.HatchInsetMultiplier = defaultHatchInsetMultiplier
	}
	if opt.WhiteThreshold == 0 {
		opt.WhiteThreshold = 242
	}
	return opt
}

func (m traceMode) hasHatching() bool {
	return m == modeAnimeLineHatch || m == modeAnimeFlow || m == modeRealisticSketch
}

func validTraceMode(mode traceMode) bool {
	switch mode {
	case modeAnimeLineHatch, modeAnimeFlow, modeAnimeXDoG, modeAnimeSkeleton, modeRealisticSketch:
		return true
	default:
		return false
	}
}

func trace(ctx context.Context, src image.Image, opt traceOptions) ([][]point, error) {
	return traceWithContourCount(ctx, src, opt, nil)
}

func traceWithContourCount(ctx context.Context, src image.Image, opt traceOptions, contourCountOut *int) ([][]point, error) {
	return new(scaleCache).trace(ctx, src, opt, contourCountOut)
}

func (cache *scaleCache) trace(ctx context.Context, src image.Image, opt traceOptions, contourCountOut *int) ([][]point, error) {
	return cache.traceArtwork(ctx, src, opt, contourCountOut, nil)
}

type traceDetails struct {
	measure        bool
	inks           *inkRegions
	scene          *canvasScene // Original layers, before the composite's tone adjustments.
	histogram      hatchHistogram
	generate       func(context.Context, pressureTones) ([][]point, []int, []uint8, image.Image, error)
	vectorContours [][]point // Input for hatch clearance only; caller owns these paths.
	ids            []int
	levels         []uint8
	tones          pressureTones
	mask           image.Image
}

func (cache *scaleCache) traceArtwork(ctx context.Context, src image.Image, opt traceOptions, contourCountOut *int, details *traceDetails) ([][]point, error) {
	if src == nil {
		return nil, errors.New("trace: nil image")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > traceMaxPixels/h {
		return nil, fmt.Errorf("trace: image dimensions %dx%d exceed limit", w, h)
	}
	if opt.WidthMM <= 0 || opt.HeightMM <= 0 || !finiteTrace(opt.WidthMM) || !finiteTrace(opt.HeightMM) {
		return nil, errors.New("trace: image dimensions must be finite and positive")
	}
	if !validTraceMode(opt.Mode) {
		return nil, fmt.Errorf("trace: unsupported mode %q", opt.Mode)
	}
	if opt.EdgeThreshold < 0 || !finiteTrace(opt.EdgeThreshold) {
		return nil, errors.New("trace: edge threshold cannot be negative")
	}
	if opt.MinStrokeMM < 0 || !finiteTrace(opt.MinStrokeMM) {
		return nil, errors.New("trace: min stroke length cannot be negative")
	}
	opt = opt.withDefaults()
	if opt.HatchSpacingMM < 0 || opt.HatchMaxSpacingMM < opt.HatchSpacingMM || opt.PenWidthMM < 0 ||
		!finiteTrace(opt.HatchSpacingMM) || !finiteTrace(opt.HatchMaxSpacingMM) || !finiteTrace(opt.PenWidthMM) || !finiteTrace(opt.HatchAngleDeg) {
		return nil, errors.New("trace: invalid hatch spacing, angle, or pen width")
	}
	if opt.WhiteThreshold < 0 || opt.WhiteThreshold > 255 || !finiteTrace(opt.WhiteThreshold) {
		return nil, errors.New("trace: white threshold must be within 0..255")
	}

	minStroke := opt.MinStrokeMM
	if err := opt.Pressure.validate(); err != nil {
		return nil, err
	}
	if !finiteTrace(opt.HatchInsetMultiplier) || opt.HatchInsetMultiplier < minHatchInsetMultiplier || opt.HatchInsetMultiplier > maxHatchInsetMultiplier {
		return nil, errors.New("trace: hatch inset multiplier must be within 0.5..2")
	}

	scaled, err := cache.get(ctx, src, traceSide(b, opt), opt)
	if err != nil {
		return nil, err
	}
	r, err := buildTraceRaster(ctx, scaled, opt.Preprocess)
	if err != nil {
		return nil, err
	}

	var mask []bool
	join := 0.15
	switch opt.Mode {
	case modeAnimeSkeleton:
		mask, err = adaptiveSkeletonMask(ctx, r, opt.EdgeThreshold)
		join = 0.12
	case modeAnimeXDoG:
		mask, err = xdogMask(ctx, r, opt.EdgeThreshold)
	case modeAnimeLineHatch, modeAnimeFlow:
		mask, err = xdogResponse(ctx, r, opt.EdgeThreshold)
		if err == nil {
			for i, edge := range chromaEdgeMask(ctx, r, opt.EdgeThreshold) {
				if i&16383 == 0 && ctx.Err() != nil {
					return nil, ctx.Err()
				}
				mask[i] = mask[i] || edge
			}
		}
	case modeRealisticSketch:
		mask = sketchEdges(ctx, r, opt.EdgeThreshold, opt.WhiteThreshold)
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opt.Mode.hasHatching() {
		mask, err = cleanTraceMask(ctx, r, mask)
		if err != nil {
			return nil, err
		}
	}
	paths := tracePaths(ctx, mask, r.w, r.h, opt.WidthMM, opt.HeightMM)
	paths, err = assemblePolylines(ctx, paths, min(join, opt.PenWidthMM*.35), nil)
	if err != nil {
		return nil, err
	}
	pixel := max(opt.WidthMM/float64(r.w-2), opt.HeightMM/float64(r.h-2))
	paths, err = printableContours(ctx, paths, opt, pixel)
	if err != nil {
		return nil, err
	}
	var excluded []bool
	var classes []uint8
	if opt.Mode == modeAnimeFlow {
		opt.RegionAngle = "固定" // Per-pixel directions replace the per-island setting.
	}
	regional := opt.RegionAngle != "" && opt.RegionAngle != "固定"
	if regional || opt.ProtectText || opt.OverrideClass != 0 || opt.ShowClasses || opt.StrokeStyle != "" && opt.StrokeStyle != "原样" {
		paths, excluded, classes, err = classifyStrokes(ctx, r, opt, paths)
		if err != nil {
			return nil, err
		}
	}
	if opt.StrokeStyle != "自适应多线" {
		paths, err = expandContours(ctx, paths, opt)
		if err != nil {
			return nil, err
		}
	}
	contourCount := len(paths)
	hatching := opt.Mode.hasHatching() || opt.Hatch
	contours := paths
	if hatching && details != nil && len(details.vectorContours) != 0 {
		contours = append(contours, details.vectorContours...)
	}
	var hatch [][]point
	var ids []int
	var levels []uint8
	// Track islands before scheduling, even with a fixed angle. Ordering
	// must never change the set of strokes that make up the drawing.
	adaptive := opt.Adaptive && opt.Pressure.Count > 1
	measure := adaptive && details != nil && details.measure
	switch {
	case hatching && (opt.HSL != nil || measure):
		var scene *canvasScene
		if opt.HSL != nil && len(opt.HSL.ranges) > 0 {
			if details != nil {
				scene = details.scene
			}
			if scene == nil {
				scene = sceneFor([]artworkLayer{{src: src, pre: opt.Preprocess, w: opt.WidthMM, h: opt.HeightMM}})
			}
		}
		var histogram *hatchHistogram
		if measure {
			details.histogram = hatchHistogram{}
			histogram = &details.histogram
		} else if adaptive {
			histogram = new(hatchHistogram)
		}
		regions, prepErr := prepareHatchRegions(ctx, r, opt, contours, excluded, histogram, scene)
		if prepErr != nil {
			return nil, prepErr
		}
		if opt.HSL != nil && details != nil {
			details.inks = &inkRegions{rules: regions.rules}
			if opt.ShowClasses && opt.Pressure.Count > 1 {
				if excluded == nil {
					excluded = make([]bool, len(classes))
				}
				for i := range excluded {
					excluded[i] = len(regions.labels) == 0 || regions.labels[i] == 0
				}
			}
		}
		if measure {
			details.generate = func(ctx context.Context, tones pressureTones) ([][]point, []int, []uint8, image.Image, error) {
				resolved := opt
				resolved.Pressure = tones
				lines, ids, levels, err := regions.generate(ctx, r, resolved, contours)
				if err != nil {
					return nil, nil, nil, nil, err
				}
				lines, ids, levels = filterHatches(lines, ids, levels, minStroke)
				var mask image.Image
				if resolved.ShowClasses {
					mask = pressureClassBitmap(r, classes, excluded, resolved)
				}
				return lines, ids, levels, mask, ctx.Err()
			}
			if contourCountOut != nil {
				*contourCountOut = contourCount
			}
			return paths[:contourCount:contourCount], nil
		}
		if adaptive {
			opt.Pressure = histogram.tones(opt.Pressure)
		}
		hatch, ids, levels, err = regions.generate(ctx, r, opt, contours)
	case hatching && (opt.RegionAngle != "" || excluded != nil || opt.Pressure.Count > 1):
		hatch, ids, levels, err = regionHatches(ctx, r, &opt, contours, excluded)
	case opt.Mode == modeRealisticSketch:
		hatch = crossHatchPaths(ctx, r, opt, contours)
	case hatching:
		hatch = hatchPaths(ctx, r, opt, contours)
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if details != nil {
		details.tones = opt.Pressure
		if opt.ShowClasses {
			if hatching && opt.Pressure.Count > 1 {
				details.mask = pressureClassBitmap(r, classes, excluded, opt)
			} else {
				details.mask = classBitmap(r, classes)
			}
		}
	}
	hatch, ids, levels = filterHatches(hatch, ids, levels, minStroke)
	if details != nil {
		details.ids, details.levels = ids, levels
	}
	if contourCountOut != nil {
		*contourCountOut = contourCount
	}
	return append(paths, hatch...), nil
}

func filterHatches(hatch [][]point, ids []int, levels []uint8, minStroke float64) ([][]point, []int, []uint8) {
	if minStroke <= 0 {
		return hatch, ids, levels
	}
	n := 0
	for i, line := range hatch {
		if polylineLength(line) < minStroke {
			continue
		}
		hatch[n] = line
		if ids != nil {
			ids[n] = ids[i]
		}
		if levels != nil {
			levels[n] = levels[i]
		}
		n++
	}
	if ids != nil {
		ids = ids[:n]
	}
	if levels != nil {
		levels = levels[:n]
	}
	clear(hatch[n:])
	return hatch[:n], ids, levels
}

// Work in paper millimeters, before hatching so discarded edges leave no gaps.
func printableContours(ctx context.Context, paths [][]point, opt traceOptions, pixel float64) ([][]point, error) {
	pen := opt.PenWidthMM
	type stroke struct {
		points []point
		length float64
	}
	strokes := make([]stroke, 0, len(paths))
	for _, poly := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if samePoint(poly[0], poly[len(poly)-1]) {
			lo, hi := poly[0], poly[0]
			for _, p := range poly {
				lo.x, lo.y = min(lo.x, p.x), min(lo.y, p.y)
				hi.x, hi.y = max(hi.x, p.x), max(hi.y, p.y)
			}
			if math.Hypot(hi.x-lo.x, hi.y-lo.y) < pen {
				continue
			}
		}
		if pixel < pen {
			var err error
			poly, err = simplify(ctx, poly, min(pen*.14, pixel*.8))
			if err != nil {
				return nil, err
			}
		}
		if length := polylineLength(poly); length >= opt.MinStrokeMM {
			strokes = append(strokes, stroke{poly, length})
		}
	}
	kept := paths[:0]
	if len(strokes) < 2 || pixel >= pen {
		for _, s := range strokes {
			kept = append(kept, s.points)
		}
		return kept, nil
	}

	// Prefer long strokes. Index only accepted ink, never the current
	// contour itself: a tight bend must not erase its returning side.
	type sample struct{ p, dir point }
	type cell struct{ x, y int }
	radius := pen * .55
	grid := make(map[cell][]sample)
	slices.SortStableFunc(strokes, func(a, b stroke) int {
		if a.length > b.length {
			return -1
		}
		if a.length < b.length {
			return 1
		}
		return 0
	})
	covered := func(s sample) bool {
		x, y := int(s.p.x/radius), int(s.p.y/radius)
		for i := x - 1; i <= x+1; i++ {
			for j := y - 1; j <= y+1; j++ {
				for _, q := range grid[cell{i, j}] {
					dx, dy := s.p.x-q.p.x, s.p.y-q.p.y
					if dx*dx+dy*dy <= radius*radius && math.Abs(s.dir.x*q.dir.x+s.dir.y*q.dir.y) >= .94 {
						return true
					}
				}
			}
		}
		return false
	}
	var samples []sample
	type fragment struct {
		line       []point
		start, end int
	}
	var runs []fragment
	for _, stroke := range strokes {
		poly := stroke.points
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		samples = samples[:0]
		runs = runs[:0]
		var run []point
		start := 0
		split := false
		cut := false
		for i := 1; i < len(poly); i++ {
			a, b := poly[i-1], poly[i]
			dx, dy := b.x-a.x, b.y-a.y
			length := math.Hypot(dx, dy)
			if length == 0 {
				continue
			}
			dir := point{dx / length, dy / length}
			n := int(math.Ceil(length / (radius * .5)))
			for j := range n {
				t := (float64(j) + .5) / float64(n)
				s := sample{point{a.x + t*dx, a.y + t*dy}, dir}
				if covered(s) {
					if !cut {
						if !split {
							run = poly[:i:i]
							split = true
						}
						if j > 0 {
							u := float64(j) / float64(n)
							run = append(run, point{a.x + u*dx, a.y + u*dy})
						}
						if len(run) > 1 {
							runs = append(runs, fragment{run, start, len(samples)})
						}
						run = nil
					}
					cut = true
					continue
				}
				if cut {
					u := float64(j) / float64(n)
					start = len(samples)
					run = []point{{a.x + u*dx, a.y + u*dy}}
					cut = false
				}
				samples = append(samples, s)
				if split && j == n-1 {
					run = append(run, b)
				}
			}
		}
		if !split {
			run = poly
		}
		if len(run) > 1 {
			runs = append(runs, fragment{run, start, len(samples)})
		}
		index := func(f fragment) {
			for _, s := range samples[f.start:f.end] {
				k := cell{int(s.p.x / radius), int(s.p.y / radius)}
				grid[k] = append(grid[k], s)
			}
		}
		// A closed contour may have one printable run across its seam.
		if len(runs) > 1 {
			last := runs[len(runs)-1]
			if samePoint(last.line[len(last.line)-1], runs[0].line[0]) {
				runs[0].line = append(last.line, runs[0].line[1:]...)
				runs = runs[:len(runs)-1]
				if reachesLength(runs[0].line, opt.MinStrokeMM) {
					index(last)
				}
			}
		}
		for _, f := range runs {
			if !split || reachesLength(f.line, opt.MinStrokeMM) {
				kept = append(kept, f.line)
				index(f)
			}
		}
	}
	return kept, nil
}

func finiteTrace(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func otsu(hist *[256]int) float64 {
	var sum float64
	total := 0
	for i, n := range hist {
		sum += float64(i * n)
		total += n
	}
	leftN, leftSum, best, threshold := 0, 0.0, -1.0, 127
	for i, n := range hist {
		leftN += n
		if leftN == 0 {
			continue
		}
		rightN := total - leftN
		if rightN == 0 {
			break
		}
		leftSum += float64(i * n)
		d := leftSum/float64(leftN) - (sum-leftSum)/float64(rightN)
		score := float64(leftN) * float64(rightN) * d * d
		if score > best {
			best, threshold = score, i
		}
	}
	return float64(threshold)
}

// Each bit indicates a Guo-Hall deletion phase, with neighbors clockwise from north.
var thinPhases = func() (table [256]uint8) {
	for pattern := range table {
		var n [8]bool
		for k := range n {
			n[k] = pattern&(1<<k) != 0
		}
		transitions, left, right := 0, 0, 0
		for k := 0; k < 8; k += 2 {
			if !n[k] && (n[k+1] || n[(k+2)%8]) {
				transitions++
			}
			if n[(k+7)%8] || n[k] {
				left++
			}
			if n[k] || n[k+1] {
				right++
			}
		}
		if neighbors := min(left, right); transitions != 1 || neighbors < 2 || neighbors > 3 {
			continue
		}
		if !(n[6] && (n[4] || n[5] || !n[7])) {
			table[pattern] |= 1
		}
		if !(n[2] && (n[0] || n[1] || !n[3])) {
			table[pattern] |= 2
		}
	}
	return table
}()

func thin(ctx context.Context, m []bool, w, h int) error {
	return thinMask(ctx, m, w, h, &thinPhases)
}

func thinMask(ctx context.Context, m []bool, w, h int, phases *[256]uint8) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	offsets := [8]int{-w, 1 - w, 1, w + 1, w, w - 1, -1, -w - 1}
	// Only unqueued interior ink can be reactivated. Raster limits fit int32.
	idle := make([]bool, len(m))
	var active, remove []int32
	visit := func(i int, phase uint8) {
		var pattern uint8
		for k, offset := range offsets {
			if m[i+offset] {
				pattern |= 1 << k
			}
		}
		switch allowed := phases[pattern]; {
		case allowed&phase != 0:
			remove = append(remove, int32(i))
		case allowed != 0:
			// The other phase may delete this pixel even if no neighbor changes.
			active = append(active, int32(i))
		default:
			idle[i] = true
		}
	}
	for y := 1; y < h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		for i := y*w + 1; i < (y+1)*w-1; i++ {
			if !m[i] {
				continue
			}
			if m[i-w] && m[i+1] && m[i+w] && m[i-1] {
				idle[i] = true // No transitions until a neighbor disappears.
				continue
			}
			visit(i, 1)
		}
	}
	for phase := uint8(2); len(remove)+len(active) != 0; phase ^= 3 {
		// Commit a whole phase before inspecting any changed neighborhood.
		for k, index := range remove {
			if k&8191 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			m[index] = false
			for _, offset := range offsets {
				j := int(index) + offset
				if idle[j] {
					idle[j] = false
					active = append(active, int32(j))
				}
			}
		}
		remove = remove[:0]
		queue := active
		active = active[:0] // visit retains at most one entry per input.
		for k, index := range queue {
			if k&8191 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			visit(int(index), phase)
		}
	}
	return ctx.Err()
}

// Reuse the softened photo for shading. Keep the original white cutoff
// so smoothing cannot extend strokes into highlights.
func sketchEdges(ctx context.Context, r traceRaster, threshold, white float64) []bool {
	w, h := r.w, r.h
	pixels := make([]tracePixel, len(r.pix))
	// Keep three horizontal [1,2,1] rows. Round only after both passes.
	type rgb16 struct{ r, g, b uint16 }
	rows := make([]rgb16, 3*w)
	horizontal := func(y int, dst []rgb16) {
		row := r.pix[y*w : (y+1)*w]
		for x, p := range row {
			a, b := row[max(0, x-1)], row[min(w-1, x+1)]
			dst[x] = rgb16{uint16(a.r) + 2*uint16(p.r) + uint16(b.r), uint16(a.g) + 2*uint16(p.g) + uint16(b.g), uint16(a.b) + 2*uint16(p.b) + uint16(b.b)}
		}
	}
	top, mid, bot := rows[:w], rows[w:2*w], rows[2*w:]
	horizontal(0, mid)
	copy(top, mid)
	for y := range h {
		if y&31 == 0 && ctx.Err() != nil {
			return nil
		}
		horizontal(min(h-1, y+1), bot)
		for x, p := range mid {
			a, b := top[x], bot[x]
			red, green, blue := a.r+2*p.r+b.r, a.g+2*p.g+b.g, a.b+2*p.b+b.b
			i := y*w + x
			pixels[i] = tracePixel{uint8((red + 8) >> 4), uint8((green + 8) >> 4), uint8((blue + 8) >> 4)}
			if r.lum[i] < white {
				r.lum[i] = (.299*float64(red) + .587*float64(green) + .114*float64(blue)) / 16
			}
		}
		top, mid, bot = mid, bot, top
	}
	return rgbEdges(ctx, pixels, w, h, threshold)
}

// Keep chromatic boundaries even when the two sides have equal luminance.
func rgbEdges(ctx context.Context, pixels []tracePixel, w, h int, threshold float64) []bool {
	mag, gxAll, gyAll := make([]float64, w*h), make([]int16, w*h), make([]int16, w*h)
	for y := 1; y < h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil
		}
		for x := 1; x < w-1; x++ {
			i := y*w + x
			var gx, gy [3]int
			for dy := -1; dy <= 1; dy++ {
				row := i + dy*w
				for dx := -1; dx <= 1; dx++ {
					p := pixels[row+dx]
					wx, wy := dx*(2-dy*dy), dy*(2-dx*dx)
					gx[0] += int(p.r) * wx
					gx[1] += int(p.g) * wx
					gx[2] += int(p.b) * wx
					gy[0] += int(p.r) * wy
					gy[1] += int(p.g) * wy
					gy[2] += int(p.b) * wy
				}
			}
			total, strongest := 0, 0
			for c := range gx {
				strength := gx[c]*gx[c] + gy[c]*gy[c]
				total += strength
				if strength > strongest {
					strongest = strength
					gxAll[i], gyAll[i] = int16(gx[c]), int16(gy[c])
				}
			}
			mag[i] = math.Sqrt(float64(total)/3) / 4
		}
	}
	return gradientEdges(ctx, w, h, mag, gxAll, gyAll, threshold, true)
}

// Compare along the gradient in image coordinates (+y down). Break ties
// on one side so a flat two-pixel ridge produces a single stroke.
func gradientEdges(ctx context.Context, w, h int, mag []float64, gx, gy []int16, threshold float64, adaptive bool) []bool {
	nms := make([]float64, w*h)
	var hist [256]int
	count := 0
	for y := 1; y < h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil
		}
		for x := 1; x < w-1; x++ {
			i := y*w + x
			v := mag[i]
			if v == 0 {
				continue
			}
			dx, dy := math.Abs(float64(gx[i])), math.Abs(float64(gy[i]))
			a, b := 1, w
			if dy > dx {
				dx, dy, a, b = dy, dx, b, a
			}
			if (gx[i] < 0) != (gy[i] < 0) {
				b = -b
			}
			t := dy / dx
			if v > mag[i-a]*(1-t)+mag[i-a-b]*t && v >= mag[i+a]*(1-t)+mag[i+a+b]*t {
				nms[i] = v
				if adaptive && v >= 4 && x > 2 && y > 2 && x < w-3 && y < h-3 {
					hist[min(255, int(v))]++
					count++
				}
			}
		}
	}
	high := threshold
	if adaptive {
		// Ignore the padded frame. Scale the slider against the upper
		// quartile of local maxima, with a floor for compression noise.
		target := (3*count + 3) / 4
		for v, n := range hist {
			target -= n
			if target <= 0 {
				high = threshold / 80 * max(9, min(36, float64(v)*.72))
				break
			}
		}
	}
	low := high * 0.45
	mask, queue := make([]bool, w*h), make([]int, 0)
	for i, v := range nms {
		if i&8191 == 0 && ctx.Err() != nil {
			return nil
		}
		if v >= high {
			mask[i] = true
			queue = append(queue, i)
		}
	}
	for head := 0; head < len(queue); head++ {
		if head&4095 == 0 && ctx.Err() != nil {
			return nil
		}
		i := queue[head]
		x, y := i%w, i/w
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				xx, yy := x+dx, y+dy
				if xx < 1 || yy < 1 || xx >= w-1 || yy >= h-1 {
					continue
				}
				j := yy*w + xx
				if !mask[j] && nms[j] >= low {
					mask[j] = true
					queue = append(queue, j)
				}
			}
		}
	}
	return mask
}

func tracePaths(ctx context.Context, mask []bool, w, h int, widthMM, heightMM float64) [][]point {
	return traceSkeleton(ctx, mask, w, h, widthMM, heightMM, nil)
}

func traceSkeleton(ctx context.Context, mask []bool, w, h int, widthMM, heightMM float64, junctions penJunctions) [][]point {
	// Each bit is an unvisited neighbor. Opposite directions sum to 7.
	offset := [8]int{-w - 1, -w, -w + 1, -1, 1, w - 1, w, w + 1}
	edges := make([]uint8, len(mask))
	var ends []int
	for i, on := range mask {
		if i&8191 == 0 && ctx.Err() != nil {
			return nil
		}
		if !on {
			continue
		}
		x := i % w
		for d := 4; d < 8; d++ {
			j := i + offset[d]
			if j >= len(mask) || (d == 5 && x == 0) || ((d == 4 || d == 7) && x == w-1) || !mask[j] {
				continue
			}
			if (d == 5 || d == 7) && (mask[i+w] || mask[j-w]) {
				continue
			}
			edges[i] |= 1 << d
			edges[j] |= 1 << (7 - d)
		}
		if bits.OnesCount8(edges[i]) == 1 {
			ends = append(ends, i)
		}
	}
	if junctions != nil {
		junctions.pair(ctx, edges, offset, w)
	}
	var paths [][]point
	pointAt := func(i int) point {
		// Pixel centers match the bitmap and bilinear hatch sampling.
		x, y := float64(i%w)-.5, float64(i/w)-.5
		x = max(0, min(float64(w-2), x))
		y = max(0, min(float64(h-2), y))
		return point{x * widthMM / float64(w-2), heightMM - y*heightMM/float64(h-2)}
	}
	var ids []int
	walk := func(start, d int) {
		ids = append(ids[:0], start)
		cur := start
		for {
			if len(ids)&4095 == 0 && ctx.Err() != nil {
				return
			}
			edges[cur] &^= 1 << d
			cur += offset[d]
			edges[cur] &^= 1 << (7 - d)
			ids = append(ids, cur)
			available := edges[cur]
			if available == 0 {
				break
			}
			if turn, ok := junctions[cur]; ok {
				ids[len(ids)-1] = ^cur
				d = int(turn[7-d])
				if available&(1<<d) == 0 {
					break
				}
				continue
			}
			if available&(available-1) == 0 {
				d = bits.TrailingZeros8(available)
				continue
			}
			// On an eight-connected grid only straight or ±45° turns
			// have positive dot product. Don't guess between equal turns.
			ids[len(ids)-1] = ^cur
			if available&(1<<d) != 0 {
				continue
			}
			prev := cur - offset[d]
			dx, dy := cur%w-prev%w, cur/w-prev/w
			next := -1
			for available != 0 {
				k := bits.TrailingZeros8(available)
				available &= available - 1
				j := cur + offset[k]
				if dx*(j%w-cur%w)+dy*(j/w-cur/w) > 0 {
					if next >= 0 {
						next = -1
						break
					}
					next = k
				}
			}
			if next < 0 {
				break
			}
			d = next
		}
		p := make([]point, len(ids))
		for j, id := range ids {
			if id < 0 {
				id = ^id
			}
			p[j] = pointAt(id)
		}
		// Smooth pixel stairs, not corners or junctions. Use original
		// neighbors on both sides to avoid drift along the stroke.
		prevPoint := p[0]
		for j := 1; j+1 < len(p); j++ {
			curPoint, nextPoint := p[j], p[j+1]
			ax, ay := curPoint.x-prevPoint.x, curPoint.y-prevPoint.y
			bx, by := nextPoint.x-curPoint.x, nextPoint.y-curPoint.y
			if ids[j] >= 0 && ax*bx+ay*by > 0 {
				p[j] = point{curPoint.x + (bx-ax)*.25, curPoint.y + (by-ay)*.25}
			}
			prevPoint = curPoint
		}
		paths = append(paths, p)
	}
	for _, i := range ends {
		if ctx.Err() != nil {
			return paths
		}
		if edges[i] != 0 {
			walk(i, bits.TrailingZeros8(edges[i]))
		}
	}
	// A trail can start and end at junctions. Take free arms first so
	// the remaining cycles can start at any pixel without being split.
	if len(junctions) != 0 {
		for i, e := range edges {
			if i&8191 == 0 && ctx.Err() != nil {
				return nil
			}
			if e == 0 {
				continue
			}
			if turn, ok := junctions[i]; ok {
				for e = edges[i]; e != 0; e &= e - 1 {
					d := bits.TrailingZeros8(e)
					if turn[d] == 8 && edges[i]&(1<<d) != 0 {
						walk(i, d)
					}
				}
			}
		}
	}
	for i := range edges {
		for edges[i] != 0 {
			if ctx.Err() != nil {
				return paths
			}
			walk(i, bits.TrailingZeros8(edges[i]))
		}
	}
	return paths
}

func sampleLumBilinear(r traceRaster, px, py float64) float64 {
	cw, ch := r.w-2, r.h-2
	fx := max(1.0, min(float64(cw), px+0.5))
	fy := max(1.0, min(float64(ch), py+0.5))
	x0, y0 := int(fx), int(fy)
	x1, y1 := min(cw, x0+1), min(ch, y0+1)
	tx, ty := fx-float64(x0), fy-float64(y0)
	v00 := r.lum[y0*r.w+x0]
	v10 := r.lum[y0*r.w+x1]
	v01 := r.lum[y1*r.w+x0]
	v11 := r.lum[y1*r.w+x1]
	return (v00*(1-tx)+v10*tx)*(1-ty) + (v01*(1-tx)+v11*tx)*ty
}

func scanDirectionalHatch(ctx context.Context, r traceRaster, opt traceOptions, spacingMM, angleDeg, stepMM float64, thresholds []float64, clearanceMask hatchMask, regions *hatchRegions) [][]point {
	widthMM, heightMM, white := opt.WidthMM, opt.HeightMM, opt.WhiteThreshold
	if spacingMM <= 0 || widthMM <= 0 || heightMM <= 0 || r.w <= 2 || r.h <= 2 {
		return nil
	}
	uy, ux := math.Sincos(angleDeg * math.Pi / 180) // image coordinates, +y down
	nx, ny := -uy, ux
	sx, sy := float64(r.w-2)/widthMM, float64(r.h-2)/heightMM
	inset := opt.PenWidthMM * opt.HatchInsetMultiplier
	if regions != nil {
		// Never skip a whole pixel of paper or protected ink between samples.
		stepMM = min(stepMM, .75*widthMM/(float64(r.w-2)*math.Abs(ux)), .75*heightMM/(float64(r.h-2)*math.Abs(uy)))
	}

	// Project 4 corners of [0, widthMM] x [0, heightMM] onto u and n axes.
	corners := [4][2]float64{{0, 0}, {widthMM, 0}, {widthMM, heightMM}, {0, heightMM}}
	minU, maxU := math.Inf(1), math.Inf(-1)
	minN, maxN := math.Inf(1), math.Inf(-1)
	for _, c := range corners {
		u := c[0]*ux + c[1]*uy
		n := c[0]*nx + c[1]*ny
		minU, maxU = math.Min(minU, u), math.Max(maxU, u)
		minN, maxN = math.Min(minN, n), math.Max(maxN, n)
	}

	lineCount := int(math.Ceil((maxN - minN) / spacingMM))
	out := make([][]point, 0)
	emit := func(id int32, line []point, level uint8) {
		if regions == nil {
			out = append(out, line)
		} else {
			regions.store(id, line, level)
		}
	}
	var short []shortHatch
	project := func(p point) float64 { return p.x*ux - p.y*uy }
	collect := func(id int32, line []point, level uint8) {
		if opt.MinStrokeMM > 0 {
			a, b := project(line[0]), project(line[len(line)-1])
			if length := math.Abs(b - a); length > 1e-7 && length < opt.MinStrokeMM {
				if gray, ok := hatchMean(r, opt, line[0], line[1], clearanceMask, regions, id); ok {
					short = append(short, shortHatch{line: line, id: id, level: level, gray: gray, lo: min(a, b), hi: max(a, b)})
					return
				}
			}
		}
		emit(id, line, level)
	}
	var rowStart int
	var changes []pressureBreak
	var samples []uint8
	for lineIdx := 0; lineIdx <= lineCount; lineIdx++ {
		if lineIdx&63 == 0 && ctx.Err() != nil {
			return out
		}
		prevStart := rowStart
		rowStart = len(short)
		nVal := minN + float64(lineIdx)*spacingMM
		// Clip line p(u) = (u*ux + nVal*nx, u*uy + nVal*ny) against [0, widthMM] x [0, heightMM].
		u0, u1 := minU, maxU
		clipAxis := func(origin, dir, limit float64) bool {
			if math.Abs(dir) < 1e-9 {
				return origin >= 0 && origin <= limit
			}
			a := (0 - origin) / dir
			b := (limit - origin) / dir
			if a > b {
				a, b = b, a
			}
			u0 = math.Max(u0, a)
			u1 = math.Min(u1, b)
			return u0 <= u1
		}
		if !clipAxis(nVal*nx, ux, widthMM) || !clipAxis(nVal*ny, uy, heightMM) {
			continue
		}
		span := u1 - u0
		if span <= 1e-6 {
			continue
		}
		steps := max(1, int(math.Ceil(span/stepMM)))
		step := span / float64(steps)
		threshold := thresholds[lineIdx%len(thresholds)]
		dx, dy := ux, uy
		if lineIdx&1 != 0 {
			u0, dx, dy = u1, -dx, -dy
		}
		x0, y0 := u0*ux+nVal*nx, u0*uy+nVal*ny
		px0, py0, pxStep, pyStep := x0*sx, y0*sy, dx*sx, dy*sy
		at := func(s float64) point {
			return point{max(0, min(widthMM, x0+s*dx)), heightMM - max(0, min(heightMM, y0+s*dy))}
		}
		// Work in distances along the line. Only emitted endpoints need paper
		// coordinates, and pressure changes stay fixed when the ends move.
		var start, first float64
		var id int32
		var level uint8
		running := false
		flush := func(end float64) {
			if !running {
				return
			}
			running = false
			lo, hi := start+inset, end-inset
			if len(samples) != 0 {
				regions.histogram.record(samples, step, lo-first, hi-first, opt.MinStrokeMM)
				samples = samples[:0]
			} else if hi > lo {
				if len(changes) == 0 {
					collect(id, []point{at(lo), at(hi)}, level)
				} else {
					// Keep shared pressure boundaries fixed on printable rows.
					if hi-lo >= opt.MinStrokeMM {
						collectPressureBands(id, lo, hi, at, changes, level, emit)
					} else {
						collectPressureBands(id, lo, hi, at, changes, level, collect)
					}
				}
			}
			changes = changes[:0]
		}
		// A true luminance crossing can lie between samples. Never extend it
		// into a white pixel, even if bilinear filtering darkened that pixel.
		cross := func(s, sign float64, inside, outside int, lum, other float64) float64 {
			d := step
			if r.lum[outside] >= white {
				px, py := px0+s*pxStep, py0+s*pyStep
				vx, vy := sign*pxStep, sign*pyStep
				other = sampleLumBilinear(r, px+step*vx, py+step*vy)
				clip := func(from, to int, p, v float64) {
					if to > from {
						d = min(d, (float64(from)-p)/v)
					} else if to < from {
						d = min(d, (float64(from-1)-p)/v)
					}
				}
				clip(inside%r.w, outside%r.w, px, vx)
				clip(inside/r.w, outside/r.w, py, vy)
			}
			if other >= threshold {
				d = min(d, step*(threshold-lum)/(other-lum))
			}
			return s + sign*max(0, d)
		}
		previous := -1
		var prevLum float64
		for k := 0; k <= steps; k++ {
			if k&4095 == 0 && ctx.Err() != nil {
				return out
			}
			// Indexed DDA avoids cumulative drift at pixel boundaries.
			s := float64(k) * step
			px, py := px0+s*pxStep, py0+s*pyStep
			index := hatchPixelAt(r, px, py)
			paper := r.lum[index] >= white
			if clearanceMask.at(index) || regions != nil && !paper && !regions.active(index) {
				flush(s - step)
				previous = -1
				continue
			}
			if paper {
				if running {
					flush(cross(s-step, 1, previous, index, prevLum, 255))
				}
				previous = index
				continue
			}
			lum := sampleLumBilinear(r, px, py)
			if previous >= 0 && previous != index && r.lum[previous] < white &&
				(regions != nil && !regions.connected(previous, index, r.w, clearanceMask) ||
					regions == nil && hatchColorsDiffer(r.pix[previous], r.pix[index])) {
				flush(s - step)
				previous = -1
			}
			if lum >= threshold {
				if running {
					flush(cross(s-step, 1, previous, index, prevLum, lum))
				}
			} else {
				if !running {
					start, first = s, s
					if previous >= 0 {
						start = cross(s, -1, index, previous, lum, prevLum)
					}
					if regions != nil {
						id = regions.labels[index]
					}
				}
				if regions != nil && regions.histogram != nil {
					samples = append(samples, uint8(min(254, int(lum+.5))))
				} else if regions != nil && opt.Pressure.Count > 1 {
					next := opt.Pressure.level(lum)
					if running && next != level {
						changes = append(changes, pressureBreak{s - .5*step, level})
					}
					level = next
				}
				running = true
			}
			previous, prevLum = index, lum
		}
		flush(span)
		if len(short) > rowStart {
			if lineIdx&1 != 0 {
				slices.Reverse(short[rowStart:])
			}
			matchHatchRows(short, prevStart, rowStart)
		}
	}
	for i := range short {
		if i&255 == 0 && ctx.Err() != nil {
			return out
		}
		if first := &short[i]; first.line != nil {
			first.line = first.join(short, spacingMM, project, r, opt, clearanceMask, regions)
		}
	}
	for i := range short {
		first := &short[i]
		if first.line == nil {
			continue
		}
		if len(first.line) == 2 && first.next != 0 {
			last := &short[first.next]
			if len(last.line) == 2 {
				first.pair(last, spacingMM, point{nx, -ny}, project, r, opt, clearanceMask, regions)
			}
		}
		emit(first.id, first.line, first.level)
	}
	return out
}

func hatchPixelIndex(r traceRaster, xMM, yMM, widthMM, heightMM float64) int {
	return hatchPixelAt(r, xMM/widthMM*float64(r.w-2), yMM/heightMM*float64(r.h-2))
}

func hatchPixelAt(r traceRaster, px, py float64) int {
	return (min(r.h-3, max(0, int(py)))+1)*r.w + min(r.w-3, max(0, int(px))) + 1
}

// One bit per pixel per distinct clearance direction, shared by pressure scans.
type hatchMask []uint64

func newHatchMask(n int) hatchMask { return make(hatchMask, (n+63)/64) }

func (m hatchMask) at(i int) bool { return m != nil && m[i>>6]&(1<<(i&63)) != 0 }

func (m hatchMask) set(i int) { m[i>>6] |= 1 << (i & 63) }

// ponytail: ignore opponent-color deltas below 16 levels; expose threshold only if real inputs need softer boundaries.
func hatchColorsDiffer(a, b tracePixel) bool {
	dr := (int(a.r) - int(a.g)) - (int(b.r) - int(b.g))
	dg := (int(a.g) - int(a.b)) - (int(b.g) - int(b.b))
	db := (int(a.b) - int(a.r)) - (int(b.b) - int(b.r))
	return dr*dr+dg*dg+db*db > 3*16*16
}

func hatchContourClearanceMask(ctx context.Context, r traceRaster, contours [][]point, widthMM, heightMM, angleDeg, clearanceMM float64) hatchMask {
	cw, ch := r.w-2, r.h-2
	if len(contours) == 0 || cw <= 0 || ch <= 0 || widthMM <= 0 || heightMM <= 0 || clearanceMM <= 0 {
		return nil
	}
	const aligned2 = (2 + math.Sqrt2) / 4 // cos²(π/8), either direction
	uy, ux := math.Sincos(-angleDeg * math.Pi / 180)
	sx, sy := float64(cw)/widthMM, float64(ch)/heightMM
	var source hatchMask
	for pathIndex, poly := range contours {
		if pathIndex&127 == 0 && ctx.Err() != nil {
			return nil
		}
		for i := 1; i < len(poly); i++ {
			if i&4095 == 0 && ctx.Err() != nil {
				return nil
			}
			a, b := poly[i-1], poly[i]
			dx, dy := b.x-a.x, b.y-a.y
			dot, length2 := dx*ux+dy*uy, dx*dx+dy*dy
			if length2 <= 1e-24 || dot*dot < aligned2*length2 {
				continue
			}
			if source == nil {
				source = newHatchMask(r.w * r.h)
			}
			x0, y0 := a.x*sx, (heightMM-a.y)*sy
			dx, dy = dx*sx, -dy*sy
			steps := max(1, int(math.Ceil(max(math.Abs(dx), math.Abs(dy)))))
			dx, dy = dx/float64(steps), dy/float64(steps)
			for k := 0; k <= steps; k++ {
				if k&4095 == 4095 && ctx.Err() != nil {
					return nil
				}
				source.set(hatchPixelAt(r, x0+float64(k)*dx, y0+float64(k)*dy))
			}
		}
	}
	if source == nil || clearanceMM*max(sx, sy) < 1 {
		return source
	}
	return dilateHatchMask(ctx, source, r.w, r.h, clearanceMM*sx, clearanceMM*sy)
}

// Each vertical sweep only needs the nearest source in each column. Its
// disk covers all earlier disks in that column on this row. Union the
// horizontal intervals in linear time, even for a pen wider than the image.
func dilateHatchMask(ctx context.Context, source hatchMask, width, height int, rx, ry float64) hatchMask {
	reach := make([]int, 1+int(min(float64(height-1), ry)))
	for dy := range reach {
		t := float64(dy) / ry
		reach[dy] = int(min(float64(width-1), rx*math.Sqrt(max(0, 1-t*t))+1e-9))
	}
	result := newHatchMask(width * height)
	age, ends := make([]int, width), make([]int, width)
	for _, step := range [...]int{1, -1} {
		for x := range age {
			age[x] = len(reach)
		}
		for row := range height {
			if row&31 == 0 && ctx.Err() != nil {
				return nil
			}
			base := row * width
			if step < 0 {
				base = (height - 1 - row) * width
			}
			for x := range age {
				if source.at(base + x) {
					age[x] = 0
				} else {
					age[x]++
				}
				if age[x] < len(reach) {
					d := reach[age[x]]
					start := max(0, x-d)
					ends[start] = max(ends[start], x+d+1)
				}
			}
			until := 0
			for x, end := range ends {
				until = max(until, end)
				ends[x] = 0
				if x < until {
					result.set(base + x)
				}
			}
		}
	}
	return result
}

func hatchPaths(ctx context.Context, r traceRaster, opt traceOptions, contours [][]point) [][]point {
	return scanHatches(ctx, r, opt, contours, false, nil)
}

func crossHatchPaths(ctx context.Context, r traceRaster, opt traceOptions, contours [][]point) [][]point {
	return scanHatches(ctx, r, opt, contours, true, nil)
}

// Each midpoint belongs to one gap in the bisection tree. Parents are
// always longer than children, so sorting the splits gives the same order
// as repeatedly bisecting the leftmost longest remaining gap.
func hatchCutoffs(n int, cutoff func(rank, n int) float64) []float64 {
	type split struct{ row, gap int }
	splits := make([]split, 0, n-1)
	var divide func(int, int)
	divide = func(lo, hi int) {
		if hi-lo > 1 {
			mid := lo + (hi-lo)/2
			splits = append(splits, split{mid, hi - lo})
			divide(lo, mid)
			divide(mid, hi)
		}
	}
	divide(0, n)
	slices.SortFunc(splits, func(a, b split) int {
		if a.gap != b.gap {
			return b.gap - a.gap
		}
		return a.row - b.row
	})
	thresholds := make([]float64, n)
	thresholds[0] = cutoff(0, n)
	for i, s := range splits {
		thresholds[s.row] = cutoff(i+1, n)
	}
	return thresholds
}

func scanHatches(ctx context.Context, r traceRaster, opt traceOptions, contours [][]point, sketch bool, regions *hatchRegions) [][]point {
	lo, hi := opt.hatchSpacingRange()
	if lo <= 0 || hi < lo || !finiteTrace(lo) || !finiteTrace(hi) {
		return nil
	}
	lo, hi = max(lo, opt.PenWidthMM), max(hi, opt.PenWidthMM)
	if ctx.Err() != nil {
		return nil
	}
	stepMM := min(0.35, min(opt.WidthMM/float64(r.w-2), opt.HeightMM/float64(r.h-2))*.75)
	if sketch {
		stepMM = max(.15, stepMM)
	} else {
		stepMM = max(.12, stepMM)
	}
	white := opt.WhiteThreshold
	var all [][]point
	scan := func(offset, pitch float64, cutoff func(rank, n int) float64) {
		angle := opt.HatchAngleDeg + offset
		if regions != nil {
			angle += float64(regions.offset)
		}
		spacing := min(hi, max(lo, lo*pitch))
		sin, cos := math.Sincos(angle * math.Pi / 180)
		extent := opt.WidthMM*math.Abs(sin) + opt.HeightMM*math.Abs(cos)
		n := int(min(math.Floor(hi/spacing), math.Ceil(extent/spacing)+1))
		thresholds := hatchCutoffs(n, cutoff)
		var clearance hatchMask
		var cached bool
		axis := math.Mod(angle, 180)
		if axis < 0 {
			axis += 180
		}
		if regions != nil {
			clearance, cached = regions.clearance[axis]
		}
		if !cached {
			clearance = hatchContourClearanceMask(ctx, r, contours, opt.WidthMM, opt.HeightMM, axis, opt.PenWidthMM)
			// Generation may run concurrently; only measurement writes the cache.
			if regions != nil && regions.histogram != nil && regions.clearance != nil {
				regions.clearance[axis] = clearance
			}
		}
		lines := scanDirectionalHatch(ctx, r, opt, spacing, angle, stepMM, thresholds, clearance, regions)
		if len(all) == 0 {
			all = lines
		} else {
			all = append(all, lines...)
		}
	}
	if !sketch {
		scan(0, 1, func(rank, n int) float64 {
			switch {
			case rank == 0:
				return white
			case rank < (n+1)/2:
				return white * .76
			case rank < (3*n+3)/4:
				return white * .58
			default:
				return white * .42
			}
		})
		if opt.CrossHatch {
			scan(-90, 1.2, func(int, int) float64 { return white * .36 })
		}
		return all
	}

	for _, pass := range []struct{ offset, pitch, start, end float64 }{
		{0, 1, 0, .65},
		{-90, 1.15, .28, .92},
		{-45, 1.35, .67, 1},
	} {
		scan(pass.offset, pass.pitch, func(rank, n int) float64 {
			// rank < ceil(n * coverage) iff coverage > rank/n.
			return white * (1 - pass.start - (pass.end-pass.start)*float64(rank)/float64(n))
		})
	}
	return all
}
