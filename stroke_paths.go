package main

import (
	"context"
	"math"
)

// The original contour may already have been simplified into long chords.
// Sample between vertices as well, splitting only at replaced ink. Include
// the neighboring pixel because edge detection can peak on the light side.
func keepOutsideInk(ctx context.Context, r traceRaster, opt traceOptions, original [][]point, mask []bool) ([][]point, error) {
	covered := func(p point) bool {
		i := hatchPixelIndex(r, p.x, opt.HeightMM-p.y, opt.WidthMM, opt.HeightMM)
		for _, j := range [3]int{i - r.w, i, i + r.w} {
			if mask[j-1] || mask[j] || mask[j+1] {
				return true
			}
		}
		return false
	}
	sx, sy := float64(r.w-2)/opt.WidthMM, float64(r.h-2)/opt.HeightMM
	var paths [][]point
	for _, poly := range original {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var run []point
		flush := func() {
			if len(run) >= 2 && reachesLength(run, opt.MinStrokeMM) {
				paths = append(paths, run)
			}
			run = nil
		}
		prev := poly[0]
		cut := covered(prev)
		if !cut {
			run = poly[:1:1]
		}
		for i, b := range poly[1:] {
			a := poly[i]
			dx, dy := b.x-a.x, b.y-a.y
			n := max(1, int(math.Ceil(max(math.Abs(dx)*sx, math.Abs(dy)*sy))))
			for j := 1; j <= n; j++ {
				p := b
				if j != n {
					t := float64(j) / float64(n)
					p = point{a.x + t*dx, a.y + t*dy}
				}
				if covered(p) {
					cut = true
					if len(run) > 0 && !samePoint(prev, run[len(run)-1]) {
						run = append(run, prev)
					}
					flush()
				} else if len(run) == 0 || j == n {
					if !cut {
						run = poly[: i+2 : i+2]
					} else {
						run = append(run, p)
					}
				}
				prev = p
			}
		}
		flush()
	}
	return paths, nil
}

func strokeBranches(mask []bool, i, w int) int {
	neighbors := [8]bool{mask[i-w], mask[i-w+1], mask[i+1], mask[i+w+1], mask[i+w], mask[i+w-1], mask[i-1], mask[i-w-1]}
	branches := 0
	for k, on := range neighbors {
		if on && !neighbors[(k+1)%8] {
			branches++
		}
	}
	return branches
}

func redrawInk(ctx context.Context, r traceRaster, opt traceOptions, original [][]point, mask []bool, classes []uint8, d []uint16) ([][]point, error) {
	paths, err := keepOutsideInk(ctx, r, opt, original, mask)
	if err != nil {
		return nil, err
	}
	multi := opt.StrokeStyle == "自适应多线"
	if err := thin(ctx, mask, r.w, r.h); err != nil {
		return nil, err
	}
	w := r.w
	sx, sy := opt.WidthMM/float64(w-2), opt.HeightMM/float64(r.h-2)
	for i, on := range mask {
		if i&16383 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !on {
			continue
		}
		branches := strokeBranches(mask, i, w)
		if branches > 2 {
			d[i] = 0 // keep all extra passes away from intersections
		}
		if branches == 0 && !mask[i-w] {
			// An isolated dot has no graph edge for tracePaths to walk.
			x, y := (float64(i%w)-.5)*sx, opt.HeightMM-(float64(i/w)-.5)*sy
			length := min((2*float64(d[i])-1)*sx, max(opt.MinStrokeMM, opt.PenWidthMM/2))
			if length >= opt.MinStrokeMM {
				paths = append(paths, []point{{x - length/2, y}, {x + length/2, y}})
			}
		}
	}
	if multi {
		// Account for new boundaries introduced by corrections and junctions.
		if err := inkDistances(ctx, d, w); err != nil {
			return nil, err
		}
	}
	for _, line := range tracePaths(ctx, mask, r.w, r.h, opt.WidthMM, opt.HeightMM) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !reachesLength(line, opt.MinStrokeMM) {
			continue
		}
		paths = append(paths, line)
		if multi {
			paths = offsetStrokes(paths, line, r, opt, classes, d, sx, sy)
		}
	}
	return paths, ctx.Err()
}

// Offset both sides together, in paper millimeters. Limit density to one
// pass per source pixel or nib width, whichever is coarser.
func offsetStrokes(paths [][]point, line []point, r traceRaster, opt traceOptions, classes []uint8, d []uint16, sx, sy float64) [][]point {
	step := max(opt.PenWidthMM, min(sx, sy))
	var runs [3][2][]point
	flush := func(pair *[2][]point) {
		if len(pair[0]) >= 2 && min(polylineLength(pair[0]), polylineLength(pair[1])) >= max(opt.MinStrokeMM, step) {
			paths = append(paths, pair[0], pair[1])
		}
		*pair = [2][]point{}
	}
	for k := 1; k+1 < len(line); k++ {
		p := line[k]
		i := hatchPixelIndex(r, p.x, opt.HeightMM-p.y, opt.WidthMM, opt.HeightMM)
		a, b := line[max(0, k-2)], line[min(len(line)-1, k+2)]
		ux, uy, vx, vy := p.x-a.x, p.y-a.y, b.x-p.x, b.y-p.y
		length := math.Hypot(b.x-a.x, b.y-a.y)
		sharp := ux*vx+uy*vy < .8*math.Hypot(ux, uy)*math.Hypot(vx, vy)
		protected := opt.ProtectText && classes[i] == classText
		// tracePaths smooths stair steps by up to a fraction of a pixel.
		dx := math.Abs(p.x - (float64(i%r.w)-.5)*sx)
		dy := math.Abs(opt.HeightMM - p.y - (float64(i/r.w)-.5)*sy)
		radius := float64(d[i]) - .5
		clearance := min(radius*sx-dx, radius*sy-dy) - opt.PenWidthMM/2
		for lane := range runs {
			distance := float64(lane+1) * step
			if protected || sharp || length == 0 || distance > clearance {
				flush(&runs[lane])
				continue
			}
			nx, ny := (a.y-b.y)*distance/length, (b.x-a.x)*distance/length
			runs[lane][0] = append(runs[lane][0], point{p.x + nx, p.y + ny})
			runs[lane][1] = append(runs[lane][1], point{p.x - nx, p.y - ny})
		}
	}
	for i := range runs {
		flush(&runs[i])
	}
	return paths
}
