package main

import (
	"context"
	"math"
	"testing"
)

func TestGradientHatchFollowsLocalEdges(t *testing.T) {
	const w = 202
	r := traceRaster{w: w, h: w, lum: make([]float64, w*w), pix: make([]tracePixel, w*w)}
	opt := traceTestOptions(modeAnimeFlow)
	opt.WidthMM, opt.HeightMM = 40, 40
	opt.RegionAngle = "固定"
	for _, tc := range []struct{ dx, dy float64 }{{1, 0}, {0, 1}, {0, 0}} {
		for i := range r.lum {
			r.lum[i] = 10 + tc.dx*float64(i%w) + tc.dy*float64(i/w)
		}
		lines, _, _, err := regionHatches(t.Context(), r, &opt, nil, nil)
		if err != nil || len(lines) == 0 {
			t.Fatalf("missing hatches: %v", err)
		}
		for _, line := range lines {
			a, b := line[0], line[1]
			dx, dy := b.x-a.x, b.y-a.y
			if math.Abs(dx*tc.dx+dy*tc.dy) > 1e-6 || tc.dx+tc.dy == 0 && math.Abs(dx+dy) > 1e-6 {
				t.Fatalf("gradient %v: wrong tangent or flat fallback %v", tc, line)
			}
		}
	}
}

func TestRegionHatchesFinishEachIslandAndRespectHoles(t *testing.T) {
	r := solidHatchRaster()
	protected := make([]bool, len(r.lum))
	for y := 1; y <= 10; y++ {
		protected[y*r.w+6] = true
		if y >= 4 && y <= 6 {
			r.lum[y*r.w+3] = 255
		}
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM = 10, 10
	opt.HatchAngleDeg, opt.HatchSpacingMM = 0, .5
	opt.RegionAngle, opt.CrossHatch = "固定", true
	paths, ids, _, err := regionHatches(context.Background(), r, &opt, nil, protected)
	if err != nil || len(paths) != len(ids) {
		t.Fatalf("paths=%d ids=%d err=%v", len(paths), len(ids), err)
	}
	var lastID int
	var primary, cross [3]bool
	for i, path := range paths {
		a, b := path[0], path[len(path)-1]
		id := ids[i]
		if id < 1 || id > 2 || id < lastID {
			t.Fatalf("wrong or revisited island: %v", ids)
		}
		lastID = id
		if math.Abs(b.y-a.y) < 1e-6 {
			if cross[id] {
				t.Fatalf("primary after cross hatch in island %d", id)
			}
			primary[id] = true
		} else if math.Abs(b.x-a.x) < 1e-6 {
			cross[id] = true
		} else {
			t.Fatalf("unexpected direction: %v", path)
		}
		for k := 0; k <= 100; k++ {
			u := float64(k) / 100
			x, y := a.x+u*(b.x-a.x), 10-(a.y+u*(b.y-a.y))
			if id == 1 && x >= 5 || id == 2 && x < 6 || x >= 2 && x < 3 && y >= 3 && y < 6 {
				t.Fatalf("island %d crossed hole or protected line: %v", id, path)
			}
		}
	}
	if !primary[1] || !primary[2] || !cross[1] || !cross[2] {
		t.Fatalf("missing passes: primary=%v cross=%v", primary, cross)
	}
}

func TestRegionHatchesDoNotBridgeSubStepSlits(t *testing.T) {
	r := traceRaster{w: 402, h: 12, pix: make([]tracePixel, 402*12), lum: make([]float64, 402*12)}
	// 0.025 mm slit, narrower than the normal 0.12 mm sampling step.
	// Both sides still share an ID via the top and bottom rows.
	for y := 2; y <= 9; y++ {
		r.lum[y*r.w+200] = 255
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM = 10, 10
	opt.HatchAngleDeg, opt.HatchSpacingMM = 0, 1
	paths, ids, _, err := regionHatches(context.Background(), r, &opt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var left, right bool
	for i, path := range paths {
		a, b := path[0], path[len(path)-1]
		if a.y != 5 {
			continue
		}
		if ids[i] != 1 || min(a.x, b.x) < 5 && max(a.x, b.x) > 5 {
			t.Fatalf("stroke crossed slit or split region: id=%d %v", ids[i], path)
		}
		left = left || a.x < 5
		right = right || a.x > 5
	}
	if !left || !right {
		t.Fatal("missing a side of the slit")
	}
}

func TestRegionHatchAnglesAndTone(t *testing.T) {
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM = 30, 10
	opt.HatchAngleDeg, opt.HatchSpacingMM = 15, .5
	for _, tc := range []struct {
		mode string
		gray bool
	}{
		{"按色相", false}, // same brightness, different colors
		{"按色相", true},  // low saturation falls back to tone
		{"按灰度", true},
	} {
		r := traceRaster{w: 32, h: 12, pix: make([]tracePixel, 32*12), lum: make([]float64, 32*12)}
		for y := 1; y <= 10; y++ {
			for x := 1; x <= 30; x++ {
				i, band := y*r.w+x, (x-1)/10
				if tc.gray {
					v := uint8(30 + 90*band)
					r.pix[i], r.lum[i] = tracePixel{v, v, v}, float64(v)
				} else {
					r.pix[i] = [...]tracePixel{{255, 0, 0}, {0, 130, 0}, {53, 53, 255}}[band]
					r.lum[i] = 76
				}
			}
		}
		opt.RegionAngle = tc.mode
		paths, ids, _, err := regionHatches(context.Background(), r, &opt, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		var ink [3]float64
		for i, p := range paths {
			a, b := p[0], p[len(p)-1]
			band := ids[i] - 1
			if band < 0 || band >= 3 || min(a.x, b.x) < float64(band*10) || max(a.x, b.x) > float64((band+1)*10) {
				t.Fatalf("%s: stroke %v outside band %d", tc.mode, p, band)
			}
			want := (opt.HatchAngleDeg + float64((band-1)*30)) * math.Pi / 180
			got := math.Atan2(a.y-b.y, b.x-a.x)
			if math.Abs(math.Sin(got-want)) > 1e-6 {
				t.Fatalf("%s: band %d angle %.2f, want %.2f mod pi", tc.mode, band, got, want)
			}
			ink[band] += polylineLength(p)
		}
		if min(ink[0], ink[1], ink[2]) == 0 || tc.gray && !(ink[0] > ink[1] && ink[1] > ink[2]) {
			t.Fatalf("%s gray=%v: ink lengths %v", tc.mode, tc.gray, ink)
		}
	}
}

func TestRegionHatchShapeUsesPaperScaleAndKeepsRampTogether(t *testing.T) {
	r := solidHatchRaster()
	for y := 1; y <= 10; y++ {
		for x := 1; x <= 10; x++ {
			v := uint8(10 * x)
			r.pix[y*r.w+x], r.lum[y*r.w+x] = tracePixel{v, v, v}, float64(v)
		}
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.RegionAngle, opt.WidthMM, opt.HeightMM = "沿形体", 10, 30
	paths, ids, _, err := regionHatches(context.Background(), r, &opt, nil, nil)
	if err != nil || len(paths) == 0 {
		t.Fatalf("shape hatches: paths=%d err=%v", len(paths), err)
	}
	for i, p := range paths {
		if ids[i] != 1 || math.Abs(p[0].x-p[len(p)-1].x) > 1e-6 {
			t.Fatalf("expected one vertical region, got %d %v", ids[i], p)
		}
	}
}
