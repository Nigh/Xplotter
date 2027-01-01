package main

import (
	"context"
	"errors"
	"math"
	"slices"
)

// Optional per-calculation counters; never shared between preview workers.
type geometryStatsKey struct{}
type geometryStats struct{ compose, measure, trace, simplify, clip, order, fit int }

// A published geometry, including its nested slices, is immutable. Paths are
// grouped in source order, but oriented as drawn. A fresh travel calculation
// recovers each original direction from localGeometry.reversed.
type plotGeometry struct {
	groups   []placedGeometry
	byRegion bool
	order    []int
}

type placedGeometry struct {
	trace   *traceResult
	scene   *canvasScene
	origin  point
	local   *localGeometry
	preview plotPreview // absolute, contours then hatches, no nested geometry
}

type localGeometry struct {
	paths    [][]point
	arcs     [][]fittedArc
	reversed []bool
	contours int
	sources  []int // original contour index per fragment; nil for identity
	ids      []int
	levels   []uint8
	isolated []bool
	maxID    int
	extent   rect // frame plus any samples or fitted curves protruding from it
	limited  bool // at least one candidate arc rejected at a bed boundary
}

func (v plotPreview) componentPreview(index int) plotPreview {
	return v.geometry.groups[index].preview
}

func (v plotPreview) reusableGroups(cfg plotConfig, bounds rect, count int, byRegion bool) ([]placedGeometry, bool) {
	old := v.Config
	oldBounds, _ := plotBounds(old)
	if v.geometry == nil || bounds != oldBounds || cfg.PenWidth != old.PenWidth ||
		cfg.ArcTolerance != old.ArcTolerance || cfg.MinStrokeMM != old.MinStrokeMM || cfg.Pressure.Count != old.Pressure.Count {
		return nil, false
	}
	groups := v.geometry.groups
	return groups, count > 0 && len(groups) == count && v.geometry.byRegion == byRegion &&
		cfg.OutlineFirst == old.OutlineFirst && cfg.inks == old.inks
}

func (g placedGeometry) matches(part plotComponent, cfg plotConfig) bool {
	prev := g.preview.Config
	// Only bitmap line art uses physical nib widths to trim paths.
	if (prev.inks != cfg.inks || prev.Pressure.Widths != cfg.Pressure.Widths) &&
		part.scene.isLineArt() && svgArtworkFromImage(part.scene.layers[0].src) == nil {
		return false
	}
	return g.trace == part.trace && math.Abs(prev.ImageWidth-part.frame.w) <= 1e-9 && math.Abs(prev.ImageHeight-part.frame.h) <= 1e-9
}

// Two imports may share their trace but have different local pen overrides.
// For a reused trace the local geometry already matches, so compare IDs only.
func (g placedGeometry) sameInkLayers(part plotComponent, m *inkMapping) bool {
	if g.scene == part.scene || m == nil || len(m.contours) == 0 {
		return true
	}
	return g.scene != nil && part.scene != nil && slices.EqualFunc(g.scene.layers, part.scene.layers,
		func(a, b artworkLayer) bool { return a.id == b.id })
}

func (l *localGeometry) sourceContour(i int) int {
	if l.sources != nil {
		return l.sources[i]
	}
	return i
}

func (l *localGeometry) pathInks(part plotComponent, cfg plotConfig) ([]int, []float64, error) {
	m, bands := cfg.inks, cfg.Pressure.Count
	var pens []int
	var heights []float64
	assign := func(i, pen, level int) {
		if pen != 0 {
			if pens == nil {
				pens = make([]int, len(l.paths))
			}
			pens[i] = pen
		}
		if level != 0 || len(l.levels) != 0 {
			if heights == nil {
				heights = make([]float64, len(l.paths))
				for j := range heights {
					heights[j] = cfg.PenDownZ
				}
			}
			heights[i] = cfg.pressureZ(level)
		}
	}
	lineArt := part.scene.isLineArt()
	inks := part.trace.inks
	type hatch struct {
		pen    int
		levels [4]int
	}
	var byRule []hatch
	if m != nil && (lineArt || inks != nil && len(l.paths) > l.contours) {
		byRule = make([]hatch, len(m.rules))
		for i, rule := range m.rules {
			pen, n := m.index(rule.hex), m.levelCount(rule.hex)
			if pen < 0 || n > bands || rule.levels == 0 || rule.levels>>n != 0 {
				return nil, nil, errPenAssignment
			}
			byRule[i] = hatch{pen, rule.pressureMap(n, bands)}
		}
	}
	if lineArt {
		for i := range l.contours {
			ink := part.trace.lineInks[l.sourceContour(i)]
			if int(ink.band) >= bands || ink.rule < 0 || ink.rule > len(byRule) {
				return nil, nil, errPenAssignment
			}
			if ink.rule == 0 {
				if len(byRule) != 0 || m != nil && len(m.colors) != 1 {
					return nil, nil, errPenAssignment
				}
				assign(i, 0, int(ink.band))
			} else {
				r := byRule[ink.rule-1]
				assign(i, r.pen, r.levels[ink.band])
			}
		}
		return pens, heights, nil
	}
	if m != nil && l.contours > 0 && (m.contourHex != "" || len(m.contours) != 0) {
		type stroke struct{ pen, band int }
		contour := func(hex string, level int) stroke {
			if hex == "" {
				return stroke{}
			}
			n := m.levelCount(hex)
			if level < 0 || level > n || n > bands {
				return stroke{pen: -1}
			}
			if level == 0 {
				level = n
			}
			return stroke{m.index(hex), penLevel(n-level, n, bands)}
		}
		base := contour(m.contourHex, m.contourLevel)
		byContour := make(map[int]stroke)
		for _, o := range m.contours {
			if i := o.contour(part, cfg.PenWidth); i >= 0 {
				byContour[i] = contour(o.hex, o.level)
			}
		}
		for i := range l.contours {
			s, ok := byContour[l.sourceContour(i)]
			if !ok {
				s = base
			}
			if s.pen < 0 {
				return nil, nil, errPenAssignment
			}
			assign(i, s.pen, s.band)
		}
	}
	if m == nil || inks == nil || len(l.paths) == l.contours {
		for i, level := range l.levels {
			assign(l.contours+i, 0, int(level))
		}
		return pens, heights, nil
	}
	if len(l.ids) != len(l.paths)-l.contours {
		return nil, nil, errPenAssignment
	}
	for i, id := range l.ids {
		if id <= 0 || id >= len(inks.rules) || inks.rules[id] <= 0 || inks.rules[id] > len(byRule) {
			return nil, nil, errPenAssignment
		}
		r := byRule[inks.rules[id]-1]
		var band uint8
		if len(l.levels) != 0 {
			band = l.levels[i]
		}
		assign(l.contours+i, r.pen, r.levels[band])
	}
	return pens, heights, nil
}

// The UI may publish a placement synchronously only if no group needs
// clipping, fitting or ordering. Preparation still validates all inputs.
func (v plotPreview) canPlace(parts []plotComponent, cfg plotConfig, byRegion bool) bool {
	bounds, ok := plotBounds(cfg)
	if !ok || validateConfig(cfg) != nil {
		return false
	}
	cached, keepOrder := v.reusableGroups(cfg, bounds, len(parts), byRegion)
	if !keepOrder {
		return false
	}
	offset := cfg.placementOffset()
	for i, part := range parts {
		f, group := part.frame, cached[i]
		origin := point{f.x + offset.x, f.y + offset.y}
		if !finite(origin.x) || !finite(origin.y) || !group.matches(part, cfg) || !group.sameInkLayers(part, cfg.inks) ||
			group.origin != origin && !group.canTranslate(origin, bounds, f) {
			return false
		}
	}
	return true
}

func prepareComponents(ctx context.Context, parts []plotComponent, cfg plotConfig, byRegion bool, previous plotPreview) (plotPreview, error) {
	if ctx == nil {
		return plotPreview{}, errors.New("nil plot context")
	}
	if err := ctx.Err(); err != nil {
		return plotPreview{}, err
	}
	if err := validateConfig(cfg); err != nil {
		return plotPreview{}, err
	}
	bounds, ok := plotBounds(cfg)
	if !ok {
		return plotPreview{}, errors.New("work area and safe bed area do not overlap")
	}
	old := previous.Config
	cached, keepOrder := previous.reusableGroups(cfg, bounds, len(parts), byRegion)
	moved := cfg.CurrentX != old.CurrentX || cfg.CurrentY != old.CurrentY
	sameHeights := old.PenDownZ == cfg.PenDownZ && old.Pressure.ExtraZ == cfg.Pressure.ExtraZ
	reclipped, changedCounts := false, false
	base := 0
	offset := cfg.placementOffset()
	geometry := &plotGeometry{groups: make([]placedGeometry, len(parts)), byRegion: byRegion}
	for i, part := range parts {
		f := part.frame
		origin := point{f.x + offset.x, f.y + offset.y}
		if !finite(origin.x) || !finite(origin.y) || !finite(f.w) || !finite(f.h) || f.w <= 0 || f.h <= 0 {
			return plotPreview{}, errors.New("invalid component frame")
		}
		group := &geometry.groups[i]
		// Prefer the same slot. Repeated imports can share a trace pointer.
		match := -1
		for k := range cached {
			j := (i + k) % len(cached)
			if cached[j].matches(part, cfg) {
				match = j
				break
			}
		}
		samePens := match >= 0 && old.inks == cfg.inks && cached[match].sameInkLayers(part, cfg.inks)
		keepOrder = keepOrder && match == i && samePens
		if match >= 0 {
			*group = cached[match]
			if group.origin != origin {
				moved = true
				if group.canTranslate(origin, bounds, f) {
					group.origin = origin
					if err := group.place(ctx); err != nil {
						return plotPreview{}, err
					}
				} else {
					reclipped = true
					*group = placedGeometry{}
				}
			}
		}
		if group.local == nil {
			samePens = false
			group.trace, group.origin, group.scene = part.trace, origin, part.scene
			if err := group.prepare(ctx, f, cfg, bounds); err != nil {
				return plotPreview{}, err
			}
			if match >= 0 {
				prev := cached[match].local
				changedCounts = changedCounts || prev.contours != group.local.contours || len(prev.paths) != len(group.local.paths)
			}
		}
		group.scene = part.scene
		l := group.local
		if !samePens || !sameHeights {
			pens, heights, err := l.pathInks(part, cfg)
			if err != nil {
				return plotPreview{}, err
			}
			group.preview.PenIndices, group.preview.PathZ = pens, heights
		}
		if len(l.ids) > 0 && (group.preview.RegionIDs == nil || !keepOrder) {
			group.preview.RegionIDs = make([]int, len(l.paths))
			for j, id := range l.ids {
				if id > 0 {
					id += base
				}
				group.preview.RegionIDs[l.contours+j] = id
			}
		}
		base += l.maxID
		group.preview.Config = cfg
		group.preview.Config.ImageX, group.preview.Config.ImageY = f.x, f.y
		group.preview.Config.ImageWidth, group.preview.Config.ImageHeight, group.preview.Config.ImageScale = f.w, f.h, max(f.w, f.h)
	}
	if keepOrder {
		geometry.order = previous.geometry.order
		if reclipped {
			// The old permutation is meaningful only while clipping has not
			// split or removed strokes. Static drawing does not need a tour.
			if changedCounts {
				n, _ := geometry.counts()
				geometry.order = make([]int, n)
				for i := range geometry.order {
					geometry.order[i] = i
				}
			}
			return geometry.applyOrder(ctx, cfg, true)
		}
		if sameHeights {
			if !moved {
				previous.geometry, previous.Config = geometry, cfg
				return previous, nil
			}
			return geometry.preview(ctx, cfg, true, &previous)
		}
		return geometry.preview(ctx, cfg, moved || previous.orderDirty, nil)
	}
	return geometry.reorder(ctx, cfg)
}

func localBounds(bounds rect, origin point) rect {
	return rect{bounds.minX - origin.x, bounds.minY - origin.y, bounds.maxX - origin.x, bounds.maxY - origin.y}
}

func (g placedGeometry) canTranslate(origin point, bounds rect, frame artworkLayer) bool {
	if g.preview.OutSegments != 0 || g.local.limited {
		return false
	}
	r := g.local.extent
	r.include(point{frame.w, frame.h})
	for _, p := range [...]point{g.origin, origin} {
		if p.x+r.minX <= bounds.minX || p.y+r.minY <= bounds.minY || p.x+r.maxX >= bounds.maxX || p.y+r.maxY >= bounds.maxY {
			return false
		}
	}
	return true
}

func (g *placedGeometry) prepare(ctx context.Context, frame artworkLayer, cfg plotConfig, bounds rect) error {
	t := g.trace
	if g.scene.isLineArt() && (len(t.lineInks) != t.ContourCount || t.ContourCount != len(t.Paths)) {
		return errPenAssignment
	}
	if t.ContourCount < 0 || t.ContourCount > len(t.Paths) {
		return errors.New("invalid contour path count")
	}
	hatches := len(t.Paths) - t.ContourCount
	if len(t.ids) > 0 && len(t.ids) != hatches {
		return errors.New("invalid hatch region count")
	}
	if (cfg.Pressure.Count > 1 || len(t.levels) > 0) && len(t.levels) != hatches {
		return errors.New("排线笔压与路径数量不一致")
	}
	stats, _ := ctx.Value(geometryStatsKey{}).(*geometryStats)
	l := &localGeometry{paths: make([][]point, 0, len(t.Paths)), extent: rect{0, 0, frame.w, frame.h}}
	g.local = l
	for _, id := range t.ids {
		l.maxID = max(l.maxID, id)
	}
	// Simplify and clip in component coordinates: a cold calculation and a
	// translated cache hit must agree even at a curve simplification threshold.
	b := localBounds(bounds, g.origin)
	tolerance := math.Min(cfg.PenWidth/4, cfg.ArcTolerance/2)
	// Bitmap line art is already filtered by connected ink, before
	// splitting paths at pressure changes. Only recheck clipped strokes.
	rasterLines := g.scene.isLineArt() && svgArtworkFromImage(g.scene.layers[0].src) == nil
	if rasterLines {
		tolerance = 0
	}
	for i, line := range t.Paths {
		if len(line) < 2 {
			continue
		}
		contained := true
		for j, p := range line {
			if j&8191 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			if !finite(p.x) || !finite(p.y) || p.x < -1e-6 || p.y < -1e-6 || p.x > frame.w+1e-6 || p.y > frame.h+1e-6 {
				return errors.New("path coordinate outside image or not finite")
			}
			l.extent.include(p)
			contained = contained && p.x >= b.minX && p.x <= b.maxX && p.y >= b.minY && p.y <= b.maxY
		}
		if stats != nil {
			stats.simplify++
		}
		simple, err := simplify(ctx, line, tolerance)
		if err != nil {
			return err
		}
		if stats != nil {
			stats.clip++
		}
		var inside, outside [][]point
		// Clipping also removes zero-length segments. Preserve that behavior.
		for j := 1; contained && j < len(simple); j++ {
			contained = !samePoint(simple[j-1], simple[j])
		}
		if contained {
			inside = [][]point{simple}
		} else {
			inside, outside, err = clipPolyline(ctx, simple, b)
			if err != nil {
				return err
			}
		}
		for _, poly := range outside {
			g.preview.OutSegments += len(poly) - 1
			for j, p := range poly {
				poly[j] = placedPoint(p, g.origin)
			}
		}
		if i < t.ContourCount {
			g.preview.OutOfBoundsContours = append(g.preview.OutOfBoundsContours, outside...)
		} else {
			g.preview.OutOfBoundsHatches = append(g.preview.OutOfBoundsHatches, outside...)
		}
		for _, stroke := range inside {
			if (!rasterLines || len(outside) > 0) && !reachesLength(stroke, cfg.MinStrokeMM) {
				continue
			}
			l.paths = append(l.paths, stroke)
			g.preview.SegmentsBefore += len(stroke) - 1
			if i < t.ContourCount {
				if l.sources == nil && l.contours != i {
					l.sources = make([]int, l.contours, t.ContourCount)
					for j := range l.sources {
						l.sources[j] = j
					}
				}
				if l.sources != nil {
					l.sources = append(l.sources, i)
				}
				l.contours++
				continue
			}
			if len(t.levels) > 0 {
				level := t.levels[i-t.ContourCount]
				if int(level) >= cfg.Pressure.Count {
					return errors.New("排线笔压档位超出范围")
				}
				l.levels = append(l.levels, level)
			}
			if len(t.ids) > 0 {
				l.ids = append(l.ids, t.ids[i-t.ContourCount])
				l.isolated = append(l.isolated, len(outside) > 0 && !parallelHatches(line, stroke))
			}
		}
	}
	if rasterLines && cfg.inks != nil && len(cfg.inks.colors) > 1 {
		if err := g.separateNibTracks(ctx, cfg); err != nil {
			return err
		}
	}
	g.preview.SegmentsAfter = g.preview.SegmentsBefore
	return g.place(ctx)
}

func placedPoint(p, origin point) point {
	return point{origin.x + p.x, origin.y + p.y}
}

func placedArcs(local []fittedArc, origin point) []fittedArc {
	if len(local) == 0 || origin == (point{}) {
		return local
	}
	arcs := slices.Clone(local)
	for i := range arcs {
		a := &arcs[i]
		a.startPoint = placedPoint(a.startPoint, origin)
		a.endPoint = placedPoint(a.endPoint, origin)
		a.center = placedPoint(a.center, origin)
	}
	return arcs
}

func (g *placedGeometry) place(ctx context.Context) error {
	l := g.local
	p := &g.preview
	p.Paths = make([][]point, len(l.paths))
	p.ArcPaths = make([][]fittedArc, len(l.paths))
	// One allocation for the moved group's points. Full slice expressions
	// keep an append to one stroke from overwriting its neighbor.
	points := make([]point, p.SegmentsBefore+len(l.paths))
	for i, line := range l.paths {
		if i&1023 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		p.Paths[i], points = points[:len(line):len(line)], points[len(line):]
		for j, v := range line {
			p.Paths[i][j] = placedPoint(v, g.origin)
		}
		if l.arcs != nil {
			p.ArcPaths[i] = placedArcs(l.arcs[i], g.origin)
		}
	}
	g.splitPaths()
	return nil
}

func (g *placedGeometry) splitPaths() {
	p, n := &g.preview, g.local.contours
	p.ContourPaths, p.HatchPaths = p.Paths[:n:n], p.Paths[n:]
	p.ContourArcPaths, p.HatchArcPaths = p.ArcPaths[:n:n], p.ArcPaths[n:]
}

func (v plotPreview) ordered(ctx context.Context) (plotPreview, error) {
	if !v.orderDirty {
		return v, nil
	}
	geometry := *v.geometry
	geometry.groups = slices.Clone(geometry.groups)
	return geometry.reorder(ctx, v.Config)
}

// Traversal indices always address all contours first, followed by all hatches.
func (g *plotGeometry) counts() (n, contours int) {
	for _, group := range g.groups {
		n += len(group.local.paths)
		contours += group.local.contours
	}
	return n, contours
}

func (g *plotGeometry) reorder(ctx context.Context, cfg plotConfig) (plotPreview, error) {
	if err := ctx.Err(); err != nil {
		return plotPreview{}, err
	}
	stats, _ := ctx.Value(geometryStatsKey{}).(*geometryStats)
	n, contours := g.counts()
	inside := make([][]point, n)
	var ids []int
	var isolated []bool
	c, h := 0, contours
	for i := range g.groups {
		group := &g.groups[i]
		l := group.local
		for j, stroke := range group.preview.Paths {
			if l.reversed != nil && l.reversed[j] {
				stroke = slices.Clone(stroke)
				slices.Reverse(stroke)
			}
			if j < l.contours {
				inside[c+j] = stroke
			} else {
				inside[h+j-l.contours] = stroke
			}
		}
		if len(l.ids) > 0 {
			if ids == nil {
				ids, isolated = make([]int, n-contours), make([]bool, n-contours)
			}
			copy(isolated[h-contours:], l.isolated)
			copy(ids[h-contours:], group.preview.RegionIDs[l.contours:])
		}
		c, h = c+l.contours, h+len(l.paths)-l.contours
	}
	if stats != nil {
		stats.order++
	}
	start := point{cfg.CurrentX, cfg.CurrentY}
	var err error
	if g.byRegion && len(ids) > 0 {
		g.order, err = orderRegions(ctx, inside, contours, ids, isolated, start, cfg.OutlineFirst)
	} else if cfg.OutlineFirst && contours > 0 && n > contours {
		g.order, err = optimizeOrder(ctx, inside, pathIndices(inside), start, contours, nil, nil)
	} else {
		g.order, err = orderPaths(ctx, inside, start)
	}
	if err != nil {
		return plotPreview{}, err
	}
	return g.applyOrder(ctx, cfg, false)
}

func (g *plotGeometry) applyOrder(ctx context.Context, cfg plotConfig, dirty bool) (plotPreview, error) {
	stats, _ := ctx.Value(geometryStatsKey{}).(*geometryStats)
	n, contours := g.counts()
	reversed := make([]bool, n)
	for _, index := range g.order {
		reversed[strokeIndex(index)] = index < 0
	}
	bounds, _ := plotBounds(cfg)
	c, h := 0, contours
	for i := range g.groups {
		group := &g.groups[i]
		if !dirty || group.local.arcs == nil {
			if err := group.orient(ctx, c, h, reversed, localBounds(bounds, group.origin), stats); err != nil {
				return plotPreview{}, err
			}
		}
		c, h = c+group.local.contours, h+len(group.local.paths)-group.local.contours
	}
	return g.preview(ctx, cfg, dirty, nil)
}

// Copy on write only when the chosen direction differs. A reversed arc fit
// can split at different samples, so negating the sweep would be incorrect.
func (g *placedGeometry) orient(ctx context.Context, c, h int, reversed []bool, bounds rect, stats *geometryStats) error {
	l, p := g.local, &g.preview
	tolerance := p.Config.ArcTolerance
	if g.scene.isLineArt() && svgArtworkFromImage(g.scene.layers[0].src) == nil {
		tolerance = g.lineArcTolerance(p.Config)
	}
	fresh := l.arcs == nil
	if fresh {
		l.arcs = make([][]fittedArc, len(l.paths))
		l.reversed = make([]bool, len(l.paths))
	}
	copied := false
	for i := range l.paths {
		if i&1023 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		index := c + i
		if i >= l.contours {
			index = h + i - l.contours
		}
		flip := reversed[index] != l.reversed[i]
		if !fresh && !flip {
			continue
		}
		if !fresh {
			if !copied {
				clone := *l
				clone.paths, clone.arcs, clone.reversed = slices.Clone(l.paths), slices.Clone(l.arcs), slices.Clone(l.reversed)
				l, g.local = &clone, &clone
				p.Paths, p.ArcPaths = slices.Clone(p.Paths), slices.Clone(p.ArcPaths)
				g.splitPaths()
				copied = true
			}
			p.Paths[i] = slices.Clone(p.Paths[i])
			for _, arc := range l.arcs[i] {
				p.SegmentsAfter += arc.end - arc.start - 1
			}
		}
		if flip {
			// Unclipped strokes may still reference the source trace.
			l.paths[i] = slices.Clone(l.paths[i])
			slices.Reverse(l.paths[i])
			slices.Reverse(p.Paths[i])
			l.reversed[i] = reversed[index]
		}
		if len(l.paths[i]) < 4 {
			continue
		}
		if stats != nil {
			stats.fit++
		}
		arcs, err := fitBoundedArcs(ctx, l.paths[i], tolerance, bounds, &l.limited)
		if err != nil {
			return err
		}
		l.arcs[i], p.ArcPaths[i] = arcs, placedArcs(arcs, g.origin)
		for _, arc := range arcs {
			l.extent.includeArc(arc)
			p.SegmentsAfter -= arc.end - arc.start - 1
		}
	}
	return nil
}

// Stable counting sort preserves signed directions and each pen's tour.
// Never overwrite order: a reclipped preview may still share the old slice.
func groupByPen(order, pens []int, colors int) []int {
	next := make([]int, colors)
	sorted, last := true, 0
	for _, index := range order {
		pen := pens[strokeIndex(index)]
		next[pen]++
		sorted = sorted && pen >= last
		last = pen
	}
	if sorted {
		return order
	}
	total := 0
	for i, count := range next {
		next[i], total = total, total+count
	}
	out := make([]int, len(order))
	for _, index := range order {
		pen := pens[strokeIndex(index)]
		out[next[pen]] = index
		next[pen]++
	}
	return out
}

func (g *plotGeometry) preview(ctx context.Context, cfg plotConfig, dirty bool, reuse *plotPreview) (plotPreview, error) {
	v := plotPreview{Config: cfg, geometry: g, orderDirty: dirty}
	if reuse != nil {
		v.RegionIDs, v.PathZ, v.PenIndices = reuse.RegionIDs, reuse.PathZ, reuse.PenIndices
	}
	n, contours := g.counts()
	var lines [][]point
	var arcs [][]fittedArc
	if len(g.groups) == 1 {
		lines, arcs = g.groups[0].preview.Paths, g.groups[0].preview.ArcPaths
	} else {
		lines, arcs = make([][]point, n), make([][]fittedArc, n)
	}
	v.ContourPaths, v.HatchPaths = lines[:contours:contours], lines[contours:]
	v.ContourArcPaths, v.HatchArcPaths = arcs[:contours:contours], arcs[contours:]
	var ids, pens []int
	var heights []float64
	c, h := 0, 0
	for _, group := range g.groups {
		p := group.preview
		if len(g.groups) > 1 {
			copy(v.ContourPaths[c:], p.ContourPaths)
			copy(v.ContourArcPaths[c:], p.ContourArcPaths)
			copy(v.HatchPaths[h:], p.HatchPaths)
			copy(v.HatchArcPaths[h:], p.HatchArcPaths)
		}
		if reuse == nil && p.RegionIDs != nil {
			if ids == nil {
				ids = make([]int, n)
			}
			copy(ids[contours+h:], p.RegionIDs[len(p.ContourPaths):])
		}
		if reuse == nil && p.PenIndices != nil {
			if len(g.groups) == 1 {
				pens = p.PenIndices
			} else {
				if pens == nil {
					pens = make([]int, n)
				}
				copy(pens[c:], p.PenIndices[:len(p.ContourPaths)])
				copy(pens[contours+h:], p.PenIndices[len(p.ContourPaths):])
			}
		}
		if reuse == nil && p.PathZ != nil {
			if heights == nil {
				heights = make([]float64, n)
				for i := range heights {
					heights[i] = cfg.PenDownZ
				}
			}
			copy(heights[c:], p.PathZ[:len(p.ContourPaths)])
			copy(heights[contours+h:], p.PathZ[len(p.ContourPaths):])
		}
		v.OutOfBoundsContours = append(v.OutOfBoundsContours, p.OutOfBoundsContours...)
		v.OutOfBoundsHatches = append(v.OutOfBoundsHatches, p.OutOfBoundsHatches...)
		v.SegmentsBefore += p.SegmentsBefore
		v.SegmentsAfter += p.SegmentsAfter
		v.OutSegments += p.OutSegments
		c, h = c+len(p.ContourPaths), h+len(p.HatchPaths)
	}
	if n == 0 && v.OutSegments == 0 {
		return plotPreview{}, ErrNoPaths
	}
	v.Paths, v.ArcPaths = make([][]point, n), make([][]fittedArc, n)
	if ids != nil {
		v.RegionIDs = make([]int, n)
	}
	if heights != nil {
		v.PathZ = make([]float64, n)
	}
	if pens != nil {
		g.order = groupByPen(g.order, pens, len(cfg.inks.colors))
		v.PenIndices = make([]int, n)
	}
	for i, index := range g.order {
		if i&4095 == 0 && ctx.Err() != nil {
			return plotPreview{}, ctx.Err()
		}
		j := strokeIndex(index)
		v.Paths[i], v.ArcPaths[i] = lines[j], arcs[j]
		if ids != nil {
			v.RegionIDs[i] = ids[j]
		}
		if heights != nil {
			v.PathZ[i] = heights[j]
		}
		if pens != nil {
			v.PenIndices[i] = pens[j]
		}
	}
	return v, nil
}
