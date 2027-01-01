package main

import (
	"cmp"
	"context"
	"math"
	"slices"
)

func (g *placedGeometry) lineArcTolerance(cfg plotConfig) float64 {
	layer := g.scene.layers[0]
	w, h := rotatedDimensions(layer.src.Bounds().Dx(), layer.src.Bounds().Dy(), layer.pre.RotateSteps)
	return min(cfg.ArcTolerance, .25*min(layer.w/float64(w), layer.h/float64(h)))
}

// A round nib sweeps a capsule. Find the interval of a-b entering the
// rectangle along c-d or either round cap, in fractions of a-b.
func penContact(a, b, c, d point, radius float64) (float64, float64) {
	x, y := d.x-c.x, d.y-c.y
	length := math.Hypot(x, y)
	x, y = x/length, y/length
	local := func(p point) point {
		u, v := p.x-c.x, p.y-c.y
		return point{u*x + v*y, v*x - u*y}
	}
	_, _, lo, hi, ok := clipSegment(local(a), local(b), rect{0, -radius, length, radius})
	if !ok {
		lo, hi = 1, 0
	}
	dx, dy := b.x-a.x, b.y-a.y
	den := dx*dx + dy*dy
	for _, p := range [...]point{c, d} {
		u, v := p.x-a.x, p.y-a.y
		cross := u*dy - v*dx
		disc := radius*radius*den - cross*cross
		if disc <= 0 {
			continue
		}
		t, half := (u*dx+v*dy)/den, math.Sqrt(disc)/den
		if t+half > 0 && t-half < 1 {
			lo, hi = min(lo, max(0, t-half)), max(hi, min(1, t+half))
		}
	}
	return lo, hi
}

// Resolve within one bitmap only. Preserve the long structural stroke and
// trim the shorter one, rather than breaking an outline at every hatch tip.
// Reserve both arc error bounds and the device's 0.001 mm rounding grid.
func (g *placedGeometry) separateNibTracks(ctx context.Context, cfg plotConfig) error {
	l := g.local
	pens, z, err := l.pathInks(plotComponent{trace: g.trace, scene: g.scene}, cfg)
	if err != nil || pens == nil || !slices.ContainsFunc(pens, func(p int) bool { return p != pens[0] }) {
		return err
	}
	view := plotPreview{PathZ: z, Config: cfg}
	tol := g.lineArcTolerance(cfg)
	type track struct {
		length, radius float64
		pieces         [][]point
	}
	tracks := make([]track, len(l.paths))
	cell := 1.
	for i, p := range l.paths {
		r := float64(cfg.strokeWidth(pens[i], view.pressureBand(i), float32(cfg.PenWidth), 1))/2 + .001
		if len(p) >= 4 {
			r += tol + .002 // I/J rounding in addition to the endpoint
		}
		cell = max(cell, 4*r)
		tracks[i] = track{polylineLength(p), r, nil}
	}
	order := pathIndices(l.paths)
	slices.SortStableFunc(order, func(i, j int) int { return cmp.Compare(tracks[j].length, tracks[i].length) })
	type segment struct {
		a, b       point
		path, seen int
	}
	type key struct{ x, y int }
	grid := make(map[key][]int)
	var segments []segment
	// Samples on both segments are at most a quarter-cell away from
	// their closest points. A contact must lie in the same or adjacent cell.
	cells := func(a, b point, visit func(key)) {
		dx, dy := b.x-a.x, b.y-a.y
		n := max(1, int(math.Ceil(2*max(math.Abs(dx), math.Abs(dy))/cell)))
		prev := key{-1, -1}
		for k := range n + 1 {
			t := float64(k) / float64(n)
			q := key{int((a.x + t*dx) / cell), int((a.y + t*dy) / cell)}
			if q != prev {
				visit(q)
				prev = q
			}
		}
	}
	type interval struct{ lo, hi float64 }
	var cuts []interval
	stamp := 0
	changed := false
	for _, i := range order {
		path := l.paths[i]
		cuts = cuts[:0]
		for j, b := range path[1:] {
			if j&1023 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			a := path[j]
			stamp++
			cells(a, b, func(q key) {
				for y := q.y - 1; y <= q.y+1; y++ {
					for x := q.x - 1; x <= q.x+1; x++ {
						for _, id := range grid[key{x, y}] {
							s := &segments[id]
							if s.seen == stamp || pens[s.path] == pens[i] {
								continue
							}
							s.seen = stamp
							r := tracks[i].radius + tracks[s.path].radius
							if strokeDistanceSquared(a, b, s.a, s.b) >= r*r {
								continue
							}
							lo, hi := penContact(a, b, s.a, s.b, r)
							if lo < hi {
								cuts = append(cuts, interval{float64(j) + lo, float64(j) + hi})
							}
						}
					}
				}
			})
		}
		pieces := l.paths[i : i+1 : i+1]
		if len(cuts) > 0 {
			changed = true
			pieces = nil
			slices.SortFunc(cuts, func(a, b interval) int { return cmp.Compare(a.lo, b.lo) })
			at := func(t float64) point {
				k := int(t)
				a := path[k]
				u := t - float64(k)
				if u == 0 {
					return a
				}
				b := path[k+1]
				return point{a.x + (b.x-a.x)*u, a.y + (b.y-a.y)*u}
			}
			start := 0.
			for _, cut := range append(cuts, interval{float64(len(path) - 1), float64(len(path) - 1)}) {
				if cut.lo > start {
					p := make([]point, 1, int(cut.lo)-int(start)+2)
					p[0] = at(start)
					for k := int(start) + 1; float64(k) < cut.lo; k++ {
						p = append(p, path[k])
					}
					p = append(p, at(cut.lo))
					pieces = append(pieces, p)
				}
				start = max(start, cut.hi)
			}
			if n := len(pieces); n > 1 && samePoint(pieces[0][0], pieces[n-1][len(pieces[n-1])-1]) {
				pieces[0] = append(pieces[n-1], pieces[0][1:]...)
				pieces = pieces[:n-1]
			}
			// A trimmed tip still belongs to the original stroke. A split
			// creates extra pen-downs: reject isolated slivers between cuts.
			minimum := min(cfg.MinStrokeMM, tracks[i].radius)
			if len(pieces) > 1 {
				minimum = cfg.MinStrokeMM
			}
			pieces = slices.DeleteFunc(pieces, func(p []point) bool {
				return !reachesLength(p, max(.002, minimum))
			})
		}
		tracks[i].pieces = pieces
		for _, p := range pieces {
			for k, b := range p[1:] {
				a := p[k]
				id := len(segments)
				segments = append(segments, segment{a, b, i, 0})
				cells(a, b, func(q key) { grid[q] = append(grid[q], id) })
			}
		}
	}
	if changed {
		paths := make([][]point, 0, len(l.paths))
		sources := make([]int, 0, len(l.paths))
		g.preview.SegmentsBefore = 0
		for i, t := range tracks {
			for _, p := range t.pieces {
				paths = append(paths, p)
				sources = append(sources, l.sourceContour(i))
				g.preview.SegmentsBefore += len(p) - 1
			}
		}
		l.paths, l.sources, l.contours = paths, sources, len(paths)
	}
	return ctx.Err()
}
