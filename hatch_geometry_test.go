package main

import (
	"math"
	"testing"
)

func TestHatchInterpolatesBothEndsWithoutMovingPressureBreaks(t *testing.T) {
	r := solidHatchRaster()
	for i := range r.lum {
		r.lum[i] = 30 + 10*math.Abs(float64(i%r.w)-5.5)
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.PenWidthMM, opt.MinStrokeMM = 10, 10, .1, 4
	opt.Pressure = pressureTones{Count: 2, Gray: [4]int{30, 50}, Used: 3}
	// The two crossings at 2.875 and 7.125 mm fall between samples.
	// After inset the line is printable, but the sample span alone is not.
	scan := func(regions *hatchRegions) [][]point {
		return scanDirectionalHatch(t.Context(), r, opt, 10, 0, .75, []float64{51.25}, nil, regions)
	}
	lines := scan(nil)
	if len(lines) != 2 {
		t.Fatalf("expected both scan directions: %v", lines)
	}
	for i, line := range lines {
		a, b := line[0], line[len(line)-1]
		if i == 1 {
			a, b = b, a
		}
		if math.Abs(a.x-2.975) > 1e-9 || math.Abs(b.x-7.025) > 1e-9 {
			t.Fatalf("wrong interpolated endpoints: %v", line)
		}
	}
	regions, err := prepareHatchRegions(t.Context(), r, opt, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var histogram hatchHistogram
	regions.histogram = &histogram
	scan(&regions)
	if histogram[35] != 2 || histogram[37] != 4 || histogram[44] != 4 {
		t.Fatalf("interpolated printable strokes missing from histogram: %v", histogram)
	}
	regions.histogram = nil
	regions.groups = make(map[int32][]hatchStroke)
	scan(&regions)
	strokes := regions.groups[1]
	if len(strokes) != 6 {
		t.Fatalf("expected three pressure bands per row: %v", strokes)
	}
	for i, line := range lines {
		bands := strokes[3*i : 3*i+3]
		if !samePoint(bands[0].line[0], line[0]) || !samePoint(bands[2].line[1], line[1]) ||
			!samePoint(bands[0].line[1], bands[1].line[0]) || !samePoint(bands[1].line[1], bands[2].line[0]) ||
			bands[1].level != 0 || math.Abs(polylineLength(bands[1].line)-30.0/14) > 1e-9 {
			t.Fatalf("shifted or disconnected pressure bands: %v", bands)
		}
	}
}

func TestHatchWhiteBoundaryClipsInterpolatedEnds(t *testing.T) {
	r := solidHatchRaster()
	for i := range r.lum {
		if i%r.w >= 6 {
			r.lum[i] = 255
		}
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.PenWidthMM = 10, 10, .1
	lines := scanDirectionalHatch(t.Context(), r, opt, 10, 0, .7, []float64{opt.WhiteThreshold}, nil, nil)
	if len(lines) != 2 || math.Abs(lines[0][1].x-4.9) > 1e-9 || math.Abs(lines[1][0].x-4.9) > 1e-9 {
		t.Fatalf("white edge must limit both directions before inset: %v", lines)
	}
}

func TestHatchClearanceDiskUsesPaperScale(t *testing.T) {
	r := solidHatchRaster()
	// Pixels are 1 by 2 mm. The reversed horizontal contour contributes;
	// the diagonal and degenerate segments must not.
	contours := [][]point{{{6, 10}, {4, 10}}, {{0, 20}, {4, 12}}, {{9, 18}, {9, 18}}}
	mask := hatchContourClearanceMask(t.Context(), r, contours, 10, 20, 0, 2.5)
	for y := range 10 {
		for x := range 10 {
			dx := max(0, 4-x, x-6)
			dy := 2 * (y - 5)
			want := math.Hypot(float64(dx), float64(dy)) <= 2.5
			if mask.at((y+1)*r.w+x+1) != want {
				t.Fatalf("clearance at pixel %d,%d: want %t", x, y, want)
			}
		}
	}
}
