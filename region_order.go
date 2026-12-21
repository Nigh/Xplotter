package main

import (
	"context"
	"math"
)

// Each proxy exposes the first entry and final exit to the travel planner.
func orderRegions(ctx context.Context, paths [][]point, contours int, ids []int, isolated []bool, start point, outlinesFirst bool) ([]int, error) {
	order := make([]int, 0, len(paths))
	var entries [][]point
	current := start
	if outlinesFirst {
		for i, p := range paths[:contours] {
			order = append(order, i)
			current = p[len(p)-1]
		}
	} else {
		entries = append(entries, paths[:contours]...)
	}
	reversible := len(entries)
	index := make(map[int]int)
	var groups [][]int
	for i, id := range ids {
		if i&4095 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		j, ok := index[id]
		if !ok {
			j = len(groups)
			index[id] = j
			groups = append(groups, nil)
		}
		groups[j] = append(groups[j], contours+i)
	}
	for _, group := range groups {
		last := paths[group[len(group)-1]]
		entries = append(entries, []point{paths[group[0]][0], last[len(last)-1]})
	}
	sequence := pathIndices(entries)
	if err := orderEntries(ctx, entries, sequence, current, reversible); err != nil {
		return nil, err
	}
	for _, i := range sequence {
		if i < reversible {
			order = append(order, i)
		} else {
			order = append(order, groups[i-reversible]...)
		}
	}
	// Compare the proxy tour with first-seen region order, not with the
	// interleaved input (which could revisit an island).
	for i, idx := range order {
		if idx == i {
			continue
		}
		original := make([]int, 0, len(paths))
		for i := range contours {
			original = append(original, i)
		}
		for _, g := range groups {
			original = append(original, g...)
		}
		home := point{plotHomeX, plotHomeY}
		if !routeCost(paths, order, 0, len(order), start, home).improves(routeCost(paths, original, 0, len(order), start, home)) {
			order = original
		}
		break
	}
	return optimizeOrder(ctx, paths, order, start, contours, ids, isolated)
}

// The preview counts gaps only. Also protect the move from the current
// position and the complete trip including the final G-code return.
type travelCost struct{ gaps, approach, home float64 }

func (c travelCost) improves(old travelCost) bool {
	const eps = 1e-9
	move := c.gaps + c.approach
	prev := old.gaps + old.approach
	return c.gaps <= old.gaps+eps && move <= prev+eps && move+c.home <= prev+old.home+eps &&
		(c.gaps < old.gaps-eps || move < prev-eps || move+c.home < prev+old.home-eps)
}

func (c *travelCost) add(edge, count int, a, b point) {
	d := math.Hypot(a.x-b.x, a.y-b.y)
	switch edge {
	case 0:
		c.approach = d
	case count:
		c.home = d
	default:
		c.gaps += d
	}
}

func routeCost(paths [][]point, route []int, offset, count int, prev, next point) (c travelCost) {
	for k, i := range route {
		a, b := strokeEnds(paths, i)
		c.add(offset+k, count, prev, a)
		prev = b
	}
	c.add(offset+len(route), count, prev, next)
	return c
}

// A regional pass is a run of parallel scan lines. Opposite directions
// belong to the same pass; cross-hatching must stay after primary strokes.
func samePass(paths [][]point, i, j, contours int, ids []int, isolated []bool) bool {
	i, j = strokeIndex(i), strokeIndex(j)
	if i < contours || j < contours {
		return i < contours && j < contours
	}
	if len(isolated) != 0 && (isolated[i-contours] || isolated[j-contours]) {
		return false
	}
	if len(ids) == 0 {
		return true
	}
	return ids[i-contours] == ids[j-contours] && parallelHatches(paths[i], paths[j])
}

// The first leg, not the chord across a Z, identifies the scan direction.
func parallelHatches(a, b []point) bool {
	direction := func(line []point) (float64, float64) {
		for i := 1; i < len(line); i++ {
			if !samePoint(line[i-1], line[i]) {
				return line[i].x - line[i-1].x, line[i].y - line[i-1].y
			}
		}
		return 0, 0
	}
	x, y := direction(a)
	u, v := direction(b)
	return (x != 0 || y != 0) && (u != 0 || v != 0) && math.Abs(x*v-y*u) <= 1e-7*math.Abs(x*u+y*v)
}

// Optimize each legal run without changing its neighbors. A nearest-end
// route can be worse than an existing zigzag, so compare both boundaries.
func optimizeOrder(ctx context.Context, paths [][]point, order []int, start point, contours int, ids []int, isolated []bool) ([]int, error) {
	n := len(order)
	before := func(i int) point {
		if i == 0 {
			return start
		}
		_, p := strokeEnds(paths, order[i-1])
		return p
	}
	after := func(i int) point {
		if i == n {
			return point{plotHomeX, plotHomeY}
		}
		p, _ := strokeEnds(paths, order[i])
		return p
	}
	var candidate []int
	for lo := 0; lo < n; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hi := lo + 1
		for hi < n && samePass(paths, order[lo], order[hi], contours, ids, isolated) {
			hi++
		}
		if hi-lo > 1 {
			run := order[lo:hi]
			candidate = append(candidate[:0], run...)
			if err := orderEntries(ctx, paths, candidate, before(lo), len(paths)); err != nil {
				return nil, err
			}
			prev, next := before(lo), after(hi)
			if routeCost(paths, candidate, lo, n, prev, next).improves(routeCost(paths, run, lo, n, prev, next)) {
				copy(run, candidate)
			}
		}
		lo = hi
	}

	// Bounded 2-opt: reversing both order and direction preserves every
	// interior gap. Only two edges change, including for a single stroke.
	const window = 24
	end := n
	for i := n - 1; i >= 0; i-- {
		if i&255 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if i+1 < n && !samePass(paths, order[i], order[i+1], contours, ids, isolated) {
			end = i + 1
		}
		prev := before(i)
		limit := min(end, i+window)
		// Spend extra probes only at long jumps, not every hatch row.
		a := after(i)
		if limit < end && math.Abs(prev.x-a.x)+math.Abs(prev.y-a.y) > 6 {
			limit = min(end, i+4*window)
		}
		for j := i; j < limit; j++ {
			a, b := after(i), before(j+1)
			next := after(j + 1)
			var old, flipped travelCost
			old.add(i, n, prev, a)
			old.add(j+1, n, b, next)
			flipped.add(i, n, prev, b)
			flipped.add(j+1, n, a, next)
			if flipped.improves(old) {
				for l, r := i, j; l <= r; l, r = l+1, r-1 {
					order[l], order[r] = ^order[r], ^order[l]
				}
			}
		}
	}

	// Leave shared clipped geometry untouched; negative indices request reversal.
	return order, nil
}
