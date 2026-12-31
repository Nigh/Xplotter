package main

import (
	"context"
	"fmt"
	"image"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPressureHatchesSplitContinuousToneWithoutInsetGaps(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 100, 20))
	for i := range img.Pix {
		img.Pix[i] = uint8(i % 100)
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 40, 8, 0
	opt.RegionAngle = "固定"
	opt.Pressure = pressureTones{Count: 4, Gray: [4]int{10, 30, 70, 90}}
	var details traceDetails
	var n int
	paths, err := new(scaleCache).traceArtwork(context.Background(), img, opt, &n, &details)
	if err != nil {
		t.Fatal(err)
	}
	hatches := paths[n:]
	if len(details.levels) != len(hatches) {
		t.Fatalf("levels=%v hatches=%d", details.levels, len(hatches))
	}
	// The horizontal row at y=4 runs left to right. With these anchors the
	// rounded samples first cross each midpoint at grays 20, 52 and 84.
	var levels []uint8
	var last point
	for i, line := range hatches {
		if math.Abs(line[0].y-4) > .001 {
			continue
		}
		if len(levels) > 0 && !samePoint(last, line[0]) {
			t.Fatalf("gap between pressure bands: %v, %v", last, line[0])
		}
		last = line[len(line)-1]
		level := details.levels[i]
		if level < 3 && math.Abs(last.x-[3]float64{8, 20.8, 33.6}[level]) > .5 {
			t.Fatalf("level %d ended at %.3f mm", level, last.x)
		}
		levels = append(levels, level)
	}
	if !slices.Equal(levels, []uint8{0, 1, 2, 3}) {
		t.Fatalf("gradient levels %v", levels)
	}
}

func TestPressureFollowsClippingOrderingAndOutput(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ = 1
	cfg.Pressure = pressureProfile{pressureTones: pressureTones{Count: 4, Gray: [4]int{0, 50, 100, 200}, Used: 13}, ExtraZ: [3]float64{1.1, 1.25, 2}}
	paths := [][]point{
		{{80, 30}, {40, 30}},     // contour
		{{1, 35}, {5.2, 35}},     // clipped too short
		{{140, 50}, {1, 50}},     // clipped, lightest pressure
		{{130, 130}, {110, 130}}, // middle pressure
		{{120, 60}, {110, 60}},   // strongest pressure
	}
	for _, regional := range []bool{false, true} {
		preview, err := prepareRegions(context.Background(), paths, 1, cfg, []int{5, 6, 7, 6}, []uint8{2, 3, 2, 0}, regional)
		if err != nil || len(preview.Paths) != 4 || len(preview.PathZ) != 4 {
			t.Fatalf("paths=%d heights=%v err=%v", len(preview.Paths), preview.PathZ, err)
		}
		job, err := newPlotJob(preview, true)
		if err != nil {
			t.Fatal(err)
		}
		preview.PathZ[0] = math.NaN()
		var out strings.Builder
		if err := writeGCode(&out, job); err != nil {
			t.Fatal(err)
		}
		for _, line := range job.Paths {
			p := line[0]
			want := map[float64]float64{30: 1, 50: 2, 130: 1.25, 60: 1}[p.y]
			move := fmt.Sprintf("G0 X%.3f Y%.3f F3000\nG1 Z%.3f F1200", p.x, p.y, want)
			if !strings.Contains(out.String(), move) {
				t.Fatalf("missing %q in %s", move, out.String())
			}
		}
	}
}

func TestPressurePathHeightSafetyAndDuration(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.ZFeed = 60
	job := plotJob{Config: cfg, Paths: [][]point{{{10, 10}, {20, 20}}, {{20, 20}, {30, 30}}}}
	uniform := estimateSeconds(job)
	job.PathZ = []float64{1, 2}
	if got := uniform - estimateSeconds(job); got != 6 {
		t.Fatalf("expected 6 s less Z travel, got %d", got)
	}
	for _, heights := range [][]float64{{1}, {1, -1}, {1, math.NaN()}, {1, 3.901}, {1, 91}} {
		job.PathZ = heights
		if heights[len(heights)-1] == 91 {
			job.Config.PenUpZ = 95
		}
		var out strings.Builder
		if err := writeGCode(&out, job); err == nil || out.Len() != 0 {
			t.Fatalf("unsafe path heights %v reached printer", heights)
		}
	}
}

func TestPressureSettingsAndConfirmation(t *testing.T) {
	a, tt := deviceTestState(t)
	a.switchPen(brush)
	tt.Frame()
	a.pressureCount.Set(3)
	tt.Frame()
	a.pressureGray[1].Set(100)
	a.extraZ[1].Set(.25)
	tt.Frame()
	a.penHeightsConfirmed.Set(true)
	a.extraZ[0].Set(.15)
	tt.Frame()
	if a.penHeightsConfirmed.Peek() || a.pressureProblem() != "" {
		t.Fatalf("editing an active pressure retained confirmation or failed validation: %s", a.pressureProblem())
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := writeAppSettingsFile(path, a.settingsSnapshot()); err != nil {
		t.Fatal(err)
	}
	got, err := readAppSettingsFile(path)
	if err != nil || got.Pressure.Count != 3 || got.Pressure.Gray[1] != 100 || got.Pressure.ExtraZ != [3]float64{.15, .25} {
		t.Fatalf("restored pressure=%+v err=%v", got.Pressure, err)
	}
	for _, edit := range []func(*pressureProfile){
		func(p *pressureProfile) { p.Count = 0 },
		func(p *pressureProfile) { p.Count = 5 },
		func(p *pressureProfile) { p.Gray[1] = p.Gray[0] },
		func(p *pressureProfile) { p.Gray[2] = 90 },
		func(p *pressureProfile) { p.Gray[2] = 255 },
		func(p *pressureProfile) { p.ExtraZ[1] = .1 },
		func(p *pressureProfile) { p.ExtraZ[1] = .15 },
		func(p *pressureProfile) { p.Widths[0] = -.01 },
		func(p *pressureProfile) { p.Widths[2] = math.NaN() },
		func(p *pressureProfile) { p.Widths[3] = maxPressureWidth + .01 },
	} {
		invalid := got
		edit(&invalid.Pressure)
		if invalid.validate() == nil {
			t.Fatalf("accepted invalid pressure %+v", invalid.Pressure)
		}
	}
	a.liftOffset.Set(.099)
	if a.pressureProblem() == "" || a.settingsSnapshot().validate() == nil {
		t.Fatal("accepted a lift offset below 0.1 mm")
	}
}
