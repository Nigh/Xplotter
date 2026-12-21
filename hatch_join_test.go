package main

import (
	"context"
	"strings"
	"testing"
)

func shortHatchFixture(rows int) (traceRaster, traceOptions) {
	r := traceRaster{w: 122, h: 12 + 30*(rows-1)}
	r.lum, r.pix = make([]float64, r.w*r.h), make([]tracePixel, r.w*r.h)
	for i := range r.lum {
		r.lum[i], r.pix[i] = 32, tracePixel{32, 32, 32}
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM = 1.2, float64(r.h-2)/100
	opt.PenWidthMM, opt.MinStrokeMM = .1, 2
	opt.HatchSpacingMM, opt.HatchAngleDeg = .3, 0
	return r, opt
}

func TestHatchZConnection(t *testing.T) {
	ctx := context.Background()
	for _, rows := range []int{2, 3, 4, 5} {
		for _, regional := range []bool{false, true} {
			r, opt := shortHatchFixture(rows)
			var paths [][]point
			var ids []int
			var levels []uint8
			if regional {
				opt.Pressure = pressureTones{Count: 2, Gray: [4]int{0, 48}}
				opt.Adaptive = true // No individually printable lines for the histogram.
				var err error
				paths, ids, levels, err = regionHatches(ctx, r, &opt, nil, nil)
				if err != nil || len(ids) != len(paths) || len(levels) != len(paths) {
					t.Fatalf("rows=%d ids=%v levels=%v err=%v", rows, ids, levels, err)
				}
			} else {
				paths = hatchPaths(ctx, r, opt, nil)
			}
			ink := filterShortPaths(paths, opt.MinStrokeMM)
			if rows == 2 {
				if len(ink) != 0 {
					t.Fatalf("joined two rows: %v", ink)
				}
				continue
			}
			legs := rows - (rows+1)%2
			if len(ink) != 1 || len(ink[0]) != legs+1 {
				t.Fatalf("rows=%d regional=%v got %v", rows, regional, ink)
			}
			for i, p := range ink[0] {
				want := point{.1 + float64(i%2), opt.HeightMM - .6*float64(i/2)}
				if !samePoint(p, want) {
					t.Fatalf("turn %d: %v want %v", i, p, want)
				}
			}
			cfg := defaultPlotConfig()
			cfg.PenDownZ, cfg.MinStrokeMM, cfg.ImageX, cfg.ImageY = 1, opt.MinStrokeMM, 10, 10
			if regional {
				cfg.Pressure = pressureProfile{pressureTones: opt.Pressure, ExtraZ: [3]float64{1.5}}
			}
			p, err := prepareRegions(ctx, paths, 0, cfg, ids, levels, true)
			if err != nil || len(p.Paths) != 1 || p.SegmentsAfter != legs {
				t.Fatalf("prepared %v err=%v", p.Paths, err)
			}
			job, err := newPlotJob(p, false)
			if err != nil {
				t.Fatal(err)
			}
			var code strings.Builder
			if err := writeGCode(&code, job, true); err != nil {
				t.Fatal(err)
			}
			z := "G1 Z1.000 "
			if regional {
				z = "G1 Z1.500 "
			}
			if strings.Count(code.String(), z) != 1 {
				t.Fatalf("want one pen down at %s: %s", z, code.String())
			}
		}
	}
}

func TestHatchZBlocked(t *testing.T) {
	ctx := context.Background()
	for _, obstacle := range []string{"white", "color", "protected", "pressure", "island", "split", "sparse", "inset", "cross"} {
		t.Run(obstacle, func(t *testing.T) {
			r, opt := shortHatchFixture(3)
			var excluded []bool
			// The connector passes through the corner (.85, .15). This cell
			// only touches that corner, well away from all three scan lines.
			corner := 16*r.w + 86
			switch obstacle {
			case "white":
				r.lum[corner] = 255
			case "color":
				r.pix[corner] = tracePixel{100, 0, 0}
			case "protected":
				excluded = make([]bool, len(r.lum))
				excluded[corner] = true
			case "pressure":
				opt.Pressure = pressureTones{Count: 2, Gray: [4]int{0, 48}}
				r.lum[corner] = 20 // Same island, different pressure.
			case "island":
				for i := 20 * r.w; i < 40*r.w; i++ {
					r.lum[i] = 60
				}
			case "split":
				opt.Pressure = pressureTones{Count: 2, Gray: [4]int{0, 48}}
				for y := 1; y < r.h-1; y++ {
					for x := 1; x <= 8; x++ {
						r.lum[y*r.w+x] = 20 // Transition before the inset.
					}
				}
			case "sparse":
				opt.HeightMM, opt.HatchSpacingMM = 1.3, .6
			case "inset":
				opt.WidthMM = .19
			case "cross":
				opt.WidthMM, opt.HeightMM, opt.CrossHatch = .84, .52, true
			}
			if opt.Pressure.Count == 0 && excluded == nil {
				if ink := filterShortPaths(hatchPaths(ctx, r, opt, nil), opt.MinStrokeMM); len(ink) != 0 {
					t.Fatalf("ordinary joined: %v", ink)
				}
			}
			paths, _, _, err := regionHatches(ctx, r, &opt, nil, excluded)
			if ink := filterShortPaths(paths, opt.MinStrokeMM); err != nil || len(ink) != 0 {
				t.Fatalf("regional joined: %v err=%v", ink, err)
			}
		})
	}
}

func TestHatchZRetryAndMissingRows(t *testing.T) {
	r, opt := shortHatchFixture(4)
	mask := newHatchMask(len(r.lum))
	mask.set(16*r.w + 86)
	scan := func(skip int) [][]point {
		thresholds := []float64{255, 255, 255, 255}
		if skip >= 0 {
			thresholds[skip] = 0
		}
		return scanDirectionalHatch(context.Background(), r, opt, .3, 0, .05, thresholds, mask, nil)
	}
	ink := filterShortPaths(scan(-1), opt.MinStrokeMM)
	if len(ink) != 1 || len(ink[0]) != 4 || !samePoint(ink[0][0], point{1.1, .7}) {
		t.Fatalf("failed first triple did not retry from row 1: %v", ink)
	}
	clear(mask)
	if ink := filterShortPaths(scan(1), opt.MinStrokeMM); len(ink) != 0 {
		t.Fatalf("bridged missing row: %v", ink)
	}
	opt.MinStrokeMM = 0
	if paths := scan(-1); len(paths) != 4 {
		t.Fatalf("joined with minimum disabled: %v", paths)
	}
}

func TestHatchZLongMiddleAndRotatedBoundary(t *testing.T) {
	ctx := context.Background()
	r, opt := shortHatchFixture(3)
	opt.WidthMM = 2.4
	for y := 1; y < r.h-1; y++ {
		if y < 15 || y > 45 {
			for x := 61; x < r.w-1; x++ {
				r.lum[y*r.w+x] = 255
			}
		}
	}
	ink := filterShortPaths(hatchPaths(ctx, r, opt, nil), opt.MinStrokeMM)
	if len(ink) != 1 || !samePoint(ink[0][0], point{2.3, .4}) || !samePoint(ink[0][len(ink[0])-1], point{.1, .4}) {
		t.Fatalf("long middle row consumed: %v", ink)
	}

	// Rotated vertical hatching with a connector exactly 45° from the scan.
	r, opt = shortHatchFixture(3)
	opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 1.1, 1.2, -90
	opt.HatchSpacingMM = .5
	ink = filterShortPaths(hatchPaths(ctx, r, opt, nil), opt.MinStrokeMM)
	if len(ink) != 1 || len(ink[0]) != 4 || !samePoint(ink[0][1], point{0, 1.1}) || !samePoint(ink[0][2], point{1, .1}) {
		t.Fatalf("45 degree connector rejected or misplaced: %v", ink)
	}
}

func TestRegionHatchZClipAndOrder(t *testing.T) {
	r, opt := shortHatchFixture(5)
	opt.Pressure = pressureTones{Count: 2, Gray: [4]int{0, 48}}
	ctx := context.Background()
	paths, ids, levels, err := regionHatches(ctx, r, &opt, nil, nil)
	if err != nil || len(paths) != 1 {
		t.Fatalf("paths=%v err=%v", paths, err)
	}
	cfg := defaultPlotConfig()
	cfg.PenDownZ, cfg.MinStrokeMM, cfg.ImageX, cfg.ImageY = 1, opt.MinStrokeMM, 10, 4.7
	cfg.Pressure = pressureProfile{pressureTones: opt.Pressure, ExtraZ: [3]float64{1.5}}
	p, err := prepareRegions(ctx, paths, 0, cfg, ids, levels, true)
	if err != nil || len(p.Paths) != 1 || p.OutSegments == 0 || len(p.RegionIDs) != 1 || p.RegionIDs[0] != 1 || len(p.PathZ) != 1 || p.PathZ[0] != 1.5 {
		t.Fatalf("clipped paths=%v ids=%v z=%v err=%v", p.Paths, p.RegionIDs, p.PathZ, err)
	}
	cfg.ImageY = 4
	p, err = prepareRegions(ctx, paths, 0, cfg, ids, levels, true)
	if err != nil || len(p.Paths)+len(p.RegionIDs)+len(p.PathZ) != 0 || p.OutSegments == 0 {
		t.Fatalf("clipped short fragment not filtered: %v err=%v", p.Paths, err)
	}
	// The chord of the Z is diagonal, but its pass is horizontal.
	lines := [][]point{paths[0], {{2, 1}, {2, 1}, {1, 1}}, {{0, 0}, {1, -1.2}}}
	island := []int{1, 1, 1}
	if !samePass(lines, ^0, 1, 0, island, nil) || samePass(lines, 0, 2, 0, island, nil) {
		t.Fatalf("misclassified pass: %v", lines)
	}
	if samePass(lines, 0, 1, 0, island, []bool{true, false, false}) {
		t.Fatal("clipped connector merged into another pass")
	}
}

func TestHatchZMatchOverlap(t *testing.T) {
	for winner, start := range []float64{.5, .6} {
		lines := []shortHatch{{lo: 0, hi: 1}, {lo: 2, hi: 3}, {lo: start, hi: 2.5}}
		matchHatchRows(lines, 0, 2)
		if lines[winner].next != 2 || lines[1-winner].next != 0 {
			t.Fatalf("wrong or duplicate overlap winner for %g: %v", start, lines)
		}
	}
}
