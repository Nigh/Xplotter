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
	cfg.PenUpZ = 1.6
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
	for _, d := range []depthSelection{{}, {Count: 5}, {Count: 1, Ticks: [4]int{-1}}, {Count: 2, Ticks: [4]int{1, 1}}, {Count: 1, Ticks: [4]int{6}}} {
		if _, err := d.heights(m); err == nil {
			t.Fatalf("unsafe or invalid depths: %+v", d)
		}
	}
	z, err := (depthSelection{Count: 2, Ticks: [4]int{5, 0}}).heights(m)
	if err != nil || z[0] != 0 || z[1] != .025 {
		t.Fatalf("first continuous mark: %v %v", z, err)
	}
}
