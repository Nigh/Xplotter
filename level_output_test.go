package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func outputTestLevel() *levelMap {
	m := &levelMap{X: 28, Y: 28, W: 200, H: 200}
	for i := range m.Counts {
		m.Counts[i] = 3 + 3*(i%5)
	}
	return m
}

func TestLevelOutputSamplesLongStrokeAtDrawingHeight(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ = 1
	job := plotJob{Config: cfg, Level: outputTestLevel(), Paths: [][]point{{{48, 128}, {208, 128}}}, PathZ: []float64{1.25}}
	home := job.Level.height(point{128, 128})
	for _, standalone := range []bool{false, true} {
		var out strings.Builder
		if err := writeGCode(&out, job, standalone); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("G0 X48.000 Y128.000 F3000\nG1 Z%.3f F1200\n", 1.25+job.Level.height(point{48, 128})-home)
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing compensated drop %q", want)
		}
		prev := 48.0
		for line := range strings.Lines(out.String()) {
			if !strings.HasPrefix(line, "G1 X") {
				continue
			}
			var x, y, z float64
			if _, err := fmt.Sscanf(line, "G1 X%f Y%f Z%f F1200", &x, &y, &z); err != nil {
				t.Fatalf("invalid move %q: %v", line, err)
			}
			wantZ := 1.25 + job.Level.height(point{x, y}) - home
			if x <= prev || x-prev > 2.001 || y != 128 || math.Abs(z-wantZ) > .000501 {
				t.Fatalf("after X%.3f got %q, want Z%.3f", prev, line, wantZ)
			}
			prev = x
		}
		if prev != 208 || !strings.Contains(out.String(), "G0 Z4.000 F1200\nG0 Z24.000 F1200") {
			t.Fatalf("wrong endpoint X%.3f or modified pen lift", prev)
		}
	}
}

func TestLevelOutputRejectsUnsafeJobsBeforeWriting(t *testing.T) {
	for _, tc := range []struct {
		name       string
		count      int
		down, up   float64
		start, end float64
	}{
		{"invalid map", maxLevelLines + 1, 1, 4, 30, 128},
		{"drop below zero", 2, .05, 4, 88, 128},
		{"endpoint above home", 15, 89.95, 92, 128, 88},
		{"interior below zero", 2, .05, 4, 30, 128},
		{"interior too close to lift", 15, 1, 1.55, 30, 128},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := outputTestLevel()
			for i := range m.Counts {
				m.Counts[i] = 8
				if i%5 == 1 {
					m.Counts[i] = tc.count
				}
			}
			cfg := defaultPlotConfig()
			cfg.PenDownZ, cfg.PenUpZ = tc.down, tc.up
			job := plotJob{Config: cfg, Level: m, Paths: [][]point{{{128, 128}, {150, 128}}, {{tc.start, 128}, {tc.end, 128}}}}
			for _, standalone := range []bool{false, true} {
				var out strings.Builder
				if err := writeGCode(&out, job, standalone); err == nil || out.Len() != 0 {
					t.Fatalf("unsafe job wrote %d bytes, error %v", out.Len(), err)
				}
			}
		})
	}
}

func TestLevelOutputSplitsArcsByLength(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ, cfg.DrawFeed = 1, 60
	for _, tc := range []struct {
		sweep  float64
		cmd    string
		pieces int
	}{{.5, "G3", 1}, {-1.5, "G2", 1}, {1.51, "G3", 2}, {-3.1, "G2", 3}} {
		at := func(angle float64) point {
			return point{128 + 20*math.Cos(angle), 128 + 20*math.Sin(angle)}
		}
		poly := make([]point, 65)
		for i := range poly {
			poly[i] = at(tc.sweep * float64(i) / 64)
		}
		job := plotJob{Config: cfg, Paths: [][]point{poly}, ArcFitting: true, Level: outputTestLevel()}
		if tc.sweep == -1.5 {
			// Exactly 30 mm, independent of circle-fit roundoff.
			job.ArcPaths = [][]fittedArc{{{end: 64, center: point{128, 128}, radius: 20, sweep: tc.sweep}}}
		}
		var out strings.Builder
		if err := writeGCode(&out, job, false); err != nil {
			t.Fatal(err)
		}
		if strings.Count(out.String(), tc.cmd+" X") != tc.pieces {
			t.Fatalf("sweep %v: %s", tc.sweep, out.String())
		}
		for k := 1; k <= tc.pieces; k++ {
			p := at(tc.sweep * float64(k) / float64(tc.pieces))
			want := fmt.Sprintf("%s X%.3f Y%.3f Z%.3f I", tc.cmd, p.x, p.y, 1+(job.Level.height(p)-job.levelHome()))
			if !strings.Contains(out.String(), want) {
				t.Fatalf("missing %q in %s", want, out.String())
			}
		}
		if _, err := gcodePackets(out.String(), 800, point{128, 128}, cfg.CurrentZ, directPacketSeconds); err != nil {
			t.Fatal(err)
		}
		job.ArcFitting = false
		out.Reset()
		if err := writeGCode(&out, job, false); err != nil || strings.Count(out.String(), "G1 X") != 64 {
			t.Fatalf("disabled fitting lost original vertices: %v, %s", err, out.String())
		}
	}
}

func TestLevelDirectPacketsInterpolateXYZ(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ, cfg.DrawFeed = 1, 12
	start := point{128, 128}
	job := plotJob{Config: cfg, Level: outputTestLevel(), Paths: [][]point{{start, {132, 128}}}}
	var out strings.Builder
	if err := writeGCode(&out, job, false); err != nil {
		t.Fatal(err)
	}
	packets, err := gcodePackets(out.String(), 800, start, cfg.CurrentZ, directPacketSeconds)
	if err != nil {
		t.Fatal(err)
	}
	prev := start.x
	for _, packet := range packets {
		for _, line := range packet.lines {
			if !strings.HasPrefix(line, "G1 X") {
				continue
			}
			var x, y, z float64
			if _, err := fmt.Sscanf(line, "G1 X%f Y%f Z%f F12", &x, &y, &z); err != nil {
				t.Fatalf("invalid direct XYZ move %q: %v", line, err)
			}
			want := 1 + job.Level.height(point{x, y}) - job.Level.height(start)
			if x <= prev || x-prev > 1.001 || y != 128 || math.Abs(z-want) > .0011 {
				t.Fatalf("bad direct split after X%.3f: %s, want Z%.3f", prev, line, want)
			}
			prev = x
		}
	}
	if prev != 132 {
		t.Fatalf("last direct move reached X%.3f", prev)
	}
}
