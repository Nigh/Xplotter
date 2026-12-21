package main

import "math"

type shortHatch struct {
	line   []point
	lo, hi float64
	id     int32
	level  uint8
	next   int // Index in the next row; zero cannot be a successor.
}

// Both rows are disjoint intervals in increasing scan-axis order. Sweep their
// overlaps once, keeping the lower interval on ties and a single predecessor.
func matchHatchRows(lines []shortHatch, prev, row int) {
	overlap := func(i, j int) float64 {
		return min(lines[i].hi, lines[j].hi) - max(lines[i].lo, lines[j].lo)
	}
	owner := -1
	for i, j := prev, row; i < row && j < len(lines); {
		a, b := &lines[i], &lines[j]
		if d := overlap(i, j); d > 0 && a.id == b.id && a.level == b.level &&
			(a.next == 0 || d > overlap(i, a.next)+1e-9) && (owner < 0 || d > overlap(owner, j)+1e-9) {
			if owner >= 0 {
				lines[owner].next = 0
			}
			a.next, owner = j, i
		}
		if a.hi <= b.hi {
			i++
		}
		if b.hi <= a.hi {
			j++
			owner = -1
		}
	}
}

// A successful triple consumes the middle and last rows. Continue from the
// last leg; a failed triple leaves its two successors available for retry.
func (first *shortHatch) join(lines []shortHatch, spacing float64, project func(point) float64, r traceRaster, opt traceOptions, clearance hatchMask, regions *hatchRegions) []point {
	line := first.line
	for next := first.next; next != 0; {
		middle := &lines[next]
		if middle.next == 0 {
			break
		}
		last := &lines[middle.next]
		a, b := line[len(line)-1], last.line[0]
		u, v := project(a), project(b)
		mid := (u + v) / 2
		if mid < middle.lo-1e-9 || mid > middle.hi+1e-9 || math.Abs(u-v)+1e-9 < 2*spacing ||
			(u-v)*(project(last.line[len(last.line)-1])-v) <= 0 ||
			!clearHatchDiagonal(r, opt, a, b, clearance, regions, first.id, first.level) {
			break
		}
		if next == first.next {
			// Keep only the turns, not the collinear samples of each leg.
			line = line[:2]
			line[1] = a
		}
		line = append(line, b, last.line[len(last.line)-1])
		middle.line, last.line = nil, nil
		next = last.next
	}
	return line
}

// Walk the diagonal in image coordinates. At a grid corner both neighboring
// cells must be safe too, even if neither would be hit by a sampled line.
func clearHatchDiagonal(r traceRaster, opt traceOptions, a, b point, clearance hatchMask, regions *hatchRegions, id int32, level uint8) bool {
	allowed := func(from, to int) bool {
		return r.lum[to] < opt.WhiteThreshold && !clearance.at(to) &&
			(regions == nil || regions.labels[to] == id && regions.active(to)) &&
			math.Abs(r.lum[from]-r.lum[to]) <= 16 && !hatchColorsDiffer(r.pix[from], r.pix[to]) &&
			(opt.Pressure.Count <= 1 || opt.Pressure.level(r.lum[to]) == level)
	}
	w, h := opt.WidthMM, opt.HeightMM
	a.y, b.y = h-a.y, h-b.y
	i, end := hatchPixelIndex(r, a.x, a.y, w, h), hatchPixelIndex(r, b.x, b.y, w, h)
	if !allowed(i, i) {
		return false
	}
	// Cell indices start at 1 because of the raster border. The next edge
	// in the positive direction is thus exactly the current cell index.
	axis := func(start, stop, size float64, count, cell int) (int, float64, float64) {
		p := start / size * float64(count)
		d := stop/size*float64(count) - p
		if d < 0 {
			return -1, (float64(cell-1) - p) / d, -1 / d
		}
		if d > 0 {
			return 1, (float64(cell) - p) / d, 1 / d
		}
		return 0, math.Inf(1), 0
	}
	sx, tx, dx := axis(a.x, b.x, w, r.w-2, i%r.w)
	sy, ty, dy := axis(a.y, b.y, h, r.h-2, i/r.w)
	sy *= r.w
	for i != end {
		if i%r.w == end%r.w {
			tx = math.Inf(1)
		}
		if i/r.w == end/r.w {
			ty = math.Inf(1)
		}
		prev := i
		switch {
		case math.Abs(tx-ty) <= 1e-10:
			if !allowed(i, i+sx) || !allowed(i, i+sy) {
				return false
			}
			i += sx + sy
			tx, ty = tx+dx, ty+dy
		case tx < ty:
			i += sx
			tx += dx
		default:
			i += sy
			ty += dy
		}
		if !allowed(prev, i) {
			return false
		}
	}
	return true
}
