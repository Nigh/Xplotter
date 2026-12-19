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
	opt = opt.withDefaults()
	side := max(b.Dx(), b.Dy())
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

func (opt traceOptions) withDefaults() traceOptions {
	opt.Preprocess = opt.Preprocess.normalized()
	if opt.EdgeThreshold == 0 {
		opt.EdgeThreshold = 80
	}
	if opt.HatchSpacingMM == 0 {
		opt.HatchSpacingMM = 0.8
	}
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

func validTraceMode(mode traceMode) bool {
	switch mode {
	case modeAnimeLineHatch, modeAnimeXDoG, modeAnimeSkeleton, modeRealisticSketch:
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
	ids  []int
	mask image.Image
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
	if opt.HatchSpacingMM < 0 || opt.PenWidthMM < 0 || !finiteTrace(opt.HatchSpacingMM) || !finiteTrace(opt.PenWidthMM) || !finiteTrace(opt.HatchAngleDeg) {
		return nil, errors.New("trace: invalid hatch spacing, angle, or pen width")
	}
	if opt.WhiteThreshold < 0 || opt.WhiteThreshold > 255 || !finiteTrace(opt.WhiteThreshold) {
		return nil, errors.New("trace: white threshold must be within 0..255")
	}

	minStroke := opt.MinStrokeMM
	opt = opt.withDefaults()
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
	case modeAnimeXDoG, modeAnimeLineHatch:
		mask, err = xdogMask(ctx, r, opt.EdgeThreshold)
		if err == nil && opt.Mode == modeAnimeLineHatch {
			for i, edge := range chromaEdgeMask(ctx, r, opt.EdgeThreshold) {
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
	if opt.Mode == modeAnimeLineHatch || opt.Mode == modeRealisticSketch {
		if err := removeSmallMaskComponents(ctx, mask, r.w, r.h, int(math.Round(4*r.pixelScale()))); err != nil {
			return nil, err
		}
		if err := thin(ctx, mask, r.w, r.h); err != nil {
			return nil, err
		}
	}
	paths := tracePaths(ctx, mask, r.w, r.h, opt.WidthMM, opt.HeightMM)
	paths, err = assemblePolylines(ctx, paths, min(join, opt.PenWidthMM*.35))
	if err != nil {
		return nil, err
	}
	pixel := max(opt.WidthMM/float64(r.w-2), opt.HeightMM/float64(r.h-2))
	paths, err = printableContours(ctx, paths, opt, pixel)
	if err != nil {
		return nil, err
	}
	var excluded []bool
	regional := opt.RegionAngle != "" && opt.RegionAngle != "固定"
	if regional || opt.ProtectText || opt.OverrideClass != 0 || opt.ShowClasses || opt.StrokeStyle != "" && opt.StrokeStyle != "原样" {
		var classes []uint8
		paths, excluded, classes, err = classifyStrokes(ctx, r, opt, paths)
		if err != nil {
			return nil, err
		}
		if opt.ShowClasses && details != nil {
			details.mask = classBitmap(r, classes)
		}
	}
	if opt.StrokeStyle != "自适应多线" {
		paths, err = expandContours(ctx, paths, opt)
		if err != nil {
			return nil, err
		}
	}
	contourCount := len(paths)
	var hatch [][]point
	var ids []int
	// Track islands before scheduling, even with a fixed angle. Ordering
	// must never change the set of strokes that make up the drawing.
	if (opt.RegionAngle != "" || excluded != nil) && (opt.Mode == modeRealisticSketch || opt.Mode == modeAnimeLineHatch || opt.Hatch) {
		hatch, ids, err = regionHatches(ctx, r, opt, paths, excluded)
		if err != nil {
			return nil, err
		}
	} else if opt.Mode == modeRealisticSketch {
		hatch = crossHatchPaths(ctx, r, opt, paths)
	} else if opt.Mode == modeAnimeLineHatch || opt.Hatch {
		hatch = hatchPaths(ctx, r, opt, paths)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for i, line := range hatch {
		if minStroke > 0 && polylineLength(line) < minStroke {
			continue
		}
		paths = append(paths, line)
		if details != nil && len(ids) > 0 {
			details.ids = append(details.ids, ids[i])
		}
	}
	if contourCountOut != nil {
		*contourCountOut = contourCount
	}
	return paths, nil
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
	var samples []sample
	for _, stroke := range strokes {
		poly := stroke.points
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		samples = samples[:0]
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
				samples = append(samples, sample{point{a.x + t*dx, a.y + t*dy}, dir})
			}
		}
		covered := 0
	lookup:
		for _, s := range samples {
			x, y := int(s.p.x/radius), int(s.p.y/radius)
			for i := x - 1; i <= x+1; i++ {
				for j := y - 1; j <= y+1; j++ {
					for _, q := range grid[cell{i, j}] {
						dx, dy := s.p.x-q.p.x, s.p.y-q.p.y
						if dx*dx+dy*dy <= radius*radius && math.Abs(s.dir.x*q.dir.x+s.dir.y*q.dir.y) >= .94 {
							covered++
							continue lookup
						}
					}
				}
			}
		}
		if covered*10 >= len(samples)*9 {
			continue
		}
		kept = append(kept, poly)
		for _, s := range samples {
			k := cell{int(s.p.x / radius), int(s.p.y / radius)}
			grid[k] = append(grid[k], s)
		}
	}
	return kept, nil
}

func finiteTrace(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func otsu(v []float64) float64 {
	var hist [256]int
	for _, x := range v {
		hist[min(255, max(0, int(x)))]++
	}
	var sum float64
	for i, n := range hist {
		sum += float64(i * n)
	}
	total, leftN, leftSum, best, threshold := len(v), 0, 0.0, -1.0, 127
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

func thin(ctx context.Context, m []bool, w, h int) error {
	changed := true
	remove := make([]int, 0)
	for changed {
		changed = false
		for phase := 0; phase < 2; phase++ {
			remove = remove[:0]
			for y := 1; y < h-1; y++ {
				if y&31 == 0 {
					if err := ctx.Err(); err != nil {
						return err
					}
				}
				for x := 1; x < w-1; x++ {
					i := y*w + x
					if !m[i] {
						continue
					}
					n := [8]bool{m[i-w], m[i-w+1], m[i+1], m[i+w+1], m[i+w], m[i+w-1], m[i-1], m[i-w-1]}
					// Guo-Hall counts connected neighbor pairs. Opposite
					// sides of a two-pixel diagonal must not vanish together.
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
					if phase == 0 && n[6] && (n[4] || n[5] || !n[7]) ||
						phase == 1 && n[2] && (n[0] || n[1] || !n[3]) {
						continue
					}
					remove = append(remove, i)
				}
			}
			for _, i := range remove {
				m[i] = false
				changed = true
			}
		}
	}
	return ctx.Err()
}

// Reuse the softened photo for shading. Keep the original white cutoff
// so smoothing cannot extend strokes into highlights.
func sketchEdges(ctx context.Context, r traceRaster, threshold, white float64) []bool {
	w, h := r.w, r.h
	pixels := make([]tracePixel, len(r.pix))
	k := [3]float64{.25, .5, .25}
	for y := 0; y < h; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil
		}
		for x := 0; x < w; x++ {
			var rgb [3]float64
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					xx, yy := min(w-1, max(0, x+dx)), min(h-1, max(0, y+dy))
					p := r.pix[yy*w+xx]
					weight := k[dx+1] * k[dy+1]
					rgb[0] += float64(p.r) * weight
					rgb[1] += float64(p.g) * weight
					rgb[2] += float64(p.b) * weight
				}
			}
			i := y*w + x
			pixels[i] = tracePixel{uint8(rgb[0] + .5), uint8(rgb[1] + .5), uint8(rgb[2] + .5)}
			if r.lum[i] < white {
				r.lum[i] = .299*rgb[0] + .587*rgb[1] + .114*rgb[2]
			}
		}
	}
	mag, gxAll, gyAll := make([]float64, w*h), make([]int16, w*h), make([]int16, w*h)
	for y := 1; y < h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil
		}
		for x := 1; x < w-1; x++ {
			i := y*w + x
			var gx2, gy2, strongest float64
			var dirX, dirY float64
			for channel := range 3 {
				var cx, cy float64
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						p := pixels[(y+dy)*w+x+dx]
						v := float64(p.r)
						if channel == 1 {
							v = float64(p.g)
						} else if channel == 2 {
							v = float64(p.b)
						}
						weightX, weightY := 1.0, 1.0
						if dy == 0 {
							weightX = 2
						}
						if dx == 0 {
							weightY = 2
						}
						cx += v * float64(dx) * weightX
						cy += v * float64(dy) * weightY
					}
				}
				gx2 += cx * cx
				gy2 += cy * cy
				if strength := cx*cx + cy*cy; strength > strongest {
					strongest, dirX, dirY = strength, cx, cy
				}
			}
			gxAll[i], gyAll[i] = int16(dirX), int16(dirY)
			// Normalize RMS Sobel magnitude to [0..255] scale so EdgeThreshold behaves intuitively.
			mag[i] = math.Sqrt((gx2+gy2)/3.0) / 4.0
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
	n := len(mask)
	seen := make(map[uint64]bool)
	paths := make([][]point, 0)
	neighbors := func(i int, out *[8]int) int {
		x, y, count := i%w, i/w, 0
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				if dx == 0 && dy == 0 {
					continue
				}
				xx, yy := x+dx, y+dy
				if xx < 0 || yy < 0 || xx >= w || yy >= h {
					continue
				}
				if dx != 0 && dy != 0 && (mask[y*w+xx] || mask[yy*w+x]) {
					continue
				}
				if mask[yy*w+xx] {
					out[count] = yy*w + xx
					count++
				}
			}
		}
		return count
	}
	key := func(a, b int) uint64 {
		if a > b {
			a, b = b, a
		}
		return uint64(a)*uint64(n) + uint64(b)
	}
	pointAt := func(i int) point {
		// Pixel centers match the bitmap and bilinear hatch sampling.
		x, y := float64(i%w)-.5, float64(i/w)-.5
		x = max(0, min(float64(w-2), x))
		y = max(0, min(float64(h-2), y))
		return point{x * widthMM / float64(w-2), heightMM - y*heightMM/float64(h-2)}
	}
	walk := func(start, next int) {
		ids := []int{start, next}
		seen[key(start, next)] = true
		prev, cur := start, next
		for {
			if len(ids)&4095 == 0 && ctx.Err() != nil {
				return
			}
			var ns [8]int
			count := neighbors(cur, &ns)
			following := -1
			for _, j := range ns[:count] {
				// Continue through crossings only along the incoming tangent.
				if count > 2 && j-cur != cur-prev {
					continue
				}
				if j != prev && !seen[key(cur, j)] {
					following = j
					break
				}
			}
			if following < 0 {
				break
			}
			seen[key(cur, following)] = true
			ids = append(ids, following)
			prev, cur = cur, following
		}
		if len(ids) > 1 {
			p := make([]point, len(ids))
			for j, id := range ids {
				p[j] = pointAt(id)
			}
			// Smooth pixel stairs, not corners or junctions. Use original
			// neighbors on both sides to avoid drift along the stroke.
			prevPoint := p[0]
			for j := 1; j+1 < len(p); j++ {
				curPoint, nextPoint := p[j], p[j+1]
				ax, ay := curPoint.x-prevPoint.x, curPoint.y-prevPoint.y
				bx, by := nextPoint.x-curPoint.x, nextPoint.y-curPoint.y
				if ax*bx+ay*by > 0 {
					p[j] = point{curPoint.x + (bx-ax)*.25, curPoint.y + (by-ay)*.25}
				}
				prevPoint = curPoint
			}
			paths = append(paths, p)
		}
	}
	for i := 0; i < n; i++ {
		if i&8191 == 0 && ctx.Err() != nil {
			return paths
		}
		if !mask[i] {
			continue
		}
		var ns [8]int
		count := neighbors(i, &ns)
		// Start at free ends before visiting junctions and closed loops.
		if count != 1 {
			continue
		}
		for _, j := range ns[:count] {
			if !seen[key(i, j)] {
				walk(i, j)
			}
		}
	}
	for i := 0; i < n; i++ {
		if i&8191 == 0 && ctx.Err() != nil {
			return paths
		}
		if !mask[i] {
			continue
		}
		var ns [8]int
		count := neighbors(i, &ns)
		for _, j := range ns[:count] {
			if !seen[key(i, j)] {
				walk(i, j)
			}
		}
	}
	return paths
}

func sampleLumBilinear(r traceRaster, xMM, yMM, widthMM, heightMM, white float64) float64 {
	cw, ch := r.w-2, r.h-2
	if cw <= 0 || ch <= 0 {
		return 255
	}
	px := xMM / widthMM * float64(cw)
	py := yMM / heightMM * float64(ch)
	nx := min(cw-1, max(0, int(px)))
	ny := min(ch-1, max(0, int(py)))
	if r.lum[(ny+1)*r.w+nx+1] >= white {
		return 255
	}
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

func scanDirectionalHatch(ctx context.Context, r traceRaster, opt traceOptions, spacingMM, angleDeg, stepMM float64, accept func(lineIdx int, lum float64) bool, clearanceMask []bool, regions *hatchRegions) [][]point {
	widthMM, heightMM, white := opt.WidthMM, opt.HeightMM, opt.WhiteThreshold
	if spacingMM <= 0 || widthMM <= 0 || heightMM <= 0 {
		return nil
	}
	rad := angleDeg * math.Pi / 180.0
	ux, uy := math.Cos(rad), math.Sin(rad) // direction along hatch line (image coords, +y down)
	nx, ny := -uy, ux                      // normal across hatch lines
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
	for lineIdx := 0; lineIdx <= lineCount; lineIdx++ {
		if lineIdx&63 == 0 && ctx.Err() != nil {
			return out
		}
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
		var current []point
		var start, last point
		var id int32
		previous := -1
		flush := func() {
			if regions != nil {
				if previous >= 0 && !samePoint(start, last) {
					regions.add(id, start, last)
				}
			} else if len(current) > 1 {
				out = append(out, current)
			}
			current = nil
			previous = -1
		}
		for k := 0; k <= steps; k++ {
			t := float64(k) / float64(steps)
			if lineIdx&1 != 0 {
				t = 1 - t
			}
			u := u0 + span*t
			x := u*ux + nVal*nx
			y := u*uy + nVal*ny
			x = max(0, min(widthMM, x))
			y = max(0, min(heightMM, y))
			index := hatchPixelIndex(r, x, y, widthMM, heightMM)
			if regions != nil && !regions.active(index) || clearanceMaskAt(clearanceMask, index) ||
				!accept(lineIdx, sampleLumBilinear(r, x, y, widthMM, heightMM, white)) {
				flush()
				continue
			}
			p := point{x, heightMM - y}
			if regions != nil {
				if previous >= 0 && !regions.connected(previous, index, r.w, clearanceMask) {
					flush()
				}
				if previous < 0 {
					start, id = p, regions.labels[index]
				}
				last = p
			} else {
				if previous >= 0 && hatchColorsDiffer(r.pix[previous], r.pix[index]) {
					flush()
				}
				if len(current) == 0 || !samePoint(current[len(current)-1], p) {
					current = append(current, p)
				}
			}
			previous = index
		}
		flush()
	}
	return out
}

func hatchPixelIndex(r traceRaster, xMM, yMM, widthMM, heightMM float64) int {
	cw, ch := r.w-2, r.h-2
	px := min(cw-1, max(0, int(xMM/widthMM*float64(cw))))
	py := min(ch-1, max(0, int(yMM/heightMM*float64(ch))))
	return (py+1)*r.w + px + 1
}

func clearanceMaskAt(mask []bool, index int) bool {
	return index >= 0 && index < len(mask) && mask[index]
}

// ponytail: ignore opponent-color deltas below 16 levels; expose threshold only if real inputs need softer boundaries.
func hatchColorsDiffer(a, b tracePixel) bool {
	dr := (int(a.r) - int(a.g)) - (int(b.r) - int(b.g))
	dg := (int(a.g) - int(a.b)) - (int(b.g) - int(b.b))
	db := (int(a.b) - int(a.r)) - (int(b.b) - int(b.r))
	return dr*dr+dg*dg+db*db > 3*16*16
}

func trimHatchPaths(paths [][]point, inset float64) [][]point {
	if inset <= 0 {
		return paths
	}
	out := paths[:0]
	for _, poly := range paths {
		poly = trimPolylineEnds(poly, inset)
		if len(poly) > 1 {
			out = append(out, poly)
		}
	}
	return out
}

func trimPolylineEnds(poly []point, inset float64) []point {
	if len(poly) < 2 || inset <= 0 {
		return poly
	}
	total := 0.0
	for i := 1; i < len(poly); i++ {
		total += math.Hypot(poly[i].x-poly[i-1].x, poly[i].y-poly[i-1].y)
	}
	if total <= 2*inset {
		return nil
	}
	start, startIndex, remaining := poly[0], 0, inset
	for i := 0; i < len(poly)-1; i++ {
		length := math.Hypot(poly[i+1].x-poly[i].x, poly[i+1].y-poly[i].y)
		if length <= 1e-12 {
			continue
		}
		if remaining < length {
			t := remaining / length
			start = point{poly[i].x + (poly[i+1].x-poly[i].x)*t, poly[i].y + (poly[i+1].y-poly[i].y)*t}
			startIndex = i
			break
		}
		remaining -= length
		start, startIndex = poly[i+1], i+1
	}
	end, endIndex, remaining := poly[len(poly)-1], len(poly)-1, inset
	for i := len(poly) - 1; i > 0; i-- {
		length := math.Hypot(poly[i].x-poly[i-1].x, poly[i].y-poly[i-1].y)
		if length <= 1e-12 {
			continue
		}
		if remaining < length {
			t := remaining / length
			end = point{poly[i].x + (poly[i-1].x-poly[i].x)*t, poly[i].y + (poly[i-1].y-poly[i].y)*t}
			endIndex = i
			break
		}
		remaining -= length
		end, endIndex = poly[i-1], i-1
	}
	if startIndex == endIndex {
		poly[startIndex], poly[startIndex+1] = start, end
		return poly[startIndex : startIndex+2]
	}
	if startIndex > endIndex {
		return nil
	}
	trimmed := poly[startIndex : endIndex+1]
	trimmed[0], trimmed[len(trimmed)-1] = start, end
	return trimmed
}

// ponytail: fixed ±22.5° alignment and square dilation; use exact vector clearance if over-clearance matters.
func hatchContourClearanceMask(ctx context.Context, r traceRaster, contours [][]point, widthMM, heightMM, angleDeg, clearanceMM float64) []bool {
	cw, ch := r.w-2, r.h-2
	if len(contours) == 0 || cw <= 0 || ch <= 0 || widthMM <= 0 || heightMM <= 0 || clearanceMM <= 0 {
		return nil
	}
	source := make([]bool, r.w*r.h)
	aligned := math.Cos(math.Pi / 8)
	hatchAngle := -angleDeg * math.Pi / 180
	found := false
	for pathIndex, poly := range contours {
		if pathIndex&127 == 0 && ctx.Err() != nil {
			return nil
		}
		for i := 1; i < len(poly); i++ {
			dx, dy := poly[i].x-poly[i-1].x, poly[i].y-poly[i-1].y
			if math.Hypot(dx, dy) <= 1e-12 || math.Abs(math.Cos(math.Atan2(dy, dx)-hatchAngle)) < aligned {
				continue
			}
			x0 := 1 + poly[i-1].x/widthMM*float64(cw)
			y0 := 1 + (heightMM-poly[i-1].y)/heightMM*float64(ch)
			x1 := 1 + poly[i].x/widthMM*float64(cw)
			y1 := 1 + (heightMM-poly[i].y)/heightMM*float64(ch)
			steps := max(1, int(math.Ceil(math.Max(math.Abs(x1-x0), math.Abs(y1-y0)))))
			for step := 0; step <= steps; step++ {
				if step&4095 == 0 && ctx.Err() != nil {
					return nil
				}
				t := float64(step) / float64(steps)
				x := max(0, min(r.w-1, int(math.Round(x0+(x1-x0)*t))))
				y := max(0, min(r.h-1, int(math.Round(y0+(y1-y0)*t))))
				source[y*r.w+x] = true
				found = true
			}
		}
	}
	if !found {
		return nil
	}
	rx := min(cw, max(0, int(math.Ceil(clearanceMM*float64(cw)/widthMM))))
	ry := min(ch, max(0, int(math.Ceil(clearanceMM*float64(ch)/heightMM))))
	return dilateHatchMask(ctx, source, r.w, r.h, rx, ry)
}

func dilateHatchMask(ctx context.Context, source []bool, width, height, rx, ry int) []bool {
	horizontal := make([]bool, len(source))
	result := make([]bool, len(source))
	for y := 0; y < height; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil
		}
		count := 0
		for x := 0; x <= min(rx, width-1); x++ {
			if source[y*width+x] {
				count++
			}
		}
		for x := 0; x < width; x++ {
			horizontal[y*width+x] = count > 0
			if x+1 < width {
				remove, add := x-rx, x+rx+1
				if remove >= 0 && source[y*width+remove] {
					count--
				}
				if add < width && source[y*width+add] {
					count++
				}
			}
		}
	}
	for x := 0; x < width; x++ {
		if x&31 == 0 && ctx.Err() != nil {
			return nil
		}
		count := 0
		for y := 0; y <= min(ry, height-1); y++ {
			if horizontal[y*width+x] {
				count++
			}
		}
		for y := 0; y < height; y++ {
			result[y*width+x] = count > 0
			if y+1 < height {
				remove, add := y-ry, y+ry+1
				if remove >= 0 && horizontal[remove*width+x] {
					count--
				}
				if add < height && horizontal[add*width+x] {
					count++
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

func scanHatches(ctx context.Context, r traceRaster, opt traceOptions, contours [][]point, sketch bool, regions *hatchRegions) [][]point {
	spacing := max(opt.HatchSpacingMM, opt.PenWidthMM)
	if spacing <= 0 {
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
	scan := func(offset, pitch float64, accept func(int, float64) bool) {
		angle := opt.HatchAngleDeg + offset
		if regions != nil {
			angle += float64(regions.offset)
		}
		clearance := hatchContourClearanceMask(ctx, r, contours, opt.WidthMM, opt.HeightMM, angle, opt.PenWidthMM)
		lines := scanDirectionalHatch(ctx, r, opt, spacing*pitch, angle, stepMM, accept, clearance, regions)
		if len(all) == 0 {
			all = lines
		} else {
			all = append(all, lines...)
		}
	}
	if !sketch {
		scan(0, 1, func(lineIdx int, lum float64) bool {
			// Nested bands keep existing strokes continuous as shadows deepen.
			return lum < white && (lum < white*.42 || lineIdx%4 == 0 ||
				(lum < white*.76 && lineIdx%2 == 0) ||
				(lum < white*.58 && lineIdx%4 == 1))
		})
		if opt.CrossHatch {
			scan(-90, 1.2, func(_ int, lum float64) bool { return lum < white*.36 })
		}
		return trimHatchPaths(all, opt.PenWidthMM*opt.HatchInsetMultiplier)
	}

	// Interleave lines in bit-reversed order. Darker tones keep all
	// lighter strokes and fill gaps instead of switching entire layers.
	rank := [...]int{0, 8, 4, 12, 2, 10, 6, 14, 1, 9, 5, 13, 3, 11, 7, 15}
	for _, pass := range []struct{ offset, pitch, start, end float64 }{
		{0, 1, 0, .65},
		{-90, 1.15, .28, .92},
		{-45, 1.35, .67, 1},
	} {
		var cutoff [16]float64
		for i, level := range rank {
			cutoff[i] = white * (1 - pass.start - (pass.end-pass.start)*(float64(level)+.5)/16)
		}
		scan(pass.offset, pass.pitch, func(lineIdx int, lum float64) bool {
			return lum < cutoff[lineIdx%16]
		})
	}
	return trimHatchPaths(all, opt.PenWidthMM*opt.HatchInsetMultiplier)
}
