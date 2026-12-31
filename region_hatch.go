package main

import (
	"context"
	"math"
	"slices"
)

// Zero labels are paper, protected ink and the raster's one-pixel border.
// Only regions producing printable segments need a path bucket.
type hatchRegions struct {
	labels     []int32
	rules      []int
	angles     []int8
	directions []int8
	tangent    []int8
	offset     int8
	clearance  map[float64]hatchMask
	histogram  *hatchHistogram
	groups     map[int32][]hatchStroke
	count      int
}

type hatchStroke struct {
	line  []point
	level uint8
}

type pressureBreak struct {
	distance float64
	level    uint8
}

func regionHatches(ctx context.Context, r traceRaster, opt *traceOptions, contours [][]point, excluded []bool) ([][]point, []int, []uint8, error) {
	var histogram hatchHistogram
	regions, err := prepareHatchRegions(ctx, r, *opt, contours, excluded, &histogram, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	if opt.Adaptive && opt.Pressure.Count > 1 {
		opt.Pressure = histogram.tones(opt.Pressure)
	}
	return regions.generate(ctx, r, *opt, contours)
}

// Keep only immutable island data between scans. Generation can run again
// with a different canvas-wide pressure mapping, even concurrently.
func prepareHatchRegions(ctx context.Context, r traceRaster, opt traceOptions, contours [][]point, excluded []bool, histogram *hatchHistogram, scene *canvasScene) (hatchRegions, error) {
	if err := ctx.Err(); err != nil {
		return hatchRegions{}, err
	}
	regions := hatchRegions{angles: []int8{0}}
	var layers inkLayers
	if opt.HSL != nil {
		regions.rules = []int{0}
		if len(opt.HSL.ranges) == 0 {
			return regions, nil
		}
		if scene != nil {
			layers = scene.inkLayers()
		}
	}
	regions.labels = make([]int32, len(r.lum))
	var err error
	regions.directions, err = regions.label(ctx, r, opt, excluded, layers)
	if err == nil && opt.Mode == modeAnimeFlow && len(regions.directions) > 0 {
		err = regions.tangentDirections(ctx, r, opt)
	}
	if err == nil && opt.Adaptive && opt.Pressure.Count > 1 {
		if len(contours) != 0 {
			regions.clearance = make(map[float64]hatchMask)
		}
		regions.histogram = histogram
		err = regions.scan(ctx, r, opt, contours)
		regions.histogram = nil
	}
	return regions, err
}

func (regions *hatchRegions) scan(ctx context.Context, r traceRaster, opt traceOptions, contours [][]point) error {
	for _, offset := range regions.directions {
		if err := ctx.Err(); err != nil {
			return err
		}
		regions.offset = offset
		scanHatches(ctx, r, opt, contours, opt.Mode == modeRealisticSketch, regions)
	}
	return ctx.Err()
}

func (regions hatchRegions) generate(ctx context.Context, r traceRaster, opt traceOptions, contours [][]point) ([][]point, []int, []uint8, error) {
	opt.Adaptive = false
	regions.groups = make(map[int32][]hatchStroke)
	if err := regions.scan(ctx, r, opt, contours); err != nil {
		return nil, nil, nil, err
	}
	paths := make([][]point, 0, regions.count)
	ids := make([]int, 0, regions.count)
	var levels []uint8
	if opt.Pressure.Count > 1 {
		levels = make([]uint8, 0, regions.count)
	}
	for id := 1; id < len(regions.angles); id++ {
		if id&8191 == 0 && ctx.Err() != nil {
			return nil, nil, nil, ctx.Err()
		}
		for _, stroke := range regions.groups[int32(id)] {
			paths = append(paths, stroke.line)
			ids = append(ids, id)
			if levels != nil {
				levels = append(levels, stroke.level)
			}
		}
	}
	return paths, ids, levels, nil
}

func (h *hatchRegions) label(ctx context.Context, r traceRaster, opt traceOptions, excluded []bool, layers inkLayers) ([]int8, error) {
	// Negative labels hold the unvisited rule, so a smooth gradient can
	// cross a rule boundary without needing a second per-pixel buffer.
	var last tracePixel
	rule := -1
	dx, dy := 1/float64(r.w-2), 1/float64(r.h-2)
	for y := 1; y < r.h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		v := (float64(y) - .5) * dy
		for x := 1; x < r.w-1; x++ {
			i := y*r.w + x
			if r.lum[i] >= opt.WhiteThreshold || i < len(excluded) && excluded[i] {
				continue
			}
			if opt.HSL == nil {
				h.labels[i] = -1
				continue
			}
			var rgb tracePixel
			if layers == nil {
				rgb = r.pix[i] // Direct raster scans have no preprocessing stage.
			} else {
				var sourceX float64
				rgb, _, sourceX, _ = layers.at((float64(x)-.5)*dx, v)
				if sourceX < 0 {
					continue
				}
			}
			if rule < 0 || rgb != last {
				last, rule = rgb, opt.HSL.match(rgb)
			}
			h.labels[i] = -int32(rule)
		}
	}
	var directions []int8
	var frontier, next []int
	for seed, label := range h.labels {
		if seed&8191 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if label >= 0 {
			continue
		}
		id := int32(len(h.angles))
		if h.rules != nil {
			h.rules = append(h.rules, -int(label))
		}
		h.labels[seed] = id
		frontier = append(frontier, seed)
		var stats regionStats
		for len(frontier) != 0 {
			for _, i := range frontier {
				stats.n++
				if stats.n&8191 == 0 && ctx.Err() != nil {
					return nil, ctx.Err()
				}
				switch opt.RegionAngle {
				case "按色相":
					p := r.pix[i]
					stats.red += int64(p.r)
					stats.green += int64(p.g)
					stats.blue += int64(p.b)
					fallthrough
				case "按灰度":
					stats.tones[min(2, int(r.lum[i]/85))]++
				case "沿形体":
					x, y := float64(i%r.w), float64(i/r.w)
					stats.x += x
					stats.y += y
					stats.xx += x * x
					stats.xy += x * y
					stats.yy += y * y
				}
				// Compare local luma and opponent colors, not the seed color:
				// continuous shading stays connected across a smooth ramp.
				for _, j := range [4]int{i - 1, i + 1, i - r.w, i + r.w} {
					if h.labels[j] == label && math.Abs(r.lum[i]-r.lum[j]) <= 16 && !hatchColorsDiffer(r.pix[i], r.pix[j]) {
						h.labels[j] = id
						next = append(next, j)
					}
				}
			}
			frontier, next = next, frontier[:0]
		}
		offset := stats.angle(r, opt)
		h.angles = append(h.angles, offset)
		if !slices.Contains(directions, offset) {
			directions = append(directions, offset)
		}
	}
	return directions, nil
}

type regionStats struct {
	n                int
	red, green, blue int64
	tones            [3]int
	x, y, xx, xy, yy float64
}

func (s regionStats) angle(r traceRaster, opt traceOptions) int8 {
	switch opt.RegionAngle {
	case "按色相":
		// Three 120-degree sectors centered on red, green and blue.
		// Near-neutral colors use the median luminance band instead.
		hi := max(s.red, s.green, s.blue)
		if hi-min(s.red, s.green, s.blue) >= max(16*int64(s.n), hi/8) {
			switch hi {
			case s.red:
				return -30
			case s.green:
				return 0
			default:
				return 30
			}
		}
		fallthrough
	case "按灰度":
		if s.tones[0]*2 > s.n {
			return -30
		}
		if s.tones[2]*2 > s.n {
			return 30
		}
	case "沿形体":
		// Principal axis in paper millimeters, snapped to four reusable
		// directions relative to the user's angle. Round shapes keep it.
		dx, dy := opt.WidthMM/float64(r.w-2), opt.HeightMM/float64(r.h-2)
		n := float64(s.n)
		xx := (s.xx - s.x*s.x/n) * dx * dx
		xy := (s.xy - s.x*s.y/n) * dx * dy
		yy := (s.yy - s.y*s.y/n) * dy * dy
		if math.Hypot(xx-yy, 2*xy) > .1*(xx+yy) {
			axis := math.Atan2(2*xy, xx-yy) * 90 / math.Pi
			steps := int(math.Round((axis - math.Mod(opt.HatchAngleDeg, 180)) / 45))
			// Four 45° steps repeat the same axis.
			return [...]int8{0, 45, 90, -45}[steps&3]
		}
	}
	return 0
}

// Average doubled tangent angles weighted by squared gradient strength.
// Opposite edges of a thin stroke reinforce rather than cancel each other.
func (h *hatchRegions) tangentDirections(ctx context.Context, r traceRaster, opt traceOptions) error {
	w := r.w
	sx, sy := float64(w-2)/opt.WidthMM, float64(r.h-2)/opt.HeightMM
	aspect := sx / sy
	xx, xy := make([]float64, len(r.lum)), make([]float64, len(r.lum))
	for y := 1; y < r.h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		for i := y*w + 1; i < (y+1)*w-1; i++ {
			dx, dy := r.lum[i+1]-r.lum[i-1], r.lum[i+w]-r.lum[i-w]
			xx[i], xy[i] = dy*dy/aspect-dx*dx*aspect, -2*dx*dy
		}
	}
	for _, buf := range [][]float64{xx, xy} {
		// Extend the nearest tensor across the raster padding. Zero padding
		// would suppress weak gradients near the edges of the drawing.
		for y := 1; y < r.h-1; y++ {
			row := buf[y*w:][:w]
			row[0], row[w-1] = row[1], row[w-2]
		}
		copy(buf[:w], buf[w:2*w])
		copy(buf[(r.h-1)*w:], buf[(r.h-2)*w:])
		if _, err := boxGaussian(ctx, buf, buf, w, r.h, 17*r.pixelScale()); err != nil {
			return err
		}
	}
	s, c := math.Sincos(2 * opt.HatchAngleDeg * math.Pi / 180)
	h.tangent = make([]int8, len(h.labels))
	h.directions = nil
	for i, id := range h.labels {
		if i&8191 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if id <= 0 {
			continue
		}
		var offset int8
		if xx[i]*xx[i]+xy[i]*xy[i] > 9 {
			// In doubled-angle space the four candidates are the cardinal axes.
			x, y := c*xx[i]+s*xy[i], c*xy[i]-s*xx[i]
			if math.Abs(y) > math.Abs(x) {
				offset = 45
				if y < 0 {
					offset = -45
				}
			} else if x < 0 {
				offset = 90
			}
		}
		h.tangent[i] = offset
		if !slices.Contains(h.directions, offset) {
			h.directions = append(h.directions, offset)
		}
	}
	return nil
}

func (h *hatchRegions) active(i int) bool {
	id := h.labels[i]
	if h.tangent != nil {
		return id > 0 && h.tangent[i] == h.offset
	}
	return id > 0 && h.angles[id] == h.offset
}

func (h *hatchRegions) connected(a, b, width int, clearance hatchMask) bool {
	id := h.labels[a]
	if id != h.labels[b] {
		return false
	}
	// A diagonal step can nick a hole even when both samples are inside.
	// Require both intervening cells to belong to this region too.
	d := b - a
	if d == 0 || d == 1 || d == -1 || d == width || d == -width {
		return true
	}
	if d < 0 {
		a, b = b, a
	}
	i, j := a+width, b-width
	return h.labels[i] == id && h.labels[j] == id && h.active(i) && h.active(j) && !clearance.at(i) && !clearance.at(j)
}

func (h *hatchRegions) store(id int32, line []point, level uint8) {
	h.groups[id] = append(h.groups[id], hatchStroke{line, level})
	h.count++
}

// Adjacent pressure bands share one endpoint; only the entire line is inset.
func collectPressureBands(id int32, lo, hi float64, at func(float64) point, changes []pressureBreak, level uint8, collect func(int32, []point, uint8)) {
	start := at(lo)
	for _, change := range changes {
		if change.distance >= hi {
			level = change.level
			break
		}
		if change.distance > lo {
			end := at(change.distance)
			collect(id, []point{start, end}, change.level)
			start = end
		}
	}
	collect(id, []point{start, at(hi)}, level)
}
