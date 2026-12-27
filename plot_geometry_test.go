package main

import (
	"bytes"
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
)

func translationCurve() []point {
	arc := make([]point, 33)
	for i := range arc {
		a := math.Pi * (1 - float64(i)/32)
		arc[i] = point{5 + 5*math.Cos(a), 5 + 5*math.Sin(a)}
	}
	return arc
}

func checkColdGeometry(t *testing.T, parts []plotComponent, hot plotPreview) {
	t.Helper()
	cold, err := prepareComponents(t.Context(), parts, hot.Config, hot.geometry.byRegion, plotPreview{})
	if err != nil {
		t.Fatal(err)
	}
	exact, err := hot.ordered(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if exact.orderDirty || !reflect.DeepEqual(exact.Paths, cold.Paths) || !reflect.DeepEqual(exact.ArcPaths, cold.ArcPaths) ||
		!slices.Equal(exact.PathZ, cold.PathZ) || !slices.Equal(exact.RegionIDs, cold.RegionIDs) || !slices.Equal(exact.PenIndices, cold.PenIndices) ||
		exact.SegmentsBefore != cold.SegmentsBefore || exact.SegmentsAfter != cold.SegmentsAfter || exact.OutSegments != cold.OutSegments {
		t.Fatal("ordered paths, pressure, regions, pen assignments, arcs or counts differ from cold preparation")
	}
	output := func(v plotPreview) string {
		job, err := newPlotJob(v, true)
		if err != nil {
			t.Fatal(err)
		}
		batches, err := job.colorBatches()
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		for _, batch := range batches {
			if err := writeGCode(&buf, batch); err != nil {
				t.Fatal(err)
			}
		}
		return buf.String()
	}
	if output(hot) != output(cold) {
		t.Fatal("lazy output differs from cold G-code")
	}
}

func TestPlotLayerTranslationReuse(t *testing.T) {
	var stats geometryStats
	ctx := context.WithValue(t.Context(), geometryStatsKey{}, &stats)
	cfg := defaultPlotConfig()
	cfg.CenterAtCurrentXY, cfg.CurrentX, cfg.CurrentY = true, 131, 130
	cfg.Pressure.Count, cfg.Pressure.Gray[1], cfg.Pressure.ExtraZ[0] = 2, 150, .25
	parts := make([]plotComponent, 3)
	for i := range parts {
		parts[i] = plotComponent{
			frame: artworkLayer{x: 20 + float64(i)*60, y: 45, w: 12, h: 12},
			trace: &traceResult{
				Paths:        [][]point{translationCurve(), {{0, 1}, {10, 1}}, {{10, 3}, {0, 3}}},
				ContourCount: 1, ids: []int{1, 0}, levels: []uint8{1, 0},
			},
		}
	}
	prepare := func(old plotPreview) plotPreview {
		t.Helper()
		stats = geometryStats{}
		v, err := prepareComponents(ctx, parts, cfg, true, old)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	base := prepare(plotPreview{})
	if stats.clip != 9 || stats.simplify != 9 || stats.fit != 3 || stats.order != 1 {
		t.Fatalf("unexpected cold stages: %+v", stats)
	}
	parts[0].frame.x += 7
	parts[0].frame.y -= 3
	if !base.canPlace(parts, cfg, true) || base.canPlace(parts, cfg, false) || base.canPlace(parts[:2], cfg, true) {
		t.Fatal("wrong synchronous placement eligibility")
	}
	moved := prepare(base)
	if !moved.orderDirty || stats != (geometryStats{}) || !slices.Equal(moved.PathZ, base.PathZ) || !slices.Equal(moved.RegionIDs, base.RegionIDs) {
		t.Fatalf("safe translation changed itinerary or recomputed geometry: %+v", stats)
	}
	for i := range parts {
		before, after := base.componentPreview(i), moved.componentPreview(i)
		if moved.geometry.groups[i].local != base.geometry.groups[i].local || len(after.ContourArcPaths[0]) == 0 {
			t.Fatalf("component %d lost local paths or arc fit", i)
		}
		if !slices.Equal(after.PathZ, []float64{0, .25, 0}) || !slices.Equal(after.RegionIDs, []int{0, i + 1, 0}) {
			t.Fatalf("misaligned component metadata: %v %v", after.PathZ, after.RegionIDs)
		}
		if i > 0 {
			if &before.Paths[0][0] != &after.Paths[0][0] || &before.ArcPaths[0][0] != &after.ArcPaths[0][0] {
				t.Fatalf("stationary component %d was copied", i)
			}
			continue
		}
		for j, line := range before.Paths {
			for k, p := range line {
				if !samePoint(after.Paths[j][k], point{p.x + 7, p.y - 3}) {
					t.Fatal("incorrect machine-coordinate delta")
				}
			}
		}
		a, b := before.ArcPaths[0][0], after.ArcPaths[0][0]
		if a.radius != b.radius || a.sweep != b.sweep || a.start != b.start || a.end != b.end ||
			!samePoint(b.center, point{a.center.x + 7, a.center.y - 3}) ||
			!samePoint(b.startPoint, point{a.startPoint.x + 7, a.startPoint.y - 3}) ||
			!samePoint(b.endPoint, point{a.endPoint.x + 7, a.endPoint.y - 3}) {
			t.Fatal("incorrect translated arc")
		}
	}
	checkColdGeometry(t, parts, moved)
	cfg.DrawFeed, cfg.PenDownZ, cfg.Pressure.ExtraZ[0] = 1620, .1, .4
	calibrated := prepare(moved)
	if stats != (geometryStats{}) || !calibrated.orderDirty || calibrated.Config.DrawFeed != 1620 ||
		!slices.Equal(calibrated.componentPreview(0).PathZ, []float64{.1, .4, .1}) || &calibrated.Paths[0][0] != &moved.Paths[0][0] {
		t.Fatal("feed/pressure update failed to preserve geometry and refresh physical heights")
	}
	checkColdGeometry(t, parts, calibrated)
	cfg.DrawFeed = -1
	if _, err := prepareComponents(ctx, parts, cfg, true, calibrated); err == nil {
		t.Fatal("cached geometry bypassed feed validation")
	}
	cfg.DrawFeed = 1620
	parts[0].frame.x = -2 // With placement offset +3, starts at X1, left of X5.
	if calibrated.canPlace(parts, cfg, true) {
		t.Fatal("clipping cannot run on the synchronous placement path")
	}
	clipped := prepare(calibrated)
	if clipped.OutSegments == 0 || !clipped.orderDirty || stats.order != 0 || stats.clip != 3 || stats.simplify != 3 || clipped.geometry.groups[1].local != calibrated.geometry.groups[1].local {
		t.Fatalf("boundary move should reclip only moving component: %+v", stats)
	}
	if _, err := newPlotJob(clipped, false); !errors.Is(err, ErrUnapprovedCut) {
		t.Fatalf("unapproved clipped job: %v", err)
	}
	checkColdGeometry(t, parts, clipped)
	parts[0].frame.x = 27
	restored := prepare(clipped)
	if restored.OutSegments != 0 || stats.clip != 3 || !reflect.DeepEqual(restored.componentPreview(0).HatchPaths, moved.componentPreview(0).HatchPaths) {
		t.Fatalf("lost a clipped stroke on return: %+v", stats)
	}
	checkColdGeometry(t, parts, restored)
	parts[0].frame.x = -30
	outside := prepare(restored)
	if len(outside.componentPreview(0).Paths) != 0 || len(outside.Paths) != 6 || outside.OutSegments == 0 || stats.order != 0 {
		t.Fatalf("fully clipped group still has ink or forced reordering: %+v", stats)
	}
	checkColdGeometry(t, parts, outside)
	parts[0].frame.x = 27
	back := prepare(outside)
	if back.OutSegments != 0 || len(back.Paths) != 9 || !slices.Equal(back.componentPreview(0).PathZ, []float64{.1, .4, .1}) {
		t.Fatal("restoring a fully clipped group lost paths or pressure")
	}
	checkColdGeometry(t, parts, back)
}

func TestPlotTranslationRefitsOnlyReversedArc(t *testing.T) {
	cfg := defaultPlotConfig()
	parts := []plotComponent{{frame: artworkLayer{x: 119, y: 123, w: 10, h: 10}, trace: &traceResult{Paths: [][]point{translationCurve()}, ContourCount: 1}}}
	v, err := prepareComponents(t.Context(), parts, cfg, false, plotPreview{})
	if err != nil {
		t.Fatal(err)
	}
	parts[0].frame.x += 7
	parts[0].frame.y -= 3
	moved, err := prepareComponents(t.Context(), parts, cfg, false, v)
	if err != nil || !moved.orderDirty {
		t.Fatalf("move: %v", err)
	}
	original, arcs := clonePaths(moved.Paths), cloneArcPaths(moved.ArcPaths)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := moved.ordered(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled reorder: %v", err)
	}
	var stats geometryStats
	ctx := context.WithValue(t.Context(), geometryStatsKey{}, &stats)
	exact, err := moved.ordered(ctx)
	if err != nil || stats != (geometryStats{order: 1, fit: 1}) || !samePoint(exact.Paths[0][0], point{126, 125}) {
		t.Fatalf("reversing a stroke should refit it once: %+v, %v", stats, err)
	}
	if !reflect.DeepEqual(original, moved.Paths) || !reflect.DeepEqual(arcs, moved.ArcPaths) {
		t.Fatal("exact order mutated previous preview")
	}
	checkColdGeometry(t, parts, moved)
	stats = geometryStats{}
	if _, err = exact.ordered(ctx); err != nil || stats != (geometryStats{}) {
		t.Fatalf("ordered twice: %+v, %v", stats, err)
	}
	parts[0].frame.x++
	next, err := prepareComponents(ctx, parts, cfg, false, exact)
	if err != nil {
		t.Fatal(err)
	}
	next, err = next.ordered(ctx)
	if err != nil || stats != (geometryStats{order: 1}) || next.geometry.groups[0].local != exact.geometry.groups[0].local {
		t.Fatalf("same direction refitted on output: %+v, %v", stats, err)
	}
	checkColdGeometry(t, parts, next)
}

func TestPlotTranslationProtectsArcExtrema(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.ArcTolerance = .2
	poly := make([]point, 4)
	for i, degrees := range []float64{-20, -10, 10, 20} {
		a := degrees * math.Pi / 180
		poly[i] = point{10 * math.Cos(a), 5 + 10*math.Sin(a)}
	}
	parts := []plotComponent{{frame: artworkLayer{x: 220, y: 80, w: 9.86, h: 10}, trace: &traceResult{Paths: [][]point{poly}, ContourCount: 1}}}
	var v plotPreview
	for _, x := range []float64{220, 241.1, 220} {
		parts[0].frame.x = x
		var err error
		v, err = prepareComponents(t.Context(), parts, cfg, false, v)
		if err != nil || (len(v.ArcPaths[0]) > 0) != (x == 220) {
			t.Fatalf("X%.1f: unsafe arc retained or legal arc not restored, err=%v", x, err)
		}
		checkColdGeometry(t, parts, v)
	}
}
