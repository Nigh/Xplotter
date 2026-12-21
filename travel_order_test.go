package main

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestOrderSparseSubsetAcrossGridLimit(t *testing.T) {
	paths := make([][]point, 60)
	var order []int
	for i := range 20 {
		x := float64(i+1) * 80
		paths[3*i] = []point{{x + 1, 0}, {x, 0}}
		order = append(order, 3*i)
	}
	slices.Reverse(order)
	if err := orderEntries(t.Context(), paths, order, point{}, len(paths)); err != nil {
		t.Fatal(err)
	}
	for i, id := range order {
		if id != ^(3 * i) {
			t.Fatalf("sparse route revisits or skips path: %v", order)
		}
	}
}

func TestTravelEscapesNearestEndpointDetour(t *testing.T) {
	// Nearest entry spends 4 mm approaching the second line but leaves a
	// 9.5 mm gap to the third. Entering from the right costs 4.5 + 1 mm.
	paths := [][]point{{{138, 118}, {138, 128}}, {{134, 128}, {142.5, 128}}, {{133, 128}, {130, 128}}}
	_, greedy := previewMotion(plotPreview{Paths: paths})
	for _, tc := range []struct {
		name          string
		first, region bool
	}{
		{"mixed", false, false}, {"layers", true, false},
		{"regions", false, true}, {"layered regions", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaultPlotConfig()
			cfg.CurrentX, cfg.CurrentY, cfg.OutlineFirst = 138, 118, tc.first
			p, err := prepareRegions(context.Background(), paths, 1, cfg, []int{7, 7}, nil, tc.region)
			if err != nil {
				t.Fatal(err)
			}
			lifts, got := previewMotion(p)
			t.Logf("nearest %.1f mm, optimized %.1f mm, saved %.1f%%", greedy, got, 100*(1-got/greedy))
			if lifts != 3 || got > 5.5+1e-9 || !slices.Equal(p.RegionIDs, []int{0, 7, 7}) {
				t.Fatalf("travel %.3f mm, paths %v, regions %v", got, p.Paths, p.RegionIDs)
			}
			job, err := newPlotJob(p, false)
			if err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			if err := writeGCode(&out, job, false); err != nil {
				t.Fatal(err)
			}
			_, tail, found := strings.Cut(out.String(), "G0 X142.500 Y128.000")
			if !found || !strings.Contains(tail, "G1 X134.000 Y128.000") {
				t.Fatalf("export did not reverse the second line: %s", out.String())
			}
		})
	}
}

func TestTravelOptimizesBothLayersAndSeparateRegionalPasses(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.CurrentX, cfg.CurrentY, cfg.OutlineFirst = 20, 20, true
	var paths [][]point
	for _, y := range []float64{20, 26, 22, 24, 28, 34, 30, 32} {
		paths = append(paths, []point{{20, y}, {100, y}})
	}
	for _, x := range []float64{20, 26, 22, 24} {
		paths = append(paths, []point{{x, 34}, {x, 80}})
	}
	ids := []int{3, 3, 3, 3, 3, 3, 3, 3}
	p, err := prepareRegions(context.Background(), paths, 4, cfg, ids, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	_, raw := previewMotion(plotPreview{Paths: paths})
	lifts, got := previewMotion(p)
	t.Logf("generated %.1f mm, optimized %.1f mm", raw, got)
	if lifts != len(paths) || got > raw*.1 {
		t.Fatalf("travel %.3f mm, paths %v", got, p.Paths)
	}
	for i, stroke := range p.Paths {
		a, b := stroke[0], stroke[1]
		if (i < 4) != (p.RegionIDs[i] == 0) || (i < 8) != (a.y == b.y) || i < 4 && a.y > 26 || i >= 4 && a.y < 28 {
			t.Fatalf("crossed a layer or hatch pass at stroke %d: %v, ids %v", i, stroke, p.RegionIDs)
		}
	}
}

func TestTravelKeepsShortZigzagWhenStartingNearMiddle(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.CurrentX, cfg.CurrentY = 20, 24
	paths := [][]point{{{20, 20}, {100, 20}}, {{100, 22}, {20, 22}}, {{20, 24}, {100, 24}}, {{100, 26}, {20, 26}}}
	p, err := preparePlot(context.Background(), paths, cfg)
	if err != nil {
		t.Fatal(err)
	}
	lifts, travel := previewMotion(p)
	if lifts != 4 || math.Abs(travel-6) > 1e-9 {
		t.Fatalf("starting at the nearest row broke a 6 mm zigzag: %v (%.3f mm)", p.Paths, travel)
	}
}
