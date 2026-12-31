package main

import (
	"bytes"
	"context"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"image"
	"math"
	"testing"
)

func TestPressurePreviewWidths(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg := defaultPlotConfig()
	cfg.ImageScale = 256
	cfg.PenWidth = 2
	cfg.Pressure = pressureProfile{
		pressureTones: pressureTones{Count: 4, Gray: [4]int{0, 64, 128, 192}},
		ExtraZ:        [3]float64{.1, .2, .3},
		Widths:        [4]float64{.35, 1.7, .55, .95},
	}
	var lines [][]point
	for _, y := range []float64{80, 110, 140, 170} {
		lines = append(lines, []point{{40, y}, {210, y}})
	}
	v, err := prepareRegions(context.Background(), lines, 0, cfg, []int{1, 2, 3, 4}, []uint8{0, 1, 2, 3}, true)
	if err != nil {
		t.Fatal(err)
	}
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.penWidth.Set(2)
		a.imageScale.Set(256)
		a.preview.Set(v)
		a.finalPreview.Set(true)
		a.previewZoom.Set(2)
		a.previewPanX, a.previewPanY = -128, -128
		a.canvas = ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) { drawPlotPreview(a, p, r) })
		watchPreviewRepaint(a)
	}, 1024, 1024)
	defer tt.Close()
	defer a.closeLife()
	for _, lengths := range []bool{false, true} {
		a.finalPreview.Set(!lengths)
		a.showLengths.Set(lengths)
		tt.Frame()
		bed := a.previewBed(a.canvas.Bounds(), 256)
		img := tt.Image()
		for i, line := range lines {
			pos := previewPoint(point{110, line[0].y}, bed.x, bed.y, bed.scale, bed.size)
			// Weight antialiased edge pixels by coverage against the paper.
			ink := img.RGBAAt(int(pos[0]), int(pos[1])).R
			if ink >= 160 {
				t.Fatalf("missing stroke at %v", pos)
			}
			pixels := 0.0
			for dy := -12; dy <= 12; dy++ {
				r := img.RGBAAt(int(pos[0]), int(pos[1])+dy).R
				pixels += float64(255-r) / float64(255-ink)
			}
			want := cfg.Pressure.Widths[i] * float64(bed.scale)
			if math.Abs(pixels-want) > 1 {
				t.Fatalf("lengths=%v gray %d: %.2f pixels, want %.2f", lengths, i*64, pixels, want)
			}
		}
	}
}

func TestLengthPreviewArcAndLayers(t *testing.T) {
	paths := [][]point{{{0, 0}, {.8, 0}}, {{0, 0}, {1, 0}}, {{0, 0}, {0, 2}, {1, 2}}, {{0, 0}, {10, 0}}}
	arcs := [][]fittedArc{{{start: 0, end: 1, radius: .4, sweep: math.Pi}}, nil, nil, nil}
	v := plotPreview{Paths: paths, ArcPaths: arcs, RegionIDs: []int{0, 1, 0, 2}, ContourPaths: [][]point{paths[0], paths[2]}, HatchPaths: [][]point{paths[1], paths[3]}}
	g := groupLengths(v, 0, true, true, false)
	for i, band := range g {
		if len(band.paths) != 1 {
			t.Fatalf("band %d: %v", i, band.paths)
		}
	}
	g = groupLengths(v, 3, true, false, true)
	if len(g[0].paths) != 0 || len(g[1].paths) != 1 || len(g[2].paths) != 1 || len(g[3].paths) != 0 {
		t.Fatal("arc or hidden layer counted incorrectly")
	}
}

func TestLengthPreviewVectorPenVisibility(t *testing.T) {
	paths := [][]point{{{0, 0}, {2, 0}}, {{0, 1}, {2, 1}}}
	v := plotPreview{Paths: paths, ContourPaths: paths, PenIndices: []int{1, 0}}
	if g := groupLengths(v, 0, false, true, false); len(g[1].paths) != 0 {
		t.Fatal("hidden vector contours counted as hatches without region IDs")
	}
	if g := groupLengths(v, 0, true, false, false); len(g[1].paths) != 2 || len(g[1].pens) != 2 || g[1].pens[0] != 1 || g[1].pens[1] != 0 {
		t.Fatal("visible vector contours lost their pens")
	}
}

func TestLengthPreviewDoesNotChangeJob(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfg := defaultPlotConfig()
	cfg.PenDownZ = 1
	cfg.ImageScale = 256
	var paths [][]point
	for i, length := range []float64{.8, 1.5, 4, 40} {
		for j := range 15 {
			x, y := 50+float64(j)*8, 70+float64(i)*30
			paths = append(paths, []point{{x, y}, {x + length, y}})
		}
	}
	v, err := preparePlotGrouped(context.Background(), paths, 30, cfg)
	if err != nil {
		t.Fatal(err)
	}
	output := func(p plotPreview) string {
		job, e := newPlotJob(p, false)
		if e != nil {
			t.Fatal(e)
		}
		var out bytes.Buffer
		if e = writeGCode(&out, job); e != nil {
			t.Fatal(e)
		}
		return out.String()
	}
	before := output(v)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.image.Set(image.NewGray(image.Rect(0, 0, 256, 256)))
		a.imageScale.Set(256)
		a.preview.Set(v)
		a.showTravel.Set(false)
		a.printer = newPrinterClient(nil)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(10)).Children(func() {
			header(a)
			ui.Row().Style(s.Grow(1), s.Gap(10), s.MinHeight(0), s.Align(s.Stretch)).Children(func() { settingsPanel(a); previewPanel(a); devicePanel(a) })
			footer(a)
		})
		watchPreviewRepaint(a)
	}, 1920, 1080)
	defer tt.Close()
	defer a.closeLife()
	tt.Frame()
	if err := tt.Click("落笔长度"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("<1 mm · 15 笔") {
		t.Fatal("missing short stroke count")
	}
	bed := a.previewBed(a.canvas.Bounds(), 256)
	p := previewPoint(point{50.4, 70}, bed.x, bed.y, bed.scale, bed.size)
	c := tt.Image().RGBAAt(int(p[0]), int(p[1]))
	if c.R <= c.G || c.B <= c.G {
		t.Fatalf("missing magenta short stroke: %v", c)
	}
	if err := tt.Click("轮廓"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("<1 mm · 0 笔") || !tt.HasText("≥10 mm · 15 笔") {
		t.Fatal("hidden contours counted")
	}
	if output(a.preview.Peek()) != before {
		t.Fatal("coloring altered G-code")
	}
}
