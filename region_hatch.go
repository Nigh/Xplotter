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
	angles     []int8
	directions []int8
	offset     int8
	inset      float64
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
	regions, err := prepareHatchRegions(ctx, r, *opt, contours, excluded, &histogram)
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
func prepareHatchRegions(ctx context.Context, r traceRaster, opt traceOptions, contours [][]point, excluded []bool, histogram *hatchHistogram) (hatchRegions, error) {
	if err := ctx.Err(); err != nil {
		return hatchRegions{}, err
	}
	regions := hatchRegions{
		labels: make([]int32, len(r.lum)),
		angles: []int8{0},
		inset:  opt.PenWidthMM * opt.HatchInsetMultiplier,
	}
	var err error
	regions.directions, err = regions.label(ctx, r, opt, excluded)
	if err == nil && opt.Adaptive && opt.Pressure.Count > 1 {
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

func (h *hatchRegions) label(ctx context.Context, r traceRaster, opt traceOptions, excluded []bool) ([]int8, error) {
	for y := 1; y < r.h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		for i := y*r.w + 1; i < (y+1)*r.w-1; i++ {
			if r.lum[i] < opt.WhiteThreshold && !clearanceMaskAt(excluded, i) {
				h.labels[i] = -1 // unvisited
			}
		}
	}
	var directions []int8
	var frontier, next []int
	for seed, label := range h.labels {
		if seed&8191 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if label != -1 {
			continue
		}
		id := int32(len(h.angles))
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
					if h.labels[j] == -1 && math.Abs(r.lum[i]-r.lum[j]) <= 16 && !hatchColorsDiffer(r.pix[i], r.pix[j]) {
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

func (h *hatchRegions) active(i int) bool {
	id := h.labels[i]
	return id > 0 && h.angles[id] == h.offset
}

func (h *hatchRegions) connected(a, b, width int, clearance []bool) bool {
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
	return h.labels[i] == id && h.labels[j] == id && !clearanceMaskAt(clearance, i) && !clearanceMaskAt(clearance, j)
}

func (h *hatchRegions) store(id int32, line []point, level uint8) {
	h.groups[id] = append(h.groups[id], hatchStroke{line, level})
	h.count++
}

func (h *hatchRegions) add(id int32, a, b point, changes []pressureBreak, level uint8, collect func(int32, []point, uint8)) {
	// Inset the whole line, not each pressure band: adjacent shades meet
	// at a shared endpoint, even on a continuous gradient.
	dx, dy := b.x-a.x, b.y-a.y
	length := math.Hypot(dx, dy)
	if length <= 2*h.inset {
		return
	}
	t := h.inset / length
	start := point{a.x + t*dx, a.y + t*dy}
	end := point{b.x - t*dx, b.y - t*dy}
	if len(changes) == 0 {
		collect(id, []point{start, end}, level)
		return
	}
	add := func(to point, level uint8) {
		h.store(id, []point{start, to}, level)
		start = to
	}
	for _, change := range changes {
		if change.distance >= length-h.inset {
			level = change.level
			break
		}
		if change.distance > h.inset {
			t := change.distance / length
			add(point{a.x + t*dx, a.y + t*dy}, change.level)
		}
	}
	add(end, level)
}
