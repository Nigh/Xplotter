package main

import (
	"context"
	"math"
	"math/bits"
	"slices"
)

// Each pen already owns its pixels. Match arms on the unmodified graph,
// never by color or by which arm the scan happened to visit first.
// An entry is the outgoing direction for each incoming arm; 8 means lift.
type penJunctions map[int][8]uint8

func (j penJunctions) pair(ctx context.Context, edges []uint8, offsets [8]int, w int) {
	for i, e := range edges {
		if i&8191 == 0 && ctx.Err() != nil {
			return
		}
		if bits.OnesCount8(e) < 3 {
			continue
		}
		var tangent [8]point
		for arms := e; arms != 0; arms &= arms - 1 {
			d := bits.TrailingZeros8(arms)
			// Look past single-pixel stairs, stopping at the next node.
			p, k := i, d
			for range 4 {
				p += offsets[k]
				next := edges[p] &^ (1 << (7 - k))
				if bits.OnesCount8(next) != 1 {
					break
				}
				k = bits.TrailingZeros8(next)
			}
			x, y := float64(p%w-i%w), float64(p/w-i/w)
			if length := math.Hypot(x, y); length != 0 {
				tangent[d] = point{x / length, y / length}
			}
		}
		turn := [8]uint8{8, 8, 8, 8, 8, 8, 8, 8}
		for bits.OnesCount8(e) >= 2 {
			// All arms already meet at the very same pixel of this pen.
			// Prefer straight through, but even a sharp turn costs no new
			// ink. Leave only the odd arm for a separate pen-down.
			best, a, b := math.Inf(1), -1, -1
			for left := e; left != 0; left &= left - 1 {
				u := bits.TrailingZeros8(left)
				for right := left & (left - 1); right != 0; right &= right - 1 {
					v := bits.TrailingZeros8(right)
					dot := tangent[u].x*tangent[v].x + tangent[u].y*tangent[v].y
					if dot < best {
						best, a, b = dot, u, v
					}
				}
			}
			turn[a], turn[b] = uint8(b), uint8(a)
			e &^= 1<<a | 1<<b
		}
		j[i] = turn
	}
}

// The length control removes isolated marks, not the short edges of a
// connected drawing. Paths still include every junction before simplification.
func (j penJunctions) filter(ctx context.Context, paths [][]point, index func(point) int, minimum, width float64) ([][]point, error) {
	if minimum == 0 || len(paths) == 0 {
		return paths, ctx.Err()
	}
	if len(j) == 0 {
		return filterShortPaths(paths, minimum), ctx.Err()
	}
	// Suppress sub-nib terminal burrs on a long connected stroke, not
	// bridges between junctions. Leave deliberate teeth above half the
	// length cutoff intact even when a wide pen is selected.
	paths = slices.DeleteFunc(paths, func(p []point) bool {
		_, a := j[index(p[0])]
		_, b := j[index(p[len(p)-1])]
		return a != b && !reachesLength(p, min(minimum/2, width))
	})
	parent := make([]int, len(paths))
	lengths := make([]float64, len(paths))
	root := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	first := make(map[int]int, len(j))
	for i, path := range paths {
		parent[i] = i
		for k, p := range path {
			if k&4095 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			id := index(p)
			if _, ok := j[id]; !ok {
				continue
			}
			if other, ok := first[id]; ok {
				parent[root(i)] = root(other)
			} else {
				first[id] = i
			}
		}
	}
	for i, path := range paths {
		lengths[root(i)] += polylineLength(path)
	}
	out := paths[:0]
	for i, path := range paths {
		if lengths[root(i)]+1e-9 >= minimum {
			out = append(out, path)
		}
	}
	clear(paths[len(out):])
	return out, ctx.Err()
}
