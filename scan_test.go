package main

import (
	"math"
	"testing"
)

func TestPressureScanOrderAndLabels(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ = 1
	cfg.Pressure.Gray = [4]int{0, 64, 128, 192}
	cfg.Pressure.ExtraZ = [3]float64{1.015, 1.125, 1.13}
	for n := 1; n <= 4; n++ {
		cfg.Pressure.Count = n
		v, err := pressureScan(cfg, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		box, err := outlineRectangle(v.Paths)
		if err != nil || box[0] != (point{256 - 15*float64(n), 5}) || box[2] != (point{251, 21}) {
			t.Fatalf("outline: %v %v", box, err)
		}
		circle := -1
		var labels, hatches [4]int
		for j, line := range v.Paths {
			if len(line) > 10 {
				circle++
				if line[0] != line[len(line)-1] {
					t.Fatal("open circle")
				}
			}
			cx := box[0].x + 5 + 15*float64(circle)
			z := cfg.pressureZ(circle)
			if line[0].y <= 9 {
				labels[circle]++
				if len(line) != len(scanDigits[n-circle]) || line[0] != (point{cx - 1 + scanDigits[n-circle][0].x, 5 + scanDigits[n-circle][0].y}) {
					t.Fatalf("wrong printed level for circle %d, want %d", circle, n-circle)
				}
				z = cfg.PenDownZ
			} else {
				if len(line) == 2 {
					hatches[circle]++
					if math.Abs(line[1].x-line[0].x-line[1].y+line[0].y) > 1e-8 {
						t.Fatal("hatch angle")
					}
				}
				for _, p := range line {
					if math.Abs(math.Hypot(p.x-cx, p.y-16)-5) > 1e-8 {
						t.Fatal("endpoint outside circle")
					}
				}
			}
			if v.PathZ[j] != z {
				t.Fatalf("path %d Z %g instead of %g", j, v.PathZ[j], z)
			}
		}
		for i := range n {
			if labels[i] != 1 || hatches[i] < 2 {
				t.Fatalf("incomplete pressure sample %d", i)
			}
		}
	}
	cfg.PenUpZ = 1.229
	if _, err := pressureScan(cfg, 0, 0); err == nil {
		t.Fatal("insufficient clearance")
	}
	cfg.PenUpZ = 4
	cfg.PaperHeight = 25
	if _, err := pressureScan(cfg, 0, 0); err == nil {
		t.Fatal("accepted paper too short for labels")
	}
}

func TestCalibrationDepthLimits(t *testing.T) {
	m := levelMap{X: 28, Y: 28, W: 200, H: 200}
	for i := range m.Counts {
		m.Counts[i] = 2
	}
	center := m.contact(point{plotHomeX, plotHomeY})
	for _, d := range []depthSelection{{}, {Count: 5}, {Count: 1, Ticks: [4]int{-1}}, {Count: 2, Ticks: [4]int{1, 1}}, {Count: 1, Ticks: [4]int{6}}} {
		if _, err := d.heights(center); err == nil {
			t.Fatalf("unsafe or invalid depths: %+v", d)
		}
	}
	z, err := (depthSelection{Count: 2, Ticks: [4]int{5, 0}}).heights(center)
	if err != nil || z[0] != 0 || z[1] != .025 {
		t.Fatalf("first continuous mark: %v %v", z, err)
	}
}

func TestCalibrationAdjustedLimits(t *testing.T) {
	m := contactTestMap()
	d := depthSelection{Count: 4, Ticks: [4]int{20, 15, 10, 5}}
	// Edge samples at X=32,224 differ from center by 0.100 mm.
	// Extrapolating to X=5,251 increases that difference to 0.128125.
	const low, high = .1 + .128125, 90 + .025 - .128125
	for _, base := range []float64{low, high, 1.350375} {
		z, err := d.adjustedHeights(m, base)
		if err != nil {
			t.Fatalf("rejected safe base %g: %v", base, err)
		}
		for i, depth := range []float64{.1, .075, .05, .025} {
			if math.Abs(z[i]-(base-depth)) > 1e-12 {
				t.Fatalf("base %g, pressure %d: %g", base, i, z[i])
			}
		}
	}
	for _, base := range []float64{low - 1e-6, high + 1e-6} {
		if _, err := d.heights(base); err != nil {
			t.Fatalf("base %g safe at center: %v", base, err)
		}
		if _, err := d.adjustedHeights(m, base); err == nil || err.Error() != "调平后落笔 Z 超出 0–90 mm，请调整中心接触 Z 或笔压" {
			t.Fatalf("unsafe extrapolation at base %g: %v", base, err)
		}
	}
	single := depthSelection{Count: 1, Ticks: [4]int{20}}
	for _, base := range []float64{math.NaN(), math.Inf(-1), math.Inf(1), -.01, .099, 90.001} {
		if _, err := single.heights(base); err == nil {
			t.Fatalf("accepted invalid center contact %g", base)
		}
	}
}
