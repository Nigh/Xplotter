package main

import (
	"context"
	"image"
	"slices"
	"testing"
)

func TestAdaptiveSparseTones(t *testing.T) {
	manual := pressureTones{Count: 4, Gray: [4]int{0, 64, 128, 192}}
	var h hatchHistogram
	if h.tones(manual) != manual {
		t.Fatal("empty drawing changed the calibrated pressures")
	}
	h[254] = 1000
	if got := h.tones(manual); got.Gray != manual.Gray || got.Used != 8 || got.level(0) != 3 {
		t.Fatalf("uniform highlight did not keep its calibrated level: %v", got)
	}
	h[253], h[20], h[21] = 1, 1, 1
	got := h.tones(manual)
	if err := got.validate(); err != nil || got.Used != 9 || got.Gray[0] != 21 || got.Gray[3] != 254 ||
		got.level(20) != 0 || got.level(21) != 0 || got.level(253) != 3 || got.level(254) != 3 ||
		got.level(137.5) != 0 || got.level(138) != 3 {
		t.Fatalf("nearby shades did not share outer levels: %v, %v", got, err)
	}
	h[120] = 1
	if got := h.tones(manual); got.Used != 13 || got.level(120) != 2 {
		t.Fatalf("wrong physical midpoint: %v", got)
	}
	manual.Gray = [4]int{0, 40, 120, 200}
	if manual.level(19) != 0 || manual.level(20) != 1 || manual.level(21) != 1 {
		t.Fatal("manual pressure did not quantize samples before comparing anchors")
	}
}

func TestAdaptiveWeightedMerges(t *testing.T) {
	anchors := pressureTones{Count: 2, Gray: [4]int{0, 128}}
	// Both gaps are exactly 12. The count limit forces one merge, on the left.
	h := hatchHistogram{40: 3, 52: 1, 64: 1}
	if got := h.tones(anchors); got.Gray != [4]int{43, 64} || got.Used != 3 {
		t.Fatalf("weighted left merge: %v", got)
	}
	h[40] = 0
	if got := h.tones(anchors); got.Gray != [4]int{52, 64} || got.Used != 3 {
		t.Fatalf("merged shades at the separation limit: %v", got)
	}
}

func TestAdaptiveCanvasPressureGeneration(t *testing.T) {
	ctx := context.Background()
	img := image.NewGray(image.Rect(0, 0, 100, 20))
	for i := range img.Pix {
		img.Pix[i] = 90
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 40, 8, 0
	opt.Adaptive, opt.ShowClasses = true, true
	opt.Pressure = pressureTones{Count: 4, Gray: [4]int{0, 64, 128, 192}}
	d := traceDetails{measure: true}
	var n int
	contours, err := new(scaleCache).traceArtwork(ctx, img, opt, &n, &d)
	if err != nil || n != len(contours) || d.histogram[90] == 0 || d.generate == nil {
		t.Fatalf("measurement: %d contours, %d paths, %d samples, %v", n, len(contours), d.histogram[90], err)
	}
	for _, want := range []uint8{1, 3, 1} {
		total := d.histogram
		if want == 3 {
			total[20]++ // a darker, disconnected component
		}
		tones := total.tones(opt.Pressure)
		lines, ids, levels, mask, err := d.generate(ctx, tones)
		if err != nil || len(lines) == 0 || len(lines) != len(ids) || len(lines) != len(levels) ||
			mask.At(50, 10) != pressureColors[want] {
			t.Fatalf("tones=%v levels=%v err=%v", tones, levels, err)
		}
		for i, level := range levels {
			if level != want || ids[i] <= 0 || polylineLength(lines[i]) < opt.MinStrokeMM {
				t.Fatalf("level=%d want=%d region=%d line=%v", level, want, ids[i], lines[i])
			}
		}
		cfg := defaultPlotConfig()
		cfg.Pressure = pressureProfile{pressureTones: tones, ExtraZ: [3]float64{.1, .2, .3}}
		preview, err := prepareRegions(ctx, lines, 0, cfg, ids, levels, true)
		if err != nil || len(preview.PathZ) == 0 {
			t.Fatalf("pressure output: %v", err)
		}
		for _, z := range preview.PathZ {
			if z != cfg.pressureZ(int(want)) {
				t.Fatalf("level %d exported Z=%v", want, z)
			}
		}
	}
}

func TestAdaptiveOnlyCountsAcceptedRows(t *testing.T) {
	r := solidHatchRaster()
	// Rows at 0 and 5 mm print. The last row is below the paper cutoff but
	// too light for this hatch pass; the remaining pixels are never sampled.
	for i := range r.lum {
		switch i / r.w {
		case 1:
			r.lum[i] = 60
		case 5, 6:
			r.lum[i] = 90
		case 10:
			r.lum[i] = 200
		default:
			r.lum[i] = 255
		}
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM = 10, 10
	opt.HatchSpacingMM, opt.HatchAngleDeg = 5, 0
	opt.Adaptive = true
	opt.Pressure = pressureTones{Count: 2, Gray: [4]int{0, 128}}
	_, _, levels, err := regionHatches(context.Background(), r, &opt, nil, nil)
	if err != nil || opt.Pressure.Gray != [4]int{60, 90} || !slices.Equal(levels, []uint8{0, 1}) {
		t.Fatalf("tones=%v levels=%v err=%v", opt.Pressure, levels, err)
	}
}

func TestAdaptiveTraceUsesVectorClearanceAndColors(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 100, 20))
	for i := range img.Pix {
		img.Pix[i] = uint8(i % 100)
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 40, 8, 0
	opt.Adaptive, opt.ShowClasses = true, true
	opt.Pressure = pressureTones{Count: 2, Gray: [4]int{0, 192}}
	var cache scaleCache
	var full, details traceDetails
	var rasterContours int
	if _, err := cache.traceArtwork(context.Background(), img, opt, &rasterContours, &full); err != nil {
		t.Fatal(err)
	}
	// Clear the right half of every hatch row, leaving only grays 0..49.
	for y := 0.0; y <= opt.HeightMM; y += opt.HatchSpacingMM {
		details.vectorContours = append(details.vectorContours, []point{{20, y}, {40, y}})
	}
	var contours int
	paths, err := cache.traceArtwork(context.Background(), img, opt, &contours, &details)
	if err != nil {
		t.Fatal(err)
	}
	if contours != rasterContours || len(paths) != contours+len(details.levels) {
		t.Fatal("vector clearance paths were emitted as raster paths")
	}
	if full.tones.Gray[1] < 50 || details.tones.Gray[1] >= 50 || !slices.Contains(details.levels, 0) || !slices.Contains(details.levels, 1) {
		t.Fatalf("tones=%v levels=%v", details.tones, details.levels)
	}
	for _, line := range paths[contours:] {
		for _, p := range line {
			if p.x >= 20 {
				t.Fatalf("hatch entered vector clearance at %v", p)
			}
		}
	}
	if details.mask.At(5, 10) != pressureColors[0] || details.mask.At(40, 10) != pressureColors[1] {
		t.Fatal("classification does not use resolved pressure levels")
	}
}
