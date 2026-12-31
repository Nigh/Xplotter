package main

import "math"

type shortHatch struct {
	line   []point
	lo, hi float64
	gray   float64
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
		if d := overlap(i, j); d > 0 && math.Abs(a.gray-b.gray) <= 16 &&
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
	reversed := false
	sum, rows := first.gray, 1.0
	for next := first.next; next != 0; {
		middle := &lines[next]
		if middle.next == 0 {
			break
		}
		last := &lines[middle.next]
		if opt.HSL != nil && (first.id != middle.id || first.id != last.id) {
			break
		}
		a := line[len(line)-1]
		b, end := last.line[0], last.line[len(last.line)-1]
		if reversed {
			b, end = end, b
		}
		// Staggered rows can make one diagonal too steep even when the
		// opposite diagonal crosses the middle row at 45 degrees or less.
		fits := func(from, to, tip point) bool {
			u, v := project(from), project(to)
			mid := (u + v) / 2
			return mid >= middle.lo-1e-9 && mid <= middle.hi+1e-9 &&
				math.Abs(u-v)+1e-9 >= 2*spacing && (u-v)*(project(tip)-v) > 0
		}
		ok := fits(a, b, end)
		if next == first.next {
			legs := (first.hi - first.lo) + (last.hi - last.lo)
			if !ok || legs+math.Hypot(a.x-b.x, a.y-b.y) < opt.MinStrokeMM {
				longer := math.Abs(project(line[0])-project(end)) > math.Abs(project(a)-project(b))+1e-9
				if (!ok || longer) && fits(line[0], end, b) {
					a, b, end = line[0], end, b
					reversed, ok = true, true
				}
			}
		}
		if !ok || math.Abs(first.gray-last.gray) > 16 || math.Abs(first.gray-middle.gray) > 16 ||
			!similarHatch(r, opt, a, b, clearance, regions, first.id, middle.gray) {
			break
		}
		if next == first.next {
			start := line[0]
			if reversed {
				start = line[len(line)-1]
			}
			line = line[:2]
			line[0], line[1] = start, a
		}
		line = append(line, b, end)
		sum += middle.gray + last.gray
		rows += 2
		first.level = opt.Pressure.level(sum / rows)
		middle.line, last.line = nil, nil
		next = last.next
	}
	return line
}

// Rescue two remaining rows by centering a Z between them. Moving the
// outer legs inward keeps the diagonal within 45° without extending the ink.
func (first *shortHatch) pair(last *shortHatch, spacing float64, normal point, project func(point) float64, r traceRaster, opt traceOptions, clearance hatchMask, regions *hatchRegions) {
	if opt.HSL != nil && first.id != last.id {
		return
	}
	gray := (first.gray + last.gray) / 2
	a, b := first.line[0], first.line[1]
	c, d := last.line[1], last.line[0]
	if math.Abs(project(a)-project(d)) > math.Abs(project(b)-project(c))+1e-9 {
		a, b, c, d = b, a, d, c
	}
	span := math.Abs(project(b) - project(c))
	gap := min(spacing, span)
	// Keep each leg within a quarter pitch of its original position.
	if gap < max(opt.PenWidthMM, spacing/2) || first.hi-first.lo+last.hi-last.lo+math.Hypot(span, gap) < opt.MinStrokeMM {
		return
	}
	shift := (spacing - gap) / 2
	move := func(p point, delta float64) point {
		return point{p.x + normal.x*delta, p.y + normal.y*delta}
	}
	a, b, c, d = move(a, shift), move(b, shift), move(c, -shift), move(d, -shift)
	if !similarHatch(r, opt, b, c, clearance, regions, first.id, gray) ||
		shift > 0 && (!similarHatch(r, opt, a, b, clearance, regions, first.id, gray) || !similarHatch(r, opt, c, d, clearance, regions, first.id, gray)) {
		return
	}
	first.line = []point{a, b, c, d}
	first.level = opt.Pressure.level(gray)
	last.line = nil
}

func similarHatch(r traceRaster, opt traceOptions, a, b point, clearance hatchMask, regions *hatchRegions, id int32, gray float64) bool {
	mean, ok := hatchMean(r, opt, a, b, clearance, regions, id)
	return ok && math.Abs(mean-gray) <= 16
}

// Walk every crossed cell, including both neighbors at a corner. Paper
// and protected ink are hard boundaries even when the average is similar.
func hatchMean(r traceRaster, opt traceOptions, a, b point, clearance hatchMask, regions *hatchRegions, id int32) (float64, bool) {
	sum, count := 0.0, 0
	allowed := func(i int) bool {
		if r.lum[i] >= opt.WhiteThreshold || clearance.at(i) ||
			regions != nil && (!regions.active(i) || opt.HSL != nil && regions.labels[i] != id) {
			return false
		}
		sum += r.lum[i]
		count++
		return true
	}
	w, h := opt.WidthMM, opt.HeightMM
	// A shifted leg can leave the image. Pixel lookup clamps to the edge,
	// which would otherwise make the off-image segment appear printable.
	bounds := rect{0, 0, w, h}
	if !pointInRect(bounds, a) || !pointInRect(bounds, b) {
		return 0, false
	}
	a.y, b.y = h-a.y, h-b.y
	i, end := hatchPixelIndex(r, a.x, a.y, w, h), hatchPixelIndex(r, b.x, b.y, w, h)
	if !allowed(i) {
		return 0, false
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
		switch {
		case math.Abs(tx-ty) <= 1e-10:
			if !allowed(i+sx) || !allowed(i+sy) {
				return 0, false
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
		if !allowed(i) {
			return 0, false
		}
	}
	return sum / float64(count), true
}
