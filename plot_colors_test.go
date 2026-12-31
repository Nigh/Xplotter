package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func colorPlotConfig() plotConfig {
	cfg := defaultPlotConfig()
	cfg.PenDownZ = 1
	cfg.Pressure.Count, cfg.Pressure.Gray[1], cfg.Pressure.ExtraZ[0] = 2, 150, 1.25
	cfg.inks = &inkMapping{colors: slices.Clone(initialColors), profiles: make(map[string]penProfile)}
	for _, c := range cfg.inks.colors {
		cfg.inks.profiles[c.Hex] = penProfile{Depths: depthSelection{Count: 2, Ticks: [4]int{20, 0}}}
	}
	cfg.inks.rules = []hatchRule{
		{hslRange{350, 10, 0, 100, 0, 100}, "#0000FF", 3},
		{hslRange{210, 270, 0, 100, 0, 100}, "#FF0000", 3},
		{hslRange{90, 150, 0, 100, 0, 100}, "#000000", 3},
	}
	return cfg
}

func TestColorGroupingKeepsSignedDirections(t *testing.T) {
	order := []int{^0, 3, ^4, 2, ^1, 5}
	got := groupByPen(order, []int{2, 0, 2, 1, 0, 1}, 3)
	if !slices.Equal(got, []int{^4, ^1, 3, 5, ^0, 2}) || !slices.Equal(order, []int{^0, 3, ^4, 2, ^1, 5}) {
		t.Fatalf("directions or shared itinerary changed: grouped=%v original=%v", got, order)
	}
}

func TestColorPlotOrderAndMetadata(t *testing.T) {
	trace := &traceResult{
		Paths: [][]point{
			{{0, 11}, {18, 11}}, translationCurve(), {{16, 1}, {0, 1}},
			{{17, 12}, {1, 12}, {1, 16}, {17, 16}}, {{0, 18}, {16, 18}},
		},
		ContourCount: 1, ids: []int{1, 2, 1, 3}, levels: []uint8{1, 0, 0, 1},
		inks: &inkRegions{rules: []int{0, 1, 2, 3}},
	}
	for _, regional := range []bool{false, true} {
		for _, outlines := range []bool{false, true} {
			cfg := colorPlotConfig()
			cfg.OutlineFirst = outlines
			parts := []plotComponent{
				{frame: artworkLayer{x: 20, y: 100, w: 20, h: 20}, trace: trace},
				{frame: artworkLayer{x: 110, y: 123, w: 20, h: 20}, trace: trace},
			}
			plainCfg := cfg
			plainCfg.inks = nil
			plain, err := prepareComponents(t.Context(), parts, plainCfg, regional, plotPreview{})
			if err != nil {
				t.Fatal(err)
			}
			var stats geometryStats
			ctx := context.WithValue(t.Context(), geometryStatsKey{}, &stats)
			if plain.canPlace(parts, cfg, regional) {
				t.Fatal("reused previous itinerary after changing mapping")
			}
			v, err := prepareComponents(ctx, parts, cfg, regional, plain)
			if err != nil || stats != (geometryStats{order: 1}) {
				t.Fatalf("mapping change: %+v, %v", stats, err)
			}
			for i := range parts {
				p := v.componentPreview(i)
				if !slices.Equal(p.PenIndices, []int{0, 2, 1, 2, 0}) || len(p.ArcPaths[1]) == 0 || plain.componentPreview(i).PenIndices != nil {
					t.Fatalf("component %d: pens %v, arcs %v", i, p.PenIndices, p.ArcPaths[1])
				}
			}
			// Global region IDs differ across copies. Each pen must retain the
			// travel planner's exact itinerary, including reversals and arc fits.
			penForID := [...]int{0, 2, 1, 0, 2, 1, 0}
			k := 0
			for pen := range cfg.inks.colors {
				for i, id := range plain.RegionIDs {
					if penForID[id] != pen {
						continue
					}
					if v.penIndex(k) != pen || v.RegionIDs[k] != id || v.PathZ[k] != plain.PathZ[i] ||
						!slices.Equal(v.Paths[k], plain.Paths[i]) || !slices.Equal(v.ArcPaths[k], plain.ArcPaths[i]) {
						t.Fatalf("regional=%v outlines=%v stroke %d lost direction, pressure, arc or pen %d", regional, outlines, i, pen)
					}
					k++
				}
			}
			if k != 10 || !slices.Equal(v.PenIndices, []int{0, 0, 0, 0, 1, 1, 2, 2, 2, 2}) {
				t.Fatalf("output pens %v", v.PenIndices)
			}
			parts[0].frame.x += 8
			stats = geometryStats{}
			moved, err := prepareComponents(ctx, parts, cfg, regional, v)
			if err != nil || stats != (geometryStats{}) || !moved.orderDirty || !slices.Equal(moved.PenIndices, v.PenIndices) {
				t.Fatalf("safe move: %v %+v %v", moved.PenIndices, stats, err)
			}
			checkColdGeometry(t, parts, moved)
			cfg.Pressure.ExtraZ[0] = 1.4
			parts[0].frame.x = -2
			cut, err := prepareComponents(ctx, parts, cfg, regional, moved)
			if err != nil {
				t.Fatal(err)
			}
			p := cut.componentPreview(0)
			if !cut.orderDirty || !slices.Equal(p.PenIndices, []int{0, 2, 1, 2, 2, 0}) || !slices.Equal(p.PathZ, []float64{1, 1.4, 1, 1, 1, 1.4}) || !slices.IsSorted(cut.PenIndices) {
				t.Fatalf("clipped fragments lost metadata: %v %v, output %v", p.PenIndices, p.PathZ, cut.PenIndices)
			}
			checkColdGeometry(t, parts, cut)
		}
	}
}

func TestColorPlotReclipSameCount(t *testing.T) {
	cfg := colorPlotConfig()
	parts := []plotComponent{{
		frame: artworkLayer{x: -10, y: 50, w: 260, h: 10},
		trace: &traceResult{
			Paths: [][]point{{{0, 2}, {9, 2}}, {{250, 4}, {257, 4}}}, ids: []int{1, 2}, levels: []uint8{1, 0},
			inks: &inkRegions{rules: []int{0, 1, 2, 3}},
		},
	}}
	v, err := prepareComponents(t.Context(), parts, cfg, true, plotPreview{})
	if err != nil || !slices.Equal(v.PenIndices, []int{1}) {
		t.Fatalf("right stroke: %v %v", v.PenIndices, err)
	}
	parts[0].frame.x = 5
	left, err := prepareComponents(t.Context(), parts, cfg, true, v)
	if err != nil || !slices.Equal(left.PenIndices, []int{2}) || !slices.Equal(left.RegionIDs, []int{1}) || !slices.Equal(left.PathZ, []float64{1.25}) || v.penIndex(0) != 1 {
		t.Fatalf("equal stroke count kept stale ink: %v %v %v %v", left.PenIndices, left.RegionIDs, left.PathZ, err)
	}
	checkColdGeometry(t, parts, left)
	cfg.inks = colorPlotConfig().inks
	cfg.inks.rules[0].hex = "#EEEEEE"
	if _, err := prepareComponents(t.Context(), parts, cfg, true, left); !errors.Is(err, errPenAssignment) {
		t.Fatalf("unknown target accepted: %v", err)
	}
	cfg.inks = &inkMapping{colors: initialColors[:1]}
	if _, err := prepareComponents(t.Context(), parts, cfg, true, left); !errors.Is(err, errPenAssignment) {
		t.Fatal("stale HSL labels fell back to the default pen", err)
	}
	plain := *parts[0].trace
	plain.inks = nil
	parts[0].trace = &plain
	cleared, err := prepareComponents(t.Context(), parts, cfg, true, left)
	if err != nil || cleared.PenIndices != nil || cleared.penIndex(0) != 0 || left.penIndex(0) != 2 {
		t.Fatalf("stale assignment after disabling colors: %v %v", cleared.PenIndices, err)
	}
}

func TestColorPlotRulesFollowRepeatedImport(t *testing.T) {
	cfg := colorPlotConfig()
	cfg.inks.rules[0].levels = 1
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Pix[0], img.Pix[3] = 255, 255
	trace := &traceResult{
		Paths: [][]point{{{1, 5}, {9, 5}}}, ids: []int{1}, levels: []uint8{0},
		inks: &inkRegions{rules: []int{0, 1}},
	}
	part := func(id uint64, x float64) plotComponent {
		scene := sceneFor([]artworkLayer{{id: id, src: img, x: x, y: 50, w: 10, h: 10}})
		return plotComponent{trace: trace, frame: scene.frame, scene: scene}
	}
	parts := []plotComponent{part(1, 20), part(2, 70)}
	v, err := prepareComponents(t.Context(), parts, cfg, true, plotPreview{})
	if err != nil {
		t.Fatal(err)
	}
	parts[0], parts[1] = part(2, 20), part(1, 70)
	if !v.canPlace(parts, cfg, true) {
		t.Fatal("repeated layers with identical HSL rules lost geometry reuse")
	}
	var stats geometryStats
	ctx := context.WithValue(t.Context(), geometryStatsKey{}, &stats)
	swapped, err := prepareComponents(ctx, parts, cfg, true, v)
	if err != nil || stats != (geometryStats{}) || !slices.Equal(swapped.PenIndices, []int{2, 2}) ||
		!slices.Equal(swapped.PathZ, []float64{1.25, 1.25}) {
		t.Fatalf("repeated layer pressure lost: %v %+v %v", swapped.PathZ, stats, err)
	}
	checkColdGeometry(t, parts, swapped)
	parts[0] = part(2, 35)
	stats = geometryStats{}
	moved, err := prepareComponents(ctx, parts, cfg, true, swapped)
	if err != nil || stats != (geometryStats{}) || moved.componentPreview(0).penIndex(0) != 2 {
		t.Fatalf("translated override: %+v %v", stats, err)
	}
	checkColdGeometry(t, parts, moved)
}

func TestInkOverlappingRasterAndVectorContours(t *testing.T) {
	// All three lines occupy exactly the same location. Only one belongs to
	// the SVG, one to the bitmap outline, and one to a hatch region.
	line := []point{{1, 5}, {9, 5}}
	raster := artworkLayer{id: 1, src: image.NewGray(image.Rect(0, 0, 10, 10)), x: 40, y: 50, w: 10, h: 10}
	vector := artworkLayer{id: 2, src: rectangleImage, x: 40, y: 50, w: 10, h: 10}
	scene := sceneFor([]artworkLayer{raster, vector})
	part := plotComponent{scene: scene, frame: scene.frame, trace: &traceResult{
		Paths: [][]point{line, line, line}, vectorSpans: []vectorSpan{{end: 1, passes: 1}}, ContourCount: 2, ids: []int{1},
		inks: &inkRegions{rules: []int{0, 1}},
	}}
	cfg := defaultPlotConfig()
	anchor := part.contourAnchor(1, point{5, 5}, cfg.PenWidth)
	anchor.hex = "#000000"
	cfg.inks = &inkMapping{colors: initialColors, contourHex: "#0000FF", contours: []inkOverride{anchor},
		rules: []hatchRule{{hex: "#FF0000", levels: 1}}}
	v, err := prepareComponents(t.Context(), []plotComponent{part}, cfg, false, plotPreview{})
	if err != nil || !slices.Equal(v.componentPreview(0).PenIndices, []int{2, 0, 1}) {
		t.Fatalf("single explicit default crossed into vector or hatch: %v, %v", v.PenIndices, err)
	}
	cover := raster
	cover.id = 3
	part.scene = sceneFor([]artworkLayer{raster, vector, cover})
	covered, err := prepareComponents(t.Context(), []plotComponent{part}, cfg, false, v)
	if err != nil || !slices.Equal(covered.componentPreview(0).PenIndices, []int{2, 2, 1}) {
		t.Fatalf("covered layer leaked a contour pen: %v, %v", covered.PenIndices, err)
	}
}

func TestColorContourFilteredSVGKeepsSource(t *testing.T) {
	src := newSVGPreviewImage(svgArtwork{Width: 10, Height: 10, Paths: [][]point{
		{{4, 5}, {5, 5}}, {{1, 5.1}, {9, 5.1}},
	}})
	for _, passes := range []int{1, 3} {
		trace := func(minimum float64) plotComponent {
			t.Helper()
			opt := traceTestOptions(modeAnimeLineHatch)
			opt.WidthMM, opt.HeightMM, opt.MinStrokeMM, opt.ContourPasses = 10, 10, minimum, passes
			cache := traceInput{image: src, layerID: 1, options: opt}.components()
			if err := cache.resolve(t.Context(), new(scaleCache)); err != nil {
				t.Fatal(err)
			}
			return cache.publish(nil).parts[0]
		}
		before, after := trace(.5), trace(2)
		// The two paths are closer than half the nib width. Removing the
		// short path must not transfer its pen to the long path's same lane.
		for lane := range passes {
			short := before.contourAnchor(lane, before.trace.Paths[lane][0], .35)
			long := before.contourAnchor(passes+lane, before.trace.Paths[passes+lane][0], .35)
			if short.contour(after, .35) != -1 || long.contour(after, .35) != lane || short.contour(before, .35) != lane {
				t.Fatalf("%d passes, lane %d: filtered SVG changed contour ownership", passes, lane)
			}
		}
	}
}

func TestColorContourClippingAndOwnership(t *testing.T) {
	cfg := colorPlotConfig()
	cfg.inks.contourHex, cfg.inks.contourLevel = "#0000FF", 2
	cfg.inks.contours = []inkOverride{{layerID: 1, u: .5, v: .9, hex: "#FF0000", level: 1}}
	src := newSVGPreviewImage(svgArtwork{Width: 20, Height: 20})
	trace := &traceResult{
		Paths: [][]point{
			{{15, 2}, {2, 2}, {2, 8}, {15, 8}}, {{15, 11}, {3, 11}},
		},
		ContourCount: 2, vectorSpans: []vectorSpan{{end: 2, passes: 1}},
	}
	part := func(id uint64, x float64) plotComponent {
		scene := sceneFor([]artworkLayer{{id: id, src: src, x: x, y: 80, w: 20, h: 20}})
		return plotComponent{trace: trace, frame: scene.frame, scene: scene}
	}
	parts := []plotComponent{part(1, 0), part(2, 100)}
	v, err := prepareComponents(t.Context(), parts, cfg, false, plotPreview{})
	if err != nil || !slices.Equal(v.PenIndices, []int{1, 1, 2, 2, 2}) || !slices.Equal(v.componentPreview(0).PenIndices, []int{1, 1, 2}) {
		t.Fatalf("clipped contour fragments lost pen: %v, %v", v.PenIndices, err)
	}
	if !slices.Equal(v.PathZ, []float64{1.25, 1.25, 1, 1, 1}) {
		t.Fatal("clipped contour fragments lost single-contour pressure", v.PathZ)
	}
	parts[0] = part(1, 20)
	moved, err := prepareComponents(t.Context(), parts, cfg, false, v)
	if err != nil || !slices.Equal(moved.PenIndices, []int{1, 2, 2, 2}) {
		t.Fatalf("restored contour has wrong pen: %v, %v", moved.PenIndices, err)
	}
	checkColdGeometry(t, parts, moved)
	parts[0], parts[1] = part(2, 20), part(1, 100)
	if moved.canPlace(parts, cfg, false) {
		t.Fatal("reused contour assignment across layer identities")
	}
	swapped, err := prepareComponents(t.Context(), parts, cfg, false, moved)
	if err != nil || swapped.Paths[0][0].x < 100 || moved.Paths[0][0].x >= 100 {
		t.Fatalf("wrong duplicate import after swapping layers: %v, %v", swapped.Paths, err)
	}
	cfg.inks = &inkMapping{colors: initialColors, contourHex: "#CCCCCC"}
	if _, err := prepareComponents(t.Context(), parts, cfg, false, swapped); !errors.Is(err, errPenAssignment) {
		t.Fatal("unknown contour pen accepted", err)
	}
}

func TestColorJobFreezesAndBatches(t *testing.T) {
	cfg := colorPlotConfig()
	cfg.inks.kinds = map[string]penKind{"#FF0000": brush}
	cfg.CurrentX, cfg.CurrentY, cfg.CurrentZ, cfg.PenUpZ = 31, 41, 51, 9
	cfg.CenterAtCurrentXY = true
	v := plotPreview{Config: cfg, PenIndices: []int{0, 1, 1, 2}, PathZ: []float64{1, 1.25, 1, 1.25}}
	for i := range v.PenIndices {
		line := translationCurve()
		for j := range line {
			line[j].x += 20 + float64(i)*20
			line[j].y += 50
		}
		v.Paths = append(v.Paths, line)
	}
	bounds, ok := plotBounds(cfg)
	var err error
	v.ArcPaths, err = fitArcPaths(t.Context(), v.Paths, cfg.ArcTolerance, bounds, ok)
	if err != nil || len(v.ArcPaths[1]) == 0 {
		t.Fatalf("fit: %v %v", v.ArcPaths, err)
	}
	job, err := newPlotJob(v, false)
	if err != nil {
		t.Fatal(err)
	}
	job.Level = &levelMap{X: 5, Y: 5, W: 246, H: 246}
	v.Paths[1][0].x = 6
	v.PenIndices[1], v.PathZ[1], v.ArcPaths[1][0].radius = 0, 3, 999
	cfg.inks.colors[1] = penColor{"绿", "#00FF00"}
	cfg.inks.kinds["#FF0000"] = gel
	if job.Config.inks.kind(1, gel) != brush || len(job.Config.inks.rules) != 0 {
		t.Fatal("job retained editable palette or assignment rules")
	}
	if job.Config.inks.pen(1).Hex != "#FF0000" || job.PathZ[1] != 1.25 || job.Paths[1][0].x != 40 || job.ArcPaths[1][0].radius == 999 {
		t.Fatal("editing changed frozen job")
	}
	jobs, err := job.colorBatches()
	if err != nil || len(jobs) != 3 {
		t.Fatalf("batches %d: %v", len(jobs), err)
	}
	start := 0
	for i, b := range jobs {
		n := []int{1, 2, 1}[i]
		end := start + n
		want := job.Config
		if i > 0 {
			want.CurrentX, want.CurrentY, want.CurrentZ = 128, 128, 90
		}
		if b.Config != want || b.Level != job.Level || !b.ArcFitting || cap(b.Paths) != n || cap(b.ArcPaths) != n || cap(b.PathZ) != n || cap(b.PenIndices) != n ||
			!reflect.DeepEqual(b.Paths, job.Paths[start:end]) || !reflect.DeepEqual(b.ArcPaths, job.ArcPaths[start:end]) ||
			!slices.Equal(b.PathZ, job.PathZ[start:end]) || !slices.Equal(b.PenIndices, job.PenIndices[start:end]) {
			t.Fatalf("batch %d metadata: pens=%v heights=%v config=%+v", i, b.PenIndices, b.PathZ, b.Config)
		}
		var out strings.Builder
		if err := writeGCode(&out, b); err != nil {
			t.Fatal(err)
		}
		first := fmt.Sprintf("G90\nG0 Z%.3f F1200\nG0 X%.3f Y55.000 F3000\n", want.CurrentZ, 20+float64(start)*20)
		if !strings.Contains(out.String(), first) || !strings.HasSuffix(out.String(), "G0 Z29.000 F1200\nG0 X128.000 Y128.000 F3000\nG0 Z90.000 F1200\nM400\n") {
			t.Fatalf("incorrect start or home for batch %d: %s", i, out.String())
		}
		start = end
	}
}

func TestColorBatchesSkipUnusedPens(t *testing.T) {
	if _, err := (plotJob{}).colorBatches(); !errors.Is(err, ErrNoPaths) {
		t.Fatalf("empty run: %v", err)
	}
	job := plotJob{Config: defaultPlotConfig(), Paths: [][]point{{{10, 10}, {20, 10}}, {{20, 20}, {10, 20}}}}
	job.Config.CurrentX = 33
	for _, pens := range [][]int{nil, {2, 2}, {1, 2}, {0, 2}} {
		if pens != nil {
			job.Config.inks = &inkMapping{colors: initialColors}
		}
		job.PenIndices = pens
		batches, err := job.colorBatches()
		want := 1
		if pens != nil && pens[0] != pens[1] {
			want = 2
		}
		if err != nil || len(batches) != want || batches[0].Config.CurrentX != 33 {
			t.Fatalf("pens %v: %d batches, %v", pens, len(batches), err)
		}
		for i, b := range batches {
			if b.PathZ != nil || b.ArcPaths != nil || (pens == nil) != (b.PenIndices == nil) || pens != nil && b.PenIndices[0] != pens[i] {
				t.Fatalf("empty pen or invented metadata: %+v", b)
			}
		}
	}
}

func TestColorJobRejectsMisalignedOrUnsafeOutput(t *testing.T) {
	job := plotJob{Config: colorPlotConfig(), Paths: [][]point{{{10, 10}, {20, 10}}, {{20, 20}, {10, 20}}}}
	for _, pens := range [][]int{{0}, {0, 1, 2}, {0, 3}, {-1, 1}, {2, 1}} {
		job.PenIndices = pens
		v := plotPreview{Config: job.Config, Paths: job.Paths, PenIndices: pens}
		if _, err := newPlotJob(v, false); !errors.Is(err, errPenAssignment) {
			t.Fatalf("freeze %v: %v", pens, err)
		}
		if _, err := job.colorBatches(); !errors.Is(err, errPenAssignment) {
			t.Fatalf("batches %v: %v", pens, err)
		}
		var out strings.Builder
		if err := writeGCode(&out, job); !errors.Is(err, errPenAssignment) || out.Len() != 0 {
			t.Fatalf("output %v: %v, %s", pens, err, out.String())
		}
	}
	job.PenIndices = []int{0, 2}
	job.PathZ = []float64{1, job.Config.PenUpZ}
	var out strings.Builder
	if err := writeGCode(&out, job); err == nil || out.Len() != 0 {
		t.Fatalf("unsafe second color released first: %v %s", err, out.String())
	}
	if _, err := job.colorBatches(); err == nil {
		t.Fatal("batched unsafe later height")
	}
	job.PathZ = nil
	job.ArcPaths = make([][]fittedArc, 1)
	if _, err := job.colorBatches(); err == nil {
		t.Fatal("batched misaligned arcs")
	}
}
