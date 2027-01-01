package main

import (
	"image"
	"image/color"
	"maps"
	"math"
	"testing"
)

func TestLineArtThresholdOnScannedColors(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 300, 100))
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			img.Set(x, y, color.Gray{uint8(234 + (x*37+y*53)%9)})
		}
	}
	for x := 10; x < 290; x++ {
		img.Set(x, 20, color.Gray{205})
		img.Set(x, 24, color.Gray{205})
		for y := 21; y < 24; y++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 245, G: 22, B: 22, A: 255})
		}
		img.Set(x, 54, color.Gray{220})
		img.Set(x, 70, color.Gray{25})
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 30, 10
	in.options.HSL.ranges = append(in.options.HSL.ranges, hslRange{0, 360, 0, 20, 0, 100})
	for _, tc := range []struct {
		threshold float64
		lines     int
	}{{10, 3}, {80, 3}, {200, 2}} {
		in.options.EdgeThreshold = tc.threshold
		r := lineResult(t, in)
		if len(r.Paths) != tc.lines || r.lineInks[0].rule != 1 || r.lineInks[len(r.Paths)-1].rule != 3 {
			t.Fatalf("threshold %v: paper, gray fringe or missing ink: %v", tc.threshold, r.lineInks)
		}
		for _, p := range r.Paths {
			if polylineLength(p) < 27 {
				t.Fatalf("broken stroke: %v", p)
			}
		}
	}
}

func TestLineArtGradientGapAndSpurs(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 400, 60))
	for x := 20; x < 380; x++ {
		if x != 100 {
			v := uint8(x / 2)
			img.SetNRGBA(x, 30, color.NRGBA{255, v, v, 255})
		}
		if x%20 == 0 && x != 100 {
			for y := 28; y < 30; y++ {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, A: 255})
			}
		}
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM, in.options.MinStrokeMM = 20, 3, 1
	r := lineResult(t, in)
	if len(r.Paths) != 1 || polylineLength(r.Paths[0]) < 17.9 {
		t.Fatalf("gradient gap or sub-nib branches caused %d strokes", len(r.Paths))
	}
}

func TestLineArtSegmentBudget(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1600, 240))
	red := color.NRGBA{R: 255, A: 255}
	for x := 30; x < 1570; x++ {
		img.SetNRGBA(x, 20, red)
		img.SetNRGBA(x, 135+int(math.Round(65*math.Sin(float64(x)/120))), red)
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 160, 24
	r := lineResult(t, in)
	if len(r.Paths) != 2 || len(r.Paths[0]) != 2 || len(r.Paths[1]) > 150 || polylineLength(r.Paths[1]) < 160 {
		n, _ := segmentCount(t.Context(), r.Paths)
		t.Fatalf("pixel stairs or lost bends: %d strokes, %d segments", len(r.Paths), n)
	}
	in.options.WidthMM, in.options.HeightMM = 800, 120
	if r := lineResult(t, in); len(r.Paths) != 2 || len(r.Paths[0]) != 2 {
		t.Fatal("coarse straight line retained pixel moves")
	}
}

func TestLineArtNibClearance(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 240, 160))
	red, blue := color.NRGBA{R: 120, A: 255}, color.NRGBA{B: 255, A: 255}
	for x := 10; x < 230; x++ {
		img.SetNRGBA(x, 70, red)
	}
	for y := 10; y < 150; y++ {
		img.SetNRGBA(100, y, blue)
	}
	for x := 110; x < 200; x++ {
		img.SetNRGBA(x, 74, blue)
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 24, 16
	r := lineResult(t, in)
	r.parts[0].frame.x, r.parts[0].frame.y = 20, 20
	cfg := defaultPlotConfig()
	cfg.PenWidth = .3
	cfg.inks = lineTestMapping(t)
	cfg.Pressure = pressureProfile{pressureTones: evenTones(3), ExtraZ: [3]float64{.3, .4}}
	run := func(prev plotPreview, count int) plotPreview {
		t.Helper()
		v, err := prepareComponents(t.Context(), r.parts, cfg, false, prev)
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Paths) != count || v.penIndex(0) != 1 || polylineLength(v.Paths[0]) < 21.8 {
			t.Fatal("lost continuous ink or kept unprintable parallel stroke", v.Paths)
		}
		for i, p := range v.Paths {
			for j, q := range v.Paths[:i] {
				if v.penIndex(i) == v.penIndex(j) {
					continue
				}
				width := func(k int) float64 { return float64(cfg.strokeWidth(v.penIndex(k), v.pressureBand(k), .3, 1)) }
				minGap := (width(i) + width(j)) / 2
				for a, b := range p[1:] {
					for c, d := range q[1:] {
						if strokeDistanceSquared(p[a], b, q[c], d) < minGap*minGap {
							t.Fatalf("nib overlap: %v %v", p, q)
						}
					}
				}
			}
		}
		checkColdGeometry(t, r.parts, v)
		return v
	}
	wide := run(plotPreview{}, 3)
	m := *cfg.inks
	m.profiles = maps.Clone(m.profiles)
	p := m.profiles["#FF0000"]
	p.Widths = [4]float64{.25, .2, .15}
	m.profiles["#FF0000"] = p
	cfg.inks = &m
	narrow := run(wide, 4)
	if len(wide.Paths) != 3 || len(narrow.Paths) != 4 {
		t.Fatal("changed frozen preview")
	}
}
