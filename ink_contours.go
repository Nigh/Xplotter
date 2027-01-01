package main

import (
	"fmt"
	"math"
	"slices"
)

// Measure in bed millimetres. Resolve ties in favour of the later layer.
func nearestContour(lines [][]point, p point, limit2 float64) (int, point, float64) {
	best := -1
	var a, b point
	for i, line := range lines {
		for j := 1; j < len(line); j++ {
			if d := segmentDistanceSquared(p, line[j-1], line[j]); d <= limit2 {
				best, a, b, limit2 = i, line[j-1], line[j], d
			}
		}
	}
	dx, dy := b.x-a.x, b.y-a.y
	if dot := (p.x-a.x)*dx + (p.y-a.y)*dy; dot > 0 {
		t := min(1, dot/(dx*dx+dy*dy))
		a.x += t * dx
		a.y += t * dy
	}
	return best, a, limit2
}

type vectorSpan struct {
	end, passes int
	sources     []int // Original SVG path per retained centerline; nil for identity.
}

// Each SVG occupies a contiguous span of the trace. The remaining contours
// belong to the raster composite. Never resolve a raster anchor against an SVG.
func (part plotComponent) contourSpan(index int, id uint64) (artworkLayer, int, vectorSpan) {
	start, i := 0, 0
	for _, layer := range part.scene.layers {
		if svgArtworkFromImage(layer.src) == nil {
			continue
		}
		span := part.trace.vectorSpans[i]
		if index >= start && index < span.end || id != 0 && layer.id == id {
			return layer, start, span
		}
		start, i = span.end, i+1
	}
	return artworkLayer{}, start, vectorSpan{end: part.trace.ContourCount}
}

func (part plotComponent) contourAnchor(index int, p point, width float64) inkOverride {
	// Snap back to the unsimplified source, not the clipped fragment or
	// the cursor, which may be several screen pixels away from the line.
	_, q, _ := nearestContour(part.trace.Paths[index:index+1], p, math.Inf(1))
	f := part.scene.frame
	if layer, start, span := part.contourSpan(index, 0); layer.id != 0 {
		source := (index - start) / span.passes
		if span.sources != nil {
			source = span.sources[source]
		}
		u := (q.x - (layer.x - f.x)) / layer.w
		v := 1 - (q.y-(layer.y-f.y))/layer.h
		u, v = rotateInkPoint(u, v, -layer.pre.RotateSteps)
		return inkOverride{layerID: layer.id, svgPath: source, u: u, v: v}
	}
	// A raster edge can sit just outside the opaque pixels of a cutout.
	r := width / 4
	for _, d := range [...]point{{}, {r, 0}, {-r, 0}, {0, r}, {0, -r}} {
		_, id, u, v := part.scene.inkAt((q.x+d.x)/f.w, 1-(q.y+d.y)/f.h)
		if id != 0 {
			return inkOverride{layerID: id, u: u, v: v}
		}
	}
	return inkOverride{}
}

// Re-resolve against the original, unclipped trace. Splitting, filtering or
// reordering visible paths must not let a neighbouring stroke inherit a pen.
func (o inkOverride) contour(part plotComponent, width float64) int {
	if part.scene == nil || o.layerID == 0 {
		return -1
	}
	f := part.scene.frame
	layer, start, span := part.contourSpan(-1, o.layerID)
	end := span.end
	if start == end {
		return -1
	}
	var q point
	if layer.id != 0 {
		// Only lanes of the original SVG path can inherit this override.
		index := o.svgPath
		if span.sources != nil {
			var ok bool
			index, ok = slices.BinarySearch(span.sources, o.svgPath)
			if !ok {
				return -1
			}
		}
		start += index * span.passes
		if start >= end {
			return -1
		}
		end = start + span.passes
		u, v := rotateInkPoint(o.u, o.v, layer.pre.RotateSteps)
		q = point{layer.x - f.x + u*layer.w, layer.y - f.y + (1-v)*layer.h}
	} else {
		u, v, ok := part.scene.inkPosition(o.layerID, o.u, o.v)
		if !ok {
			return -1
		}
		q = point{u * f.w, (1 - v) * f.h}
	}
	i, _, _ := nearestContour(part.trace.Paths[start:end], q, width*width/4)
	if i < 0 {
		return -1
	}
	return start + i
}

func (a *appState) assignContour(v plotPreview, parts []plotComponent, p point, scale float64, tool, target string) bool {
	width := v.Config.PenWidth
	radius := max(5/scale, width/2)
	limit := radius * radius
	group, fragment, index := -1, -1, -1
	var hit point
	for i, g := range v.geometry.groups {
		if j, q, d := nearestContour(g.preview.ContourPaths, p, limit); j >= 0 {
			group, fragment, index, limit = i, j, g.local.sourceContour(j), d
			hit = point{q.x - g.origin.x, q.y - g.origin.y}
		}
	}
	if group < 0 {
		return false
	}
	part := parts[group]
	if part.scene.isLineArt() {
		if tool != "查看分配" {
			a.inkInfo.Set("线稿按 HSL 范围自动分笔，请编辑颜色范围")
			return true
		}
		sub := v.componentPreview(group)
		m := sub.Config.inks
		pen := m.pen(sub.penIndex(fragment))
		n := m.levelCount(pen.Hex)
		level := n - penLevel(sub.pressureBand(fragment), sub.Config.Pressure.Count, n)
		rule := a.inks.Peek().ruleNumber(part.trace.lineInks[index].rule)
		a.inkInfo.Set(fmt.Sprintf("线稿 · 范围 %d · %s · 第 %d 挡", rule, pen.label(), level))
		return true
	}
	next := *a.inks.Peek()
	matches := func(o inkOverride) bool { return o.contour(part, width) == index }
	active := a.drawingInks.Peek()
	hex, level, reason := active.contourHex, active.contourLevel, "全部轮廓"
	if hex == "" {
		hex, reason = active.pen(0).Hex, "默认笔"
	}
	if tool == "查看分配" {
		for _, o := range slices.Backward(active.contours) {
			if matches(o) {
				hex, level, reason = o.hex, o.level, "单轮廓"
				break
			}
		}
	} else {
		next.contours = slices.DeleteFunc(slices.Clone(next.contours), matches)
		if tool == "指定单轮廓" {
			if !next.enabled(target) {
				a.inkInfo.Set("请先启用这支画笔")
				return true
			}
			o := part.contourAnchor(index, hit, width)
			if !matches(o) {
				a.inkInfo.Set("未能定位这条轮廓，请点击线条的其他位置")
				return true
			}
			o.hex, o.level = target, a.inkLevel.Peek()
			next.contours = append(next.contours, o)
			hex, level, reason = target, o.level, "单轮廓"
		}
		a.inks.Set(&next)
	}
	if level == 0 {
		level = next.levelCount(hex)
	}
	a.inkInfo.Set(fmt.Sprintf("轮廓 · %s · %s · 第 %d 挡", next.pen(next.index(hex)).label(), reason, level))
	return true
}
