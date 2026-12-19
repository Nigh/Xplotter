package main

import (
	"context"
	"errors"
	"math"
)

// Offset only the contour layer, before hatch clearance and travel planning.
func expandContours(ctx context.Context, paths [][]point, opt traceOptions) ([][]point, error) {
	n := opt.ContourPasses
	if n == 0 || n == 1 {
		return paths, nil
	}
	if n < 1 || n > 3 || opt.PenWidthMM <= 0 || !finite(opt.PenWidthMM) {
		return nil, errors.New("轮廓粗细须为 1–3 笔，笔尖线宽必须为正数")
	}
	half := float64(n-1) * opt.PenWidthMM / 2
	out := make([][]point, 0, n*len(paths))
	for _, line := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(line) < 2 {
			continue
		}
		closed := len(line) > 2 && samePoint(line[0], line[len(line)-1])
		lanes := out[len(out) : len(out)+n]
		for j := range lanes {
			lanes[j] = make([]point, len(line))
		}
		out = out[:len(out)+n]
		var prev point
		if closed {
			prev = unitNormal(line[len(line)-2], line[0])
		}
		for i, p := range line {
			if i&4095 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if !finite(p.x) || !finite(p.y) || p.x < -1e-6 || p.y < -1e-6 || p.x > opt.WidthMM+1e-6 || p.y > opt.HeightMM+1e-6 {
				return nil, errors.New("path coordinate outside image or not finite")
			}
			if closed && i == len(line)-1 {
				for _, lane := range lanes {
					lane[i] = lane[0]
				}
				break
			}
			next := prev
			if i+1 < len(line) {
				next = unitNormal(p, line[i+1])
			}
			if prev == (point{}) {
				prev = next
			}
			// Intersect adjacent offsets. Limit the miter to two nib widths at cusps.
			divisor := max(.5, 1+prev.x*next.x+prev.y*next.y)
			normal := point{(prev.x + next.x) / divisor, (prev.y + next.y) / divisor}
			prev = next
			// Keep all lanes together at the image edge instead of stacking ink there.
			mx, my := min(opt.WidthMM/2, half*math.Abs(normal.x)), min(opt.HeightMM/2, half*math.Abs(normal.y))
			cx, cy := min(opt.WidthMM-mx, max(mx, p.x)), min(opt.HeightMM-my, max(my, p.y))
			for j, lane := range lanes {
				delta := float64(j)*opt.PenWidthMM - half
				lane[i] = point{min(opt.WidthMM, max(0, cx+delta*normal.x)), min(opt.HeightMM, max(0, cy+delta*normal.y))}
			}
		}
	}
	return out, nil
}

func unitNormal(a, b point) point {
	dx, dy := b.x-a.x, b.y-a.y
	length := math.Hypot(dx, dy)
	if length == 0 {
		return point{}
	}
	return point{-dy / length, dx / length}
}
