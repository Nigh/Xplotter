package main

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func lineTestInput(img image.Image) traceInput {
	return traceInput{image: img, layerID: 1, lineArt: true, vectorTolerance: .02, options: traceOptions{
		WidthMM: 120, HeightMM: 100, MinStrokeMM: .5, PenWidthMM: .35, Pressure: evenTones(3),
		Mode: modeAnimeLineHatch, Hatch: true, CrossHatch: true, ContourPasses: 3, ProtectText: true,
		HSL: &hslPalette{ranges: []hslRange{{350, 10, 20, 100, 0, 100}, {220, 260, 20, 100, 0, 100}}},
	}}
}

func lineResult(t *testing.T, in traceInput) traceResult {
	t.Helper()
	cache := in.components()
	if err := cache.resolve(t.Context(), new(scaleCache)); err != nil {
		t.Fatal(err)
	}
	return cache.publish(in.scene)
}

func lineTestImage() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for x := 10; x < 110; x++ {
		img.SetNRGBA(x, 10, color.NRGBA{128, 0, 0, 255})
		img.SetNRGBA(x, 30, color.NRGBA{255, 176, 176, 255})
		img.SetNRGBA(x, 50, color.NRGBA{0, 0, 255, 255})
		v := uint8((x - 10) * 176 / 99)
		img.SetNRGBA(x, 70, color.NRGBA{255, v, v, 255})
	}
	return img
}

func TestLineArtCenterlines(t *testing.T) {
	in := lineTestInput(lineTestImage())
	r := lineResult(t, in)
	if r.ContourCount != 4 || len(r.Paths) != 4 || !slices.Equal(r.lineInks, []lineInk{{1, 0}, {1, 2}, {2, 0}, {1, 2}}) || r.unmatched != 0 || r.inks != nil || r.classes != nil || r.tones.Count != 0 || len(r.levels)+len(r.ids) != 0 {
		t.Fatalf("unexpected centerlines: %d %+v unmatched=%d", len(r.Paths), r.lineInks, r.unmatched)
	}
	in.options.HSL = emptyHSL
	if r := lineResult(t, in); len(r.Paths) != 0 || r.unmatched != 4 {
		t.Fatal("empty palette", r.unmatched)
	}
	in.options.HSL = nil
	in.options.Adaptive = true
	r = lineResult(t, in)
	if len(r.Paths) != 4 || r.lineInks[0].rule != 0 || r.lineTones.Used == 0 || r.tones.Count != 0 {
		t.Fatal("monochrome or adaptive anchors", r.lineInks, r.lineTones)
	}
	in.options.Preprocess.RotateSteps = 1
	in.options.WidthMM, in.options.HeightMM = 100, 120
	if r := lineResult(t, in); len(r.Paths) != 4 || r.Paths[0][0].x != r.Paths[0][len(r.Paths[0])-1].x {
		t.Fatal("rotation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cache := in.components()
	if err := cache[0].computeLineArt(ctx); !errors.Is(err, context.Canceled) || cache[0].result != nil {
		t.Fatal("published canceled trace")
	}
}

func TestLineArtStrokeStyle(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	draw.Draw(img, image.Rect(8, 10, 112, 19), image.NewUniform(color.NRGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(8, 60, 112, 61), image.NewUniform(color.NRGBA{B: 255, A: 255}), image.Point{}, draw.Src)
	svg := lineSVG(t, `<svg viewBox="0 0 120 100"><g transform="scale(2)" stroke="red" stroke-width="1.6"><path d="M5 7H55"/></g><path fill="red" d="M8 30H110"/><path stroke="blue" stroke-width="0.5%" d="M8 60H110"/></svg>`)
	for _, src := range []image.Image{img, svg} {
		in := lineTestInput(src)
		in.options.PenWidthMM = 1
		in.options.StrokeStyle = "居中单线"
		r := lineResult(t, in)
		if len(r.Paths) != 2 || r.lineInks[0].rule != 1 || r.lineInks[1].rule != 2 {
			t.Fatal("single", r.lineInks)
		}
		in.options.StrokeStyle = "自适应多线"
		multi := lineResult(t, in)
		if len(multi.Paths) < 4 || multi.ContourCount != len(multi.Paths) || len(multi.lineInks) != len(multi.Paths) || multi.unmatched != 0 {
			t.Fatal("adaptive", multi.lineInks)
		}
		var blue int
		ys := map[float64]bool{}
		for i, path := range multi.Paths {
			switch multi.lineInks[i] {
			case r.lineInks[0]:
				ys[path[0].y] = true
			case r.lineInks[1]:
				blue++
			default:
				t.Fatal("lost rule or pressure", multi.lineInks)
			}
		}
		if blue != 1 || len(ys) < 3 {
			t.Fatal("thin stroke repeated or thick lanes stacked", blue, ys)
		}
		if src == svg && !slices.Equal(multi.parts[0].trace.vectorSpans[0].sources, []int{0, 0, 0, 2}) {
			t.Fatal("wrong stroke widths or missing source", multi.parts[0].trace.vectorSpans)
		}
	}
	d := sheetWorkspace(t, nil)
	d.finishImport(0, "lines.png", img, nil)
	d.setLineArt(true)
	d.denoise.Set(0)
	d.openPen.Set(true)
	d.settleSheet(t)
	clickHSLPanel(t, d.tt, "轮廓笔法")
	if err := d.tt.Click("自适应多线"); err != nil {
		t.Fatal(err)
	}
	d.settleSheet(t)
	if len(d.preview.Peek().Paths) < 4 || !d.tt.HasText("粗线按原图宽度补画平行线") {
		t.Fatal("adaptive preview", d.strokeStyle.Peek(), len(d.preview.Peek().Paths))
	}
	clickHSLPanel(t, d.tt, "轮廓笔法")
	if err := d.tt.Click("居中单线"); err != nil {
		t.Fatal(err)
	}
	d.settleSheet(t)
	if len(d.preview.Peek().Paths) != 2 || d.packets.Len() != 0 {
		t.Fatal("single preview", len(d.preview.Peek().Paths))
	}
}

func TestLineArtBoundaries(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	for x := 10; x < 110; x++ {
		c := color.NRGBA{255, 0, 0, 255}
		if x >= 60 {
			c = color.NRGBA{0, 0, 255, 255}
		}
		img.SetNRGBA(x, 15, c)
		if x >= 50 && x < 70 {
			c = color.NRGBA{0, 255, 0, 255}
		}
		img.SetNRGBA(x, 50, c)
		img.SetNRGBA(x, 60, color.NRGBA{243, 255, 255, 255})
		img.SetNRGBA(x, 80, color.NRGBA{255, 255, 0, 255})
	}
	in := lineTestInput(img)
	in.options.HSL.ranges = append(in.options.HSL.ranges, hslRange{55, 65, 50, 100, 0, 100})
	r := lineResult(t, in)
	if len(r.Paths) != 5 || r.unmatched != 1 || r.lineInks[4].rule != 3 || r.Paths[0][len(r.Paths[0])-1].x != 59.5 || r.Paths[1][0].x != 60.5 || r.Paths[2][len(r.Paths[2])-1].x != 49.5 || r.Paths[3][0].x != 70.5 {
		t.Fatal("color boundaries", r.lineInks, r.unmatched)
	}
	in.options.HSL = nil
	in.options.Preprocess.Invert = true
	in.image = image.NewNRGBA(img.Bounds())
	if r := lineResult(t, in); len(r.Paths) != 0 {
		t.Fatal("inverted transparency became ink")
	}
	thin := image.NewNRGBA(image.Rect(0, 0, 2400, 200))
	for x := 100; x < 2300; x++ {
		thin.SetNRGBA(x, 100, color.NRGBA{255, 0, 0, 255})
	}
	in = lineTestInput(thin)
	in.options.WidthMM, in.options.HeightMM = 24, 2
	if r := lineResult(t, in); len(r.Paths) != 1 || r.lineInks[0].rule != 1 || r.unmatched != 0 {
		t.Fatal("reduced stroke lost source color", r.lineInks, r.unmatched)
	}
}

func TestLineArtFaintAndInternalEdges(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	fill := func(box image.Rectangle, c color.NRGBA) {
		draw.Draw(img, box, image.NewUniform(c), image.Point{}, draw.Src)
	}
	fill(image.Rect(10, 5, 110, 6), color.NRGBA{A: 10})
	fill(image.Rect(10, 15, 60, 90), color.NRGBA{R: 255, A: 255})
	fill(image.Rect(60, 15, 110, 90), color.NRGBA{G: 130, A: 255})
	fill(image.Rect(20, 22, 21, 82), color.NRGBA{A: 255})
	in := lineTestInput(img)
	in.options.HSL = nil
	// Count actual intersections: no duplicate edges of the black line,
	// no phantom skeleton through the interior of the solid rectangle.
	for _, style := range []string{"居中单线", "自适应多线"} {
		in.options.StrokeStyle = style
		got := lineResult(t, in)
		var xs []float64
		faint := false
		for _, line := range got.Paths {
			if line[0].y == 94.5 && polylineLength(line) >= 98 {
				faint = true
			}
			for i, p := range line[1:] {
				q := line[i]
				if min(p.y, q.y) <= 50 && max(p.y, q.y) > 50 {
					xs = append(xs, p.x)
				}
			}
		}
		slices.Sort(xs)
		if !faint || len(xs) != 4 || xs[0] != 10.5 || xs[1] != 20.5 || xs[2] < 59 || xs[2] > 61 || xs[3] != 109.5 {
			t.Fatal(style, "faint line, silhouette, dark ink or equal-luminance edge", faint, xs)
		}
	}
	in.options.EdgeThreshold = 200
	for _, path := range lineResult(t, in).Paths {
		if path[0].y == 94.5 {
			t.Fatal("line sensitivity ignored")
		}
	}
	fill(img.Bounds(), color.NRGBA{245, 245, 245, 255})
	in.options.EdgeThreshold = 80
	if got := lineResult(t, in); len(got.Paths) > 0 {
		t.Fatal("flat paper turned into lines")
	}
}

func TestLineArtJoinBeforeLengthFilter(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 6, 5
	in.options.MinStrokeMM = .5
	red, blue := color.NRGBA{R: 255, A: 255}, color.NRGBA{B: 255, A: 255}
	for x := 10; x < 28; x++ {
		if x != 18 && x != 19 {
			img.SetNRGBA(x, 10, red)
		}
	}
	for _, style := range []string{"居中单线", "自适应多线"} {
		in.options.StrokeStyle = style
		for _, turn := range []int{0, 1} {
			in.options.Preprocess.RotateSteps = turn
			if turn == 1 {
				in.options.WidthMM, in.options.HeightMM = 5, 6
			}
			r := lineResult(t, in)
			if len(r.Paths) != 1 || polylineLength(r.Paths[0]) < .84 || r.lineInks[0].rule != 1 {
				t.Fatal("lost joined short fragments", style, turn, r.Paths)
			}
			in.options.WidthMM, in.options.HeightMM = 6, 5
		}
	}
	in.options.Preprocess.RotateSteps = 0
	in.options.MinStrokeMM = 0
	in.options.HSL = &hslPalette{ranges: []hslRange{fullHSL()}}
	for x := 20; x < 28; x++ {
		img.SetNRGBA(x, 10, blue)
	}
	if got := lineResult(t, in); len(got.Paths) != 2 {
		t.Fatal("different colors joined inside a shared range", got.Paths)
	}
	for x := 20; x < 28; x++ {
		img.SetNRGBA(x, 10, red)
	}
	img.SetNRGBA(20, 10, color.NRGBA{})
	img.SetNRGBA(21, 10, color.NRGBA{})
	if got := lineResult(t, in); len(got.Paths) != 2 {
		t.Fatal("bridged deliberate whitespace", got.Paths)
	}
}

// Compare against a separately constructed, transparent single-pen image.
// Contour inspection sorts the combined output, not the single-pen paths.
func checkLinePlane(t *testing.T, in traceInput, got traceResult, rule int, only image.Image) {
	t.Helper()
	in.image, in.options.HSL, in.linePalette = only, nil, nil
	want := lineResult(t, in)
	var paths [][]point
	for i, ink := range got.lineInks {
		if ink.rule == rule {
			paths = append(paths, got.Paths[i])
		}
	}
	if len(paths) != len(want.Paths) {
		t.Fatalf("rule %d: %d paths, isolated image has %d", rule, len(paths), len(want.Paths))
	}
	for _, path := range want.Paths {
		i := slices.IndexFunc(paths, func(p []point) bool { return slices.Equal(p, path) })
		if i < 0 {
			t.Fatalf("rule %d: isolated stroke %v to %v changed", rule, path[0], path[len(path)-1])
		}
		paths = slices.Delete(paths, i, i+1)
	}
}

func TestLineArtFilteredGap(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	red := color.NRGBA{R: 255, A: 255}
	for x := 10; x < 110; x++ {
		if x != 59 {
			img.SetNRGBA(x, 10, red)
		}
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 12, 10
	for turn := range 4 {
		in.options.Preprocess.RotateSteps = turn
		img.SetNRGBA(59, 10, color.NRGBA{})
		want := lineResult(t, in)
		if len(want.Paths) != 1 || polylineLength(want.Paths[0]) < 9.8 {
			t.Fatal("ordinary small gap not repaired", turn)
		}
		for _, c := range []color.NRGBA{{G: 255, A: 255}, {B: 255, A: 255}} {
			img.SetNRGBA(59, 10, c)
			got := lineResult(t, in)
			if len(got.Paths) != 1 || got.lineInks[0].rule != 1 || !slices.Equal(got.Paths[0], want.Paths[0]) {
				t.Fatal("excluded color changed small-gap repair", turn, c, got.lineInks)
			}
		}
		in.options.WidthMM, in.options.HeightMM = in.options.HeightMM, in.options.WidthMM
	}
}

func TestLineArtPerPenLengthFilter(t *testing.T) {
	// All eight runs are shorter than 1 mm when isolated. Lowering the
	// cutoff to .6 mm keeps each .7 mm run but not the .5 mm speck.
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	for x := 10; x < 74; x++ {
		c := color.NRGBA{R: 255, A: 255}
		if (x-10)/8%2 == 1 {
			c = color.NRGBA{B: 255, A: 255}
		}
		img.SetNRGBA(x, 20, c)
		if x < 16 {
			img.SetNRGBA(x, 40, c)
		}
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM, in.options.MinStrokeMM = 12, 10, 1
	in.options.HSL = nil
	var stats geometryStats
	ctx := context.WithValue(t.Context(), geometryStatsKey{}, &stats)
	mono := in.components()
	if err := mono.resolve(ctx, new(scaleCache)); err != nil {
		t.Fatal(err)
	}
	base := mono.publish(nil)
	if len(base.Paths) != 1 || len(base.Paths[0]) != 2 {
		t.Fatal("lost line or kept speck", base.Paths)
	}
	m := lineTestMapping(t)
	in.options.HSL = m.palette
	if filtered := lineResult(t, in); len(filtered.Paths) != 0 {
		t.Fatal("neighboring ink bypassed minimum length", filtered.lineInks)
	}
	in.options.MinStrokeMM = .6
	multi := in.components()
	multi.reuse(mono)
	multi.schedule(ctx, nil)
	defer multi.cancelWork()
	if err := multi.resolve(ctx, new(scaleCache)); err != nil {
		t.Fatal(err)
	}
	r := multi.publish(nil)
	if stats.trace != 3 || len(r.Paths) != 8 || r.unmatched != 0 {
		t.Fatal("expected one monochrome and two independent ink layers", stats.trace, r.lineInks, r.unmatched)
	}
	in.options.Adaptive = true
	adjusted := in.components()
	adjusted.reuse(multi)
	if err := adjusted.resolve(ctx, new(scaleCache)); err != nil {
		t.Fatal(err)
	}
	if stats.trace != 3 || adjusted[0].drawing != multi[0].drawing {
		t.Fatal("pressure adjustment retraced ink masks")
	}
	for i, p := range r.Paths {
		x := float64(10+8*i) / 10
		if r.lineInks[i].rule != 1+i%2 || len(p) != 2 || !samePoint(p[0], point{x + .05, 7.95}) || !samePoint(p[1], point{x + .75, 7.95}) {
			t.Fatal("color run extended past its own pixels", i, p)
		}
	}
	cfg := defaultPlotConfig()
	cfg.inks, cfg.MinStrokeMM = m, in.options.MinStrokeMM
	cfg.Pressure = pressureProfile{pressureTones: evenTones(3), ExtraZ: [3]float64{.3, .4}}
	r.parts[0].frame.x, r.parts[0].frame.y = 20, 20
	v, err := prepareComponents(ctx, r.parts, cfg, false, plotPreview{})
	if err != nil {
		t.Fatal(err)
	}
	job, err := newPlotJob(v, false)
	if err != nil {
		t.Fatal(err)
	}
	batches, err := job.colorBatches()
	if err != nil || len(batches) != 2 || len(batches[0].Paths) != 4 || len(batches[1].Paths) != 4 {
		t.Fatal("output filtered short color runs", err, len(v.Paths))
	}
}

func TestLineArtCoverageFades(t *testing.T) {
	img := image.NewNRGBA(image.Rect(7, 11, 247, 75))
	redOnly := image.NewNRGBA(img.Bounds())
	paleOnly := image.NewNRGBA(img.Bounds())
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 24, 6.4
	in.options.Preprocess = defaultPreprocessOptions()
	in.options.HSL.ranges[0].LMax = 60
	for x := 10; x < 230; x++ {
		c := color.NRGBA{R: 255, A: 255}
		if x >= 101 && x < 109 {
			c.A = 85
			paleOnly.SetNRGBA(x, 20, c)
		} else {
			redOnly.SetNRGBA(x, 20, c)
		}
		img.SetNRGBA(x, 20, c)
		img.SetNRGBA(x, 44, color.NRGBA{A: 4})
	}
	for _, style := range []string{"居中单线", "自适应多线"} {
		in.options.StrokeStyle = style
		r := lineResult(t, in)
		if len(r.Paths) != 2 || r.unmatched != 1 {
			t.Fatal(style, "unassigned alpha inherited its neighbors", r.lineInks, r.unmatched)
		}
		checkLinePlane(t, in, r, 1, redOnly)
	}
	in.options.HSL.ranges = append(in.options.HSL.ranges, hslRange{350, 10, 20, 100, 80, 90})
	r := lineResult(t, in)
	if len(r.Paths) != 3 || r.unmatched != 0 || r.lineInks[1].rule != 3 {
		t.Fatal("explicit pale ink lost", r.lineInks, r.unmatched)
	}
	checkLinePlane(t, in, r, 1, redOnly)
	checkLinePlane(t, in, r, 3, paleOnly)
}

func TestLineArtFadingHairlineOnPaper(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 200, 40))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for x := 8; x < 192; x++ {
		var c color.Gray
		if x%18 < 8 {
			c.Y = 251
		}
		img.SetGray(x, 20, c)
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 20, 4
	in.options.Preprocess = defaultPreprocessOptions()
	in.options.HSL = nil
	r := lineResult(t, in)
	if len(r.Paths) != 1 || polylineLength(r.Paths[0]) < 18 {
		t.Fatalf("opaque fade split into %d strokes", len(r.Paths))
	}
}

func TestLineArtScannedStroke(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 256, 80))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for x := 12; x < 244; x++ {
		for y := 30; y < 39; y++ {
			img.SetGray(x, y, color.Gray{Y: 50})
		}
		// A repeating pale compression fringe must not grow skeleton spurs.
		for y := range x % 4 {
			img.SetGray(x, 29-y, color.Gray{Y: uint8(240 + 4*y)})
			img.SetGray(x, 39+y, color.Gray{Y: uint8(240 + 4*y)})
		}
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 38.4, 12
	in.options.HSL = nil
	in.options.Preprocess = defaultPreprocessOptions()
	r := lineResult(t, in)
	if len(r.Paths) != 1 || polylineLength(r.Paths[0]) < 33 {
		t.Fatalf("scanned bar fragmented into %d strokes", len(r.Paths))
	}
}

func TestLineArtThinReducedCurves(t *testing.T) {
	img := image.NewNRGBA(image.Rect(7, 11, 6407, 331))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for x := 80; x < 6320; x++ {
		y := 75 + min(x%400, 400-x%400)/3
		img.SetNRGBA(x, y, color.NRGBA{255, 190, 190, 255})
	}
	in := lineTestInput(img)
	in.options.Preprocess = defaultPreprocessOptions()
	for turn := range 4 {
		in.options.Preprocess.RotateSteps = turn
		in.options.WidthMM, in.options.HeightMM = 24, 1.2
		if turn%2 == 1 {
			in.options.WidthMM, in.options.HeightMM = 1.2, 24
		}
		r := lineResult(t, in)
		if len(r.Paths) != 1 || r.lineInks[0].rule != 1 || polylineLength(r.Paths[0]) < 23 {
			t.Fatalf("turn %d: reduced hairline split into %d strokes, %d unmatched", turn, len(r.Paths), r.unmatched)
		}
	}
}

func TestLineArtRepairTopology(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 160, 100))
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 16, 10
	red := color.NRGBA{R: 255, A: 255}
	for x := 10; x < 150; x++ {
		if x != 80 {
			img.SetNRGBA(x, 10, red)
			img.SetNRGBA(x, 12, red)
			img.SetNRGBA(x, 26, red)
			for y := 79; y < 83; y++ {
				img.SetNRGBA(x, y, red)
			}
		}
		img.SetNRGBA(x, 65, red)
	}
	for y := 26; y <= 65; y++ {
		img.SetNRGBA(10, y, red)
		img.SetNRGBA(149, y, red)
	}
	r := lineResult(t, in)
	closed, open := 0, 0
	for _, p := range r.Paths {
		if samePoint(p[0], p[len(p)-1]) {
			closed++
			continue
		}
		if p[0].y != p[len(p)-1].y || polylineLength(p) < 13 {
			t.Fatal("short fragment or parallel bridge", p)
		}
		open++
	}
	if closed != 1 || open != 3 {
		t.Fatal("open seam, broken bar or joined parallel strokes", closed, open)
	}
	// The scan starts at the top of both arms, so a tail-only join misses this.
	clear(img.Pix)
	for x := 10; x < 150; x++ {
		if x != 80 {
			img.SetNRGBA(x, 20+max(80-x, x-80)/5, red)
		}
	}
	if r := lineResult(t, in); len(r.Paths) != 1 || polylineLength(r.Paths[0]) < 13.8 {
		t.Fatal("facing starts not joined", len(r.Paths))
	}
}

func TestLineArtIsolatedDots(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(119, 99, color.NRGBA{B: 255, A: 255})
	in := lineTestInput(img)
	if got := lineResult(t, in); len(got.Paths) != 0 {
		t.Fatal("dots bypassed length filter")
	}
	in.options.MinStrokeMM = 0
	got := lineResult(t, in)
	if len(got.Paths) != 2 {
		t.Fatal("missing isolated accents", got.lineInks)
	}
	for i, path := range got.Paths {
		if got.lineInks[i].rule != i+1 || polylineLength(path) <= 0 {
			t.Fatal("wrong dot", i, path)
		}
		for _, p := range path {
			if int(p.x) != 119*i || int(100-p.y) != 99*i {
				t.Fatal("dot left its pixel", i, p)
			}
		}
	}
}

func TestLineArtConnectedDetails(t *testing.T) {
	// Each tooth is shorter than the cutoff. Only the detached one is
	// noise. The second pen is light enough to clip to white after exposure.
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	red, blue := color.NRGBA{R: 255, A: 255}, color.NRGBA{R: 180, G: 180, B: 255, A: 255}
	for x := 10; x < 110; x++ {
		img.SetNRGBA(x, 30, red)
		img.SetNRGBA(x, 60, blue)
	}
	for _, x := range []int{20, 44, 68, 92} {
		for y := 24; y < 30; y++ {
			img.SetNRGBA(x, y, red)
		}
	}
	for y := 24; y < 30; y++ {
		img.SetNRGBA(115, y, red)
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM, in.options.MinStrokeMM = 12, 10, 1
	in.options.Preprocess = preprocessOptions{Brightness: 35, Contrast: 1.5}
	for turn := range 4 {
		in.options.Preprocess.RotateSteps = turn
		r := lineResult(t, in)
		var teeth, longRed, longBlue int
		for i, line := range r.Paths {
			a, b := line[0], line[len(line)-1]
			if polylineLength(line) > 9.8 {
				if r.lineInks[i].rule == 1 {
					longRed++
				} else if r.lineInks[i].rule == 2 {
					longBlue++
				}
				continue
			}
			u, v := rotateInkPoint(a.x/in.options.WidthMM, 1-a.y/in.options.HeightMM, -turn)
			x, y := rotateInkPoint(b.x/in.options.WidthMM, 1-b.y/in.options.HeightMM, -turn)
			if r.lineInks[i].rule != 1 || math.Abs(x-u) > 1e-8 || x*120 > 100 || math.Abs(min(v, y)*100-24.5) > 1e-8 || math.Abs(max(v, y)*100-30.5) > 1e-8 {
				t.Fatal("detached noise or broken junction", turn, line)
			}
			teeth++
		}
		if teeth != 4 || longRed != 1 || longBlue != 1 {
			t.Fatal("missing branches or pale line", turn, r.lineInks)
		}
		in.options.WidthMM, in.options.HeightMM = in.options.HeightMM, in.options.WidthMM
	}
}

func TestLineArtSmallPrintArcFidelity(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	// Narrow staircase with a second pen just inside it. Loose arc fitting
	// must not scallop the corners into the other ink.
	for y := range 100 {
		for x := range 120 {
			for i, c := range []color.NRGBA{{R: 255, A: 255}, {B: 255, A: 255}} {
				u, v := x-5*i, y+5*i
				for k := range 4 {
					l, h := 10+22*k, 12+20*k
					if u >= l && u <= l+22 && v >= h && v < h+2 || u >= l+21 && u <= l+22 && v >= h && v <= h+21 {
						img.SetNRGBA(x, y, c)
					}
				}
			}
		}
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 6, 5
	r := lineResult(t, in)
	cfg := defaultPlotConfig()
	cfg.inks = lineTestMapping(t)
	// These centerlines are only .25 mm apart. Use nibs that fit the
	// staircase so this exercises arc fidelity, not overlap removal.
	cfg.PenWidth = .1
	red := cfg.inks.profiles["#FF0000"]
	red.Widths = [4]float64{.15, .12, .1}
	cfg.inks.profiles["#FF0000"] = red
	cfg.ArcTolerance = .3
	cfg.Pressure = pressureProfile{pressureTones: evenTones(3), ExtraZ: [3]float64{.3, .4}}
	r.parts[0].frame.x, r.parts[0].frame.y = 20, 20
	v, err := prepareComponents(t.Context(), r.parts, cfg, false, plotPreview{})
	if err != nil {
		t.Fatal(err)
	}
	job, err := newPlotJob(v, false)
	if err != nil {
		t.Fatal(err)
	}
	batches, err := job.colorBatches()
	if err != nil || len(batches) != 2 {
		t.Fatal("missing pen", err)
	}
	for _, b := range batches {
		if len(b.Paths) != 1 || polylineLength(b.Paths[0]) < 7.5 {
			t.Fatal("broken staircase", b.pen().Hex, len(b.Paths))
		}
		for _, arc := range b.ArcPaths[0] {
			start := math.Atan2(arc.startPoint.y-arc.center.y, arc.startPoint.x-arc.center.x)
			for k := range 41 {
				angle := start + arc.sweep*float64(k)/40
				q := point{arc.center.x + arc.radius*math.Cos(angle), arc.center.y + arc.radius*math.Sin(angle)}
				best := math.Inf(1)
				for i := arc.start; i < arc.end; i++ {
					best = min(best, segmentDistanceSquared(q, b.Paths[0][i], b.Paths[0][i+1]))
				}
				if math.Sqrt(best) > .025 {
					t.Fatalf("%s: arc drift %.2f pixels", b.pen().Hex, math.Sqrt(best)/.05)
				}
			}
		}
	}
}

func TestLineArtCrossingInks(t *testing.T) {
	red, blue := color.NRGBA{R: 255, A: 255}, color.NRGBA{B: 255, A: 255}
	for _, diagonal := range []bool{false, true} {
		for _, width := range []int{1, 3, 7} {
			for _, top := range []color.NRGBA{red, blue} {
				img := image.NewNRGBA(image.Rect(0, 0, 101, 101))
				redOnly, blueOnly := image.NewNRGBA(img.Bounds()), image.NewNRGBA(img.Bounds())
				for y := 5; y < 96; y++ {
					for x := 5; x < 96; x++ {
						dy := y - 50
						if diagonal {
							dy = y - x
						}
						a, b := dy >= -width/2 && dy <= width/2, x >= 50-width/2 && x <= 50+width/2
						switch {
						case a && b:
							img.SetNRGBA(x, y, top)
						case a:
							img.SetNRGBA(x, y, red)
						case b:
							img.SetNRGBA(x, y, blue)
						}
						switch img.NRGBAAt(x, y) {
						case red:
							redOnly.SetNRGBA(x, y, red)
						case blue:
							blueOnly.SetNRGBA(x, y, blue)
						}
					}
				}
				in := lineTestInput(img)
				in.options.WidthMM, in.options.HeightMM = 20.2, 20.2
				r := lineResult(t, in)
				if r.unmatched != 0 {
					t.Fatal("covered pixels reported as unmatched", r.unmatched)
				}
				checkLinePlane(t, in, r, 1, redOnly)
				checkLinePlane(t, in, r, 2, blueOnly)
				in.options.HSL.ranges = in.options.HSL.ranges[:1]
				one := lineResult(t, in)
				checkLinePlane(t, in, one, 1, redOnly)
				var blueCount int
				for _, ink := range r.lineInks {
					if ink.rule == 2 {
						blueCount++
					}
				}
				if blueCount == 0 || one.unmatched != blueCount || len(one.Paths)+one.unmatched != len(r.Paths) {
					t.Fatal("unassigned layer leaked or missing", width, diagonal, top, one.lineInks, one.unmatched)
				}
			}
		}
	}
}

func TestLineArtIndependentPenMasks(t *testing.T) {
	// Two touching lines become a single two-pixel bar if thinning runs
	// before separation. Even the strongest source sample must not win
	// the entire cell when the two rows pool to the same output row.
	for _, w := range []int{120, 6400} {
		img := image.NewNRGBA(image.Rect(7, 11, 7+w, 91))
		for x := 17; x < 7+w-10; x++ {
			img.SetNRGBA(x, 51, color.NRGBA{R: 255, A: 255})
			img.SetNRGBA(x, 52, color.NRGBA{B: 255, A: 255})
		}
		in := lineTestInput(img)
		in.options.WidthMM, in.options.HeightMM = 24, 24*80/float64(w)
		for turn := range 4 {
			in.options.Preprocess.RotateSteps = turn
			got := lineResult(t, in)
			if len(got.Paths) != 2 || got.lineInks[0].rule == got.lineInks[1].rule || got.unmatched != 0 {
				t.Fatal("touching pens merged", w, turn, got.lineInks)
			}
			for i, path := range got.Paths {
				if polylineLength(path) < 19.7 {
					t.Fatal("shortened line", w, turn, got.lineInks[i], path)
				}
				if w == 120 {
					for _, q := range path {
						_, v := rotateInkPoint(q.x/in.options.WidthMM, 1-q.y/in.options.HeightMM, -turn)
						if int(v*80) != 39+got.lineInks[i].rule {
							t.Fatal("line changed row", turn, q, got.lineInks[i])
						}
					}
				}
			}
			in.options.WidthMM, in.options.HeightMM = in.options.HeightMM, in.options.WidthMM
		}
	}
}

func TestLineArtObliqueOcclusionAndColorChange(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	red, blue := color.NRGBA{R: 255, A: 255}, color.NRGBA{B: 255, A: 255}
	for x := 10; x < 110; x++ {
		img.SetNRGBA(x, 5+x/2, red)
		for y := 75; y < 80; y++ {
			c := red
			if x >= 50 && x < 60 {
				c = blue
			}
			img.SetNRGBA(x, y, c)
		}
	}
	for x := 56; x < 61; x++ {
		for y := 7; y < 66; y++ {
			img.SetNRGBA(x, y, blue)
		}
	}
	r := lineResult(t, lineTestInput(img))
	var diagonal, vertical, shortRed, shortBlue int
	for i, p := range r.Paths {
		start, end := p[0], p[len(p)-1]
		if r.lineInks[i].rule == 1 {
			if start.y > 30 && end.y > 30 && polylineLength(p) > 45 && (max(start.x, end.x) < 56 || min(start.x, end.x) > 61) {
				diagonal++
			}
			if start.y < 30 && end.y < 30 && polylineLength(p) < 51 {
				shortRed++
			}
		} else if start.x == end.x && polylineLength(p) > 50 {
			vertical++
		} else if start.y < 30 && end.y < 30 && start.x > 50 && end.x < 60 {
			shortBlue++
		}
	}
	if len(r.Paths) != 6 || diagonal != 2 || vertical != 1 || shortRed != 2 || shortBlue != 1 {
		t.Fatal("excluded stripe filled in or cap extended", r.lineInks, r.Paths)
	}
}

func TestLineArtSamePenRanges(t *testing.T) {
	m := lineTestMapping(t)
	if err := m.setRule(-1, hatchRule{hslRange{90, 150, 20, 100, 0, 100}, "#FF0000", 2}); err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	for x := 10; x < 110; x++ {
		c := color.NRGBA{R: 255, A: 255}
		if x >= 60 {
			c = color.NRGBA{G: 255, A: 255}
		}
		img.SetNRGBA(x, 30, c)
		// Same two ranges on adjacent rows form one physical bar.
		img.SetNRGBA(x, 60, color.NRGBA{R: 255, A: 255})
		img.SetNRGBA(x, 61, color.NRGBA{G: 255, A: 255})
	}
	in := lineTestInput(img)
	in.options.HSL = m.palette
	in.linePalette = m.linePalette(nil)
	r := lineResult(t, in)
	if len(r.Paths) != 3 || r.unmatched != 0 || r.lineInks[0].rule != 1 || r.lineInks[1].rule != 3 || r.Paths[0][len(r.Paths[0])-1] != (point{60, 69.5}) || r.Paths[1][0] != (point{60, 69.5}) || polylineLength(r.Paths[2]) < 95 {
		t.Fatal("pen split into separate masks or lost rule boundary", r.lineInks, r.Paths)
	}
	changed := *m
	rule := m.rules[2]
	rule.levels = 4
	if err := changed.setRule(2, rule); err != nil {
		t.Fatal(err)
	}
	if changed.linePalette(in.linePalette) != in.linePalette {
		t.Fatal("levels changed pen geometry")
	}
	rule.hex = "#0000FF"
	rule.levels = 1
	if err := changed.setRule(2, rule); err != nil {
		t.Fatal(err)
	}
	in.linePalette = changed.linePalette(in.linePalette)
	if got := lineResult(t, in); len(got.Paths) != 4 {
		t.Fatal("new pen did not separate adjacent rows", got.lineInks)
	}
}

func TestLineArtSamePenLoop(t *testing.T) {
	m := lineTestMapping(t)
	if err := m.setRule(-1, hatchRule{hslRange{90, 150, 20, 100, 0, 100}, "#FF0000", 2}); err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	for y := 10; y <= 90; y++ {
		for x := 10; x <= 110; x++ {
			if x != 10 && x != 110 && y != 10 && y != 90 {
				continue
			}
			c := color.NRGBA{R: 255, A: 255}
			if x >= 60 {
				c = color.NRGBA{G: 255, A: 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	in := lineTestInput(img)
	in.options.HSL, in.linePalette = m.palette, m.linePalette(nil)
	r := lineResult(t, in)
	if len(r.Paths) != 2 || r.lineInks[0].rule == r.lineInks[1].rule {
		t.Fatal("loop split at arbitrary start", r.lineInks)
	}
	p, q := r.Paths[0], r.Paths[1]
	if !samePoint(p[0], q[len(q)-1]) || !samePoint(q[0], p[len(p)-1]) || p[0].x != 60 || q[0].x != 60 || min(polylineLength(p), polylineLength(q)) < 175 {
		t.Fatal("lost loop seam", p, q)
	}
}

func TestLineArtRepeatedCrossings(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 800, 240))
	red, blue := color.NRGBA{R: 255, A: 255}, color.NRGBA{B: 255, A: 255}
	for x := 20; x < 780; x++ {
		img.SetNRGBA(x, 100, red)
		// One paper pixel separates the lower line from its neighbor.
		img.SetNRGBA(x, 204, red)
		img.SetNRGBA(x, 206, blue)
	}
	for x := 60; x < 780; x += 40 {
		for y := 20; y < 180; y++ {
			img.SetNRGBA(x, y, blue)
		}
	}
	in := lineTestInput(img)
	in.options.WidthMM, in.options.HeightMM = 40, 12
	for _, style := range []string{"居中单线", "自适应多线"} {
		in.options.StrokeStyle = style
		for turn := range 4 {
			in.options.Preprocess.RotateSteps = turn
			r := lineResult(t, in)
			var long [3]int
			for i, p := range r.Paths {
				if polylineLength(p) > 37 {
					long[r.lineInks[i].rule]++
				}
			}
			if len(r.Paths) != 21 || long != [3]int{0, 2, 1} || r.unmatched != 0 {
				t.Fatalf("%s turn %d: crossing or near miss changed direction: %v, long=%v", style, turn, r.lineInks, long)
			}
			in.options.WidthMM, in.options.HeightMM = in.options.HeightMM, in.options.WidthMM
		}
	}
}

func TestLineArtTInks(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	for x := 10; x < 110; x++ {
		img.SetNRGBA(x, 50, color.NRGBA{R: 255, A: 255})
	}
	for y := 10; y < 50; y++ {
		img.SetNRGBA(60, y, color.NRGBA{B: 255, A: 255})
	}
	for _, tip := range []color.NRGBA{{R: 255, A: 255}, {B: 255, A: 255}} {
		img.SetNRGBA(60, 50, tip)
		r := lineResult(t, lineTestInput(img))
		var lengths [3][]float64
		for i, p := range r.Paths {
			id := r.lineInks[i].rule
			lengths[id] = append(lengths[id], polylineLength(p))
		}
		wantRed, wantBlue := []float64{99}, []float64{39}
		if tip.B != 0 {
			wantRed, wantBlue = []float64{49, 48}, []float64{40}
		}
		if !slices.Equal(lengths[1], wantRed) || !slices.Equal(lengths[2], wantBlue) {
			t.Fatal("T tip must belong only to its visible pen", tip, lengths)
		}
	}
}

func TestLineArtClosedAndCrossing(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	for y := 10; y < 90; y++ {
		for x := 10; x < 110; x++ {
			if x < 20 || x >= 100 || y < 20 || y >= 80 {
				c := color.NRGBA{255, 0, 0, 255}
				if x > 70 {
					c = color.NRGBA{0, 0, 255, 255}
				}
				img.SetNRGBA(x, y, c)
			}
		}
	}
	in := lineTestInput(img)
	if r := lineResult(t, in); len(r.Paths) != 2 || r.lineInks[0].rule == r.lineInks[1].rule {
		t.Fatal("closed seam split", r.lineInks)
	}
	in.options.HSL = nil
	if r := lineResult(t, in); len(r.Paths) != 1 || !samePoint(r.Paths[0][0], r.Paths[0][len(r.Paths[0])-1]) {
		t.Fatal("loop not closed")
	}
	clear(img.Pix)
	for i := 10; i < 90; i++ {
		img.SetNRGBA(i, 50, color.NRGBA{A: 255})
		img.SetNRGBA(50, i, color.NRGBA{A: 255})
	}
	if r := lineResult(t, in); len(r.Paths) != 2 || polylineLength(r.Paths[0]) != 79 || polylineLength(r.Paths[1]) != 79 {
		t.Fatal("crossing changed direction", r.lineInks)
	}
}

func lineSVG(t *testing.T, text string) image.Image {
	t.Helper()
	art, err := decodeSVG(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return newSVGPreviewImage(art)
}

func TestLineArtSVG(t *testing.T) {
	src := lineSVG(t, `<svg viewBox="0 0 120 100"><g transform="translate(5 10)" stroke="red">
	<path d="M1 2H20 M5 4H30"/><path stroke="none" fill="red" d="M0 0H10V10Z"/>
	<path display="none" d="M0 0H80"/><path stroke-width="0" d="M3 5H20"/>
	<path opacity="0" d="M0 1H20"/><path stroke="white" d="M0 2H20"/>
	<path stroke="red" style="stroke:green;stroke:#00F" d="M1 8Q20 24 40 8"/>
	<g stroke="currentColor" opacity=".5"><path color="rgb(100%,0%,0%)" d="M1 10H30"/></g>
	<path stroke="#f00a" d="M1 12h.1"/><path stroke="rgba(0,0,255,100%)" d="M1 16H30"/>
	</g></svg>`)
	in := lineTestInput(src)
	r := lineResult(t, in)
	if len(r.Paths) != 5 || r.Paths[0][0] != (point{6, 88}) || len(r.Paths[2]) < 3 || !slices.Equal(r.lineInks, []lineInk{{1, 1}, {1, 1}, {2, 0}, {1, 2}, {2, 0}}) || !slices.Equal(r.parts[0].trace.vectorSpans[0].sources, []int{0, 1, 6, 7, 9}) {
		t.Fatal("stroke filtering, inheritance or indices", r.lineInks, r.parts[0].trace.vectorSpans)
	}
	in.image = lineSVG(t, `<svg viewBox="0 0 10 10"><rect width="5" height="5" fill="blue"/></svg>`)
	if r := lineResult(t, in); len(r.Paths) != 0 || r.unmatched != 0 {
		t.Fatal("fill became stroke")
	}
	for _, style := range []string{`<style>path { stroke:red }</style>`, `<?xml-stylesheet href="x.css"?>`, `<path stroke="url(#grad)" d="M0 0H8"/>`, `<path stroke="invalid" d="M0 0H8"/>`, `<path stroke="blue" opacity="bad" d="M0 0H8"/>`} {
		in.image = lineSVG(t, `<svg viewBox="0 0 10 10">`+style+`<path d="M0 0H5"/></svg>`)
		cache := in.components()
		if err := cache.resolve(t.Context(), new(scaleCache)); err == nil || err.Error() != "SVG 描边无法解析，请将样式表或渐变转换为内联纯色描边" || cache[0].result != nil {
			t.Fatal("unsafe partial stroke output", style, err)
		}
		regular := in
		regular.lineArt = false
		if len(lineResult(t, regular).Paths) == 0 {
			t.Fatal("ordinary geometry lost")
		}
	}
}

func lineTestMapping(t *testing.T) *inkMapping {
	t.Helper()
	m := &inkMapping{colors: initialColors, profiles: map[string]penProfile{
		"#000000": {Depths: depthSelection{Count: 1}},
		"#FF0000": {Depths: depthSelection{Count: 3, Ticks: [4]int{40, 30, 10}}, Widths: [4]float64{.8, .5, .2}},
		"#0000FF": {Depths: depthSelection{Count: 1, Ticks: [4]int{10}}},
	}, contourHex: "#000000", contourLevel: 1}
	for i, b := range lineTestInput(nil).options.HSL.ranges {
		if err := m.setRule(-1, hatchRule{b, initialColors[i+1].Hex, []uint8{5, 1}[i]}); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func TestLineArtMappingAndOutput(t *testing.T) {
	d := newColorDevice(t)
	m := lineTestMapping(t)
	d.inks.Set(m)
	cfg := d.plotConfig()
	in := lineTestInput(lineTestImage())
	in.options.HSL = m.palette
	in.options.Pressure = cfg.Pressure.pressureTones
	cache := in.components()
	if err := cache.resolve(t.Context(), new(scaleCache)); err != nil {
		t.Fatal(err)
	}
	parts := cache.publish(nil).parts
	parts[0].frame.x, parts[0].frame.y = 45, 50
	prepare := func(old plotPreview) plotPreview {
		t.Helper()
		v, err := prepareComponents(t.Context(), parts, cfg, false, old)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := prepare(plotPreview{})
	sub := v.componentPreview(0)
	if !slices.Equal(sub.PenIndices, []int{1, 1, 2, 1}) || len(sub.HatchPaths) != 0 || cfg.strokeWidth(1, sub.pressureBand(0), 1, 10) != 8 || cfg.strokeWidth(1, sub.pressureBand(1), 1, 10) != 2 || sub.pressureBand(2) != 0 {
		t.Fatal("wrong pens or widths", sub.PenIndices, sub.PathZ)
	}
	for _, tool := range []string{"指定单轮廓", "清除单轮廓", "查看分配"} {
		if !d.assignContour(v, parts, sub.Paths[1][0], 5, tool, "#000000") || d.inks.Peek() != m {
			t.Fatal("line art changed overrides")
		}
	}
	if d.inkInfo.Peek() != "线稿 · 范围 1 · 红 #FF0000 · 第 1 挡" {
		t.Fatal(d.inkInfo.Peek())
	}
	job, err := newPlotJob(v, true)
	if err != nil {
		t.Fatal(err)
	}
	batches, err := job.colorBatches()
	if err != nil || len(batches) != 2 || batches[0].pen().Hex != "#FF0000" || batches[1].pen().Hex != "#0000FF" || len(batches[0].Paths) != 3 || len(batches[1].Paths) != 1 {
		t.Fatal("batch assignment", err)
	}
	changed := *m
	rule := m.rules[0]
	rule.levels = 1
	if err := changed.setRule(0, rule); err != nil {
		t.Fatal(err)
	}
	in.options.HSL = changed.palette
	if next := in.components(); !next.reuse(cache) || next[0].result != cache[0].result {
		t.Fatal("level change retraced")
	}
	cfg.inks = &changed
	remapped := prepare(v)
	if remapped.componentPreview(0).pressureBand(0) != 2 {
		t.Fatal("single selected level ignored")
	}
	rule.hex = "#0000FF"
	other := changed
	if err := other.setRule(0, rule); err != nil {
		t.Fatal(err)
	}
	in.options.HSL = other.palette
	in.linePalette = other.linePalette(nil)
	if next := in.components(); next.reuse(cache) || next[0].drawing != nil {
		t.Fatal("merging both ranges onto blue reused separate masks")
	}
	cfg.inks = &other
	if p := prepare(remapped); p.componentPreview(0).penIndex(0) != 2 {
		t.Fatal("pen change ignored")
	}
	// Cold G-code comparison uses absolute fixture heights, not the
	// editor's unresolved multi-pen ordering keys.
	cfg = defaultPlotConfig()
	cfg.inks = m
	cfg.Pressure = pressureProfile{pressureTones: evenTones(3), ExtraZ: [3]float64{1.35, 1.45}}
	cfg.PenDownZ, cfg.PenUpZ = 1.3, 9
	base := prepare(plotPreview{})
	parts[0].frame.x += 7
	moved := prepare(base)
	checkColdGeometry(t, parts, moved)
	parts[0].frame.y = -55
	clipped := prepare(moved)
	if clipped.OutSegments == 0 || len(clipped.Paths) == 0 {
		t.Fatal("expected partial clipping")
	}
	checkColdGeometry(t, parts, clipped)
	bad := *parts[0].trace
	bad.lineInks = bad.lineInks[:2]
	parts[0].trace = &bad
	if _, err := prepareComponents(t.Context(), parts, cfg, false, plotPreview{}); !errors.Is(err, errPenAssignment) {
		t.Fatal("misaligned metadata accepted", err)
	}
	d.preview.Set(v)
	d.acceptFirst(t)
	d.uploadAndStart()
	d.drain(t)
	if len(d.uploads) != 1 || !strings.Contains(d.uploads[0], "G1 Z1.300 ") || !strings.Contains(d.uploads[0], "G1 Z1.450 ") {
		t.Fatal("red pressure missing", d.errorText.Peek(), d.uploads)
	}
	d.inks.Set(&other)
	d.finishSD()
	d.acceptChange(t)
	d.continuePenChange()
	d.drain(t)
	if len(d.uploads) != 2 || !strings.Contains(d.progress.Peek(), "#0000FF") || !strings.Contains(d.uploads[1], "G1 Z1.450 ") {
		t.Fatal("frozen blue batch changed", d.errorText.Peek(), d.progress.Peek())
	}
	d.finishSD()
}

func TestLineArtSinglePenAndAdaptiveIsolation(t *testing.T) {
	in := lineTestInput(lineTestImage())
	in.options.HSL = nil
	in.options.Adaptive = true
	solo := lineResult(t, in)
	in.scene = sceneFor([]artworkLayer{{id: 1, src: in.image, w: 120, h: 100, lineArt: true}, {id: 2, src: lineSVG(t, `<svg viewBox="0 0 10 10"><path stroke="#444" d="M1 2H9"/></svg>`), w: 10, h: 10, lineArt: true}})
	together := lineResult(t, in)
	if together.parts[0].trace.lineTones != solo.lineTones || together.parts[1].trace.lineTones.Used == solo.lineTones.Used || together.tones.Count != 0 {
		t.Fatal("adaptive anchors leaked")
	}
	cfg := defaultPlotConfig()
	cfg.inks = lineTestMapping(t).single()
	cfg.Pressure = pressureProfile{pressureTones: evenTones(3), ExtraZ: [3]float64{.3, .4}}
	cfg.PenDownZ = .1
	solo.parts[0].frame.x, solo.parts[0].frame.y = 50, 50
	v, err := prepareComponents(t.Context(), solo.parts, cfg, false, plotPreview{})
	if err != nil || len(v.PenIndices) != 0 || v.componentPreview(0).pressureBand(1) != 2 {
		t.Fatal("default pen lost bands", err, v.PathZ)
	}
}

func TestLineArtNativeControls(t *testing.T) {
	d := sheetWorkspace(t, nil)
	tt := d.tt
	d.finishImport(0, "红蓝长文件名彩色线稿测试.png", lineTestImage(), nil)
	d.imageScale.Set(180)
	d.imageX.Set(38)
	d.imageY.Set(50)
	d.denoise.Set(0)
	d.inks.Set(lineTestMapping(t))
	d.adaptivePressure.Set(false)
	d.hatch.Set(false)
	d.mode.Set(modeLabels()[0])
	d.showHatches.Set(false)
	d.showUnderlay.Set(false)
	d.showClasses.Set(false)
	d.penWidth.Set(1)
	for _, size := range [][2]float32{{1120, 720}, {1420, 900}} {
		tt.Resize(size[0], size[1])
		tt.SetScale(1.25)
		for _, dark := range []bool{false, true} {
			tt.SetDark(dark)
			tt.Scroll(ui.Point{X: 60, Y: 400}, 0, -2500)
			d.inkTool.Set("指定单轮廓")
			tt.Frame()
			clickHSLPanel(t, tt, "彩色线稿")
			d.settleSheet(t)
			if !d.onlyLineArt() || d.hatchingEnabled() || d.inkTool.Peek() != "移动图像" || !tt.HasText("线稿") || !tt.HasText("沿线中心画一笔，不描双边、不排线") {
				t.Fatal("line art controls", tt.Texts())
			}
			if _, ok := tt.AccessByRole(ui.RoleSlider, "轮廓阈值（灵敏度）"); !ok {
				t.Fatal("missing line art sensitivity")
			}
			for _, name := range []string{"普通图像", "彩色线稿", "设置分笔"} {
				node, ok := tt.AccessNamed(name)
				if !ok || node.Bounds.Empty() || node.Bounds.X < 0 || node.Bounds.X+node.Bounds.W > 356 || node.Bounds.Y < 0 || node.Bounds.Y+node.Bounds.H > size[1] {
					t.Fatalf("%s bounds %+v", name, node.Bounds)
				}
			}
			if n, ok := tt.AccessNamed("分类底图"); !ok || !n.Disabled {
				t.Fatal("classification enabled")
			}
			d.finalPreview.Set(true)
			tt.Frame()
			img := tt.Image()
			scale := float32(img.Bounds().Dx()) / size[0]
			box := d.activeLayer().box(d.previewBed(d.canvas.Bounds(), 256), d.plotConfig().placementOffset())
			for i, y := range []float32{10.5, 50.5} {
				xp, yp := int(box.Center().X*scale), int((box.Y+box.H*y/100)*scale)
				contrast := 0
				for dy := -3; dy <= 3; dy++ {
					p := img.RGBAAt(xp, yp+dy)
					v := int(p.R) - int(p.B)
					if i == 1 {
						v = -v
					}
					contrast = max(contrast, v)
				}
				if contrast < 45 {
					t.Fatal("missing actual ink", i, contrast, box, d.preview.Peek().PenIndices)
				}
			}
			d.finalPreview.Set(false)
			clickHSLPanel(t, tt, "普通图像")
			tt.Frame()
			if d.primaryLineArt() {
				t.Fatal("did not switch back")
			}
		}
	}
	d.finishImport(0, "描边.svg", lineSVG(t, `<svg viewBox="0 0 10 10"><path stroke="red" d="M1 1H9"/></svg>`), nil)
	tt.Frame()
	clickHSLPanel(t, tt, "彩色线稿")
	d.settleSheet(t)
	if !tt.HasText("矢量路径") || !tt.HasText("仅绘制纯色描边，忽略填充") || d.layers[0].lineArt {
		t.Fatal("SVG type or primary selection")
	}
	clickHSLPanel(t, tt, "设置分笔")
	tt.Advance(300 * time.Millisecond)
	if !d.openInks.Peek() || !tt.HasText("颜色范围 · 排线与线稿") || d.packets.Len() != 0 {
		t.Fatal("settings navigation changed output or moved device")
	}
}

func TestLineArtSVGPicker(t *testing.T) {
	d := sheetWorkspace(t, nil)
	tt := d.tt
	d.finishImport(0, "ink.svg", lineSVG(t, `<svg viewBox="0 0 100 80"><path stroke="red" d="M5 20H95"/><path stroke="blue" d="M5 60H95"/><path fill="green" d="M10 40H90"/></svg>`), nil)
	d.setLineArt(true)
	d.rotateSteps.Set(1)
	d.imageScale.Set(148)
	d.imageX.Set(69)
	d.imageY.Set(54)
	openHSLForm(t, d)
	d.zoomAtCenter(1.3)
	tt.Frame()
	e := d.hslEdit.Peek()
	src := d.hslSource.Peek()
	if src == nil || src.svg == nil || !tt.HasText("取色：主选线稿 · 范围全局生效") {
		t.Fatal("missing primary SVG source")
	}
	spot := func(u float32) ui.Point { return ui.Point{X: src.box.X + src.box.W*u, Y: src.box.Center().Y} }
	red, blue := spot(.75), spot(.25)
	if src.swatch(spot(.5)).valid || src.swatch(red).rgb != (tracePixel{255, 0, 0}) || src.swatch(blue).rgb != (tracePixel{0, 0, 255}) {
		t.Fatal("SVG rotation, zoom or fill sampling", src.box)
	}
	pixel := func(p ui.Point) color.RGBA {
		img := tt.Image()
		scale := float32(img.Bounds().Dx()) / 1120
		return img.RGBAAt(int(p.X*scale), int(p.Y*scale))
	}
	if c := pixel(red); int(c.R)-int(c.B) < 100 {
		t.Fatal("missing source red", c)
	}
	tt.ClickAt(red)
	if got, _ := e.readBounds(); got != (hslRange{0, 1, 99, 100, 50, 51}) {
		t.Fatal("SVG click", got)
	}
	if err := tt.Click("黑白蒙版"); err != nil {
		t.Fatal(err)
	}
	if pixel(blue).B > 5 || pixel(red).R < 200 || pixel(spot(.5)).R > 5 {
		t.Fatal("mask colors", pixel(blue), pixel(red))
	}
	tt.PressButton(spot(.1), 0, 1)
	tt.MoveTo(spot(.9))
	tt.ReleaseButton(spot(.9), 0)
	if got, _ := e.readBounds(); got != (hslRange{240, 1, 99, 100, 50, 51}) || e.picker.count.Peek() != 2 {
		t.Fatal("drag failed to intersect both strokes", got, e.picker.count.Peek())
	}
	if err := tt.Click("撤销取色"); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.readBounds(); got != (hslRange{0, 1, 99, 100, 50, 51}) {
		t.Fatal("drag undo", got)
	}
	if len(d.inks.Peek().rules) != 0 || d.packets.Len() != 0 {
		t.Fatal("draft affected drawing")
	}
	clickHSLPanel(t, tt, "保存范围")
	d.settleSheet(t)
	if len(d.preview.Peek().Paths) != 1 || !tt.HasText("线稿有 1 段未覆盖，不绘制") || d.packets.Len() != 0 {
		t.Fatal("partial coverage", d.lineArtNotice(), d.previewError.Peek())
	}
}

func TestLineArtPickerTolerance(t *testing.T) {
	art := svgArtworkFromImage(lineSVG(t, `<svg viewBox="0 0 100 100"><path stroke="red" d="M10 50H90"/><path stroke="blue" d="M10 50H40L70 50H90"/></svg>`))
	box := ui.Rect{W: 200, H: 100}
	src := hslSource{svg: art, box: box, visible: box}
	if got := src.swatch(ui.Point{X: 90, Y: 55}); !got.valid || got.rgb.b != 255 || src.swatch(ui.Point{X: 90, Y: 55.1}).valid {
		t.Fatal("5 px tolerance or topmost tie", got)
	}
	var hits []tracePixel
	src.along(point{.1, .54}, point{.9, .54}, func(c tracePixel) { hits = append(hits, c) })
	if !slices.Equal(hits, []tracePixel{{255, 0, 0}, {0, 0, 255}}) {
		t.Fatal("near-parallel drag must hit each path once", hits)
	}
}

func TestLineArtSourceScope(t *testing.T) {
	d := sheetWorkspace(t, nil)
	tt := d.tt
	regular := image.NewNRGBA(image.Rect(0, 0, 80, 80))
	draw.Draw(regular, regular.Bounds(), image.NewUniform(color.NRGBA{0, 0, 255, 255}), image.Point{}, draw.Src)
	top := image.NewNRGBA(regular.Bounds())
	draw.Draw(top, image.Rect(0, 0, 40, 80), image.White, image.Point{}, draw.Src)
	draw.Draw(top, image.Rect(28, 0, 40, 80), image.NewUniform(color.NRGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	draw.Draw(top, image.Rect(70, 0, 80, 80), image.Black, image.Point{}, draw.Src)
	for _, img := range []image.Image{regular, top} {
		d.finishImport(0, "same.png", img, nil)
		d.imageScale.Set(140)
		d.imageX.Set(58)
		d.imageY.Set(58)
		d.denoise.Set(0)
	}
	d.setLineArt(true)
	openHSLForm(t, d)
	e := d.hslEdit.Peek()
	src := d.hslSource.Peek()
	if src.pixel(.1, .5).valid || src.pixel(.6, .5).valid || src.pixel(.4, .5).rgb.r != 255 {
		t.Fatal("white or transparent background sampled")
	}
	var samples hslSamples
	src.along(point{.1, .5}, point{.7, .5}, samples.add)
	if samples.bounds() != (hslRange{0, 1, 99, 100, 50, 51}) {
		t.Fatal("drag leaked background", samples.bounds())
	}
	d.invert.Set(true)
	tt.Frame()
	src = d.hslSource.Peek()
	if src.pixel(.95, .5).valid || src.pixel(.6, .5).valid || !src.pixel(.1, .5).valid || src.pixel(.4, .5).rgb != (tracePixel{255, 0, 0}) {
		t.Fatal("inverted source")
	}
	d.invert.Set(false)
	tt.Frame()
	src = d.hslSource.Peek()
	q := ui.Point{X: src.box.X + .4*src.box.W, Y: src.box.Center().Y}
	tt.PressButton(q, 0, 1)
	d.selectLayer(0)
	tt.Frame()
	tt.ReleaseButton(q, 0)
	if e.picker.down || e.picker.hover.Peek().valid || e.picker.count.Peek() != 0 || d.hslSource.Peek().pixel(.4, .5).rgb.b != 255 {
		t.Fatal("primary switch retained drag or line covered normal source")
	}
	d.selectLayer(1)
	d.toggleHidden(1)
	tt.Frame()
	if d.hslSource.Peek() != nil {
		t.Fatal("hidden line sampled lower layers")
	}
	d.toggleHidden(1)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if d.selectingHSL() || len(d.inks.Peek().rules) != 0 || d.packets.Len() != 0 {
		t.Fatal("cancel committed draft")
	}
	setTestPens(d.appState, "#000000")
	d.preprocessPinned.Set(true)
	d.settleSheet(t)
	pixel := func() color.RGBA {
		b := d.activeLayer().box(d.previewBed(d.canvas.Bounds(), 256), d.plotConfig().placementOffset())
		return tt.Image().RGBAAt(int(b.X+.4*b.W), int(b.Center().Y))
	}
	for _, i := range []int{1, 0} {
		d.selectLayer(i)
		tt.Frame()
		want := func() bool { c := pixel(); return i == 1 && c.R > 240 && c.B < 10 || i == 0 && c.B > 240 && c.R < 10 }
		if !want() {
			t.Fatal("pinned preview wrong scope", i, pixel())
		}
		d.preprocessHeld.Set(true)
		d.brightness.Set(-2)
		waitPreviewFrame(t, tt, func() bool { return d.underlayBitmap.Peek() != nil })
		if !want() {
			t.Fatal("live preview wrong scope", i, pixel())
		}
		d.preprocessHeld.Set(false)
		d.settleSheet(t)
	}
}

func TestLineArtEmptyPreview(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.confirmHome()
	d.surfaceReady.Set(true)
	d.finishImport(0, "red.svg", lineSVG(t, `<svg viewBox="0 0 100 100"><path stroke="red" d="M10 50H90"/></svg>`), nil)
	d.setLineArt(true)
	setTestPens(d.appState)
	d.finalPreview.Set(true)
	empty := func(msg string) {
		t.Helper()
		waitPreviewFrame(t, d.tt, func() bool { return !d.previewBusy.Peek() })
		step := d.workStep()
		if d.previewError.Peek() != msg || step.hint != msg || step.action != "分配画笔" || len(d.preview.Peek().Paths) != 0 || d.drawingUnavailableReason() == "" {
			t.Fatal("empty state", d.previewError.Peek(), step)
		}
		if _, err := d.currentJob(); err == nil {
			t.Fatal("empty drawing produced a job")
		}
	}
	empty(noLineRules)
	setHatchRules(t, d.appState, hatchRule{hslRange{210, 250, 20, 100, 0, 100}, "#0000FF", 1})
	empty("线稿颜色未覆盖，请检查全局 HSL 范围")
	redVisible := func() bool {
		img := d.tt.Image()
		b := d.activeLayer().box(d.previewBed(d.canvas.Bounds(), 256), d.plotConfig().placementOffset())
		scale := float32(img.Bounds().Dx()) / 1120
		for dy := -3; dy <= 3; dy++ {
			// The homed printer crosshair covers the center of this stroke.
			c := img.RGBAAt(int((b.X+b.W/4)*scale), int(b.Center().Y*scale)+dy)
			if int(c.R)-int(c.G) > 80 {
				return true
			}
		}
		return false
	}
	if redVisible() {
		t.Fatal("final view shows unmatched original")
	}
	d.finalPreview.Set(false)
	d.tt.Frame()
	if !redVisible() {
		t.Fatal("editing fallback missing SVG color")
	}
	setTestPens(d.appState, "#000000")
	d.showContours.Set(false)
	d.finalPreview.Set(true)
	d.settleSheet(t)
	if redVisible() {
		t.Fatal("hidden stroke replaced by source")
	}
	d.publishImport(0, "fill.svg", lineSVG(t, `<svg viewBox="0 0 10 10"><rect width="9" height="9" fill="red"/></svg>`), nil, nil, true)
	d.setLineArt(true)
	empty(noSVGStrokes)
	d.publishImport(0, "blank.png", image.NewNRGBA(image.Rect(0, 0, 20, 20)), nil, nil, true)
	d.setLineArt(true)
	empty("未找到可绘制的线条，请检查原图、前处理和最小落笔长度")
	if d.packets.Len() != 0 {
		t.Fatal("preview sent device motion")
	}
}

func TestLineArtMixedScene(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.inks.Set(lineTestMapping(t))
	img := colorArtwork()
	add := func(src image.Image, line bool) {
		a.finishImport(0, "layer", src, nil)
		a.imageX.Set(40)
		a.imageY.Set(80)
		a.imageScale.Set(150)
		a.setLineArt(line)
		settle()
	}
	add(img, false)
	regular := a.traces[0].result
	if len(regular.Paths) == regular.ContourCount {
		t.Fatal("expected regular hatching")
	}
	add(img, true)
	add(lineSVG(t, `<svg viewBox="0 0 120 40"><path stroke="blue" d="M10 20H110"/></svg>`), true)
	if len(a.traces) != 3 || a.traces[0].result != regular || len(a.traces[2].result.Paths) != 1 {
		t.Fatal("overlap changed normal hatching")
	}
	if !a.setBorder(imageBorder{enabled: true, linked: true, left: 2}) {
		t.Fatal("line art border")
	}
	a.addRectangle()
	a.rectWidth.Set(25)
	a.rectHeight.Set(20)
	a.imageX.Set(50)
	a.imageY.Set(90)
	settle()
	a.finalPreview.Set(true)
	settle()
	if len(a.outputParts) != 3 || !a.outputParts[1].scene.isLineArt() || !a.outputParts[2].scene.isLineArt() || len(a.outputParts[0].scene.layers) != 3 {
		t.Fatal("final shapes merged line art", len(a.outputParts))
	}
	a.finalPreview.Set(false)
	a.deleteLayer()
	a.toggleHidden(2)
	settle()
	if len(a.traces) != 2 || a.traces[0].result != regular {
		t.Fatal("hidden SVG or border still present")
	}
	a.selectLayer(1)
	a.imageX.Set(49)
	settle()
	if a.traces[0].result != regular {
		t.Fatal("moving line retraced lower layer")
	}
	a.setLineArt(false)
	settle()
	if len(a.traces) != 1 || a.hasLineArt() {
		t.Fatal("ordinary layers not reunited")
	}
	a.setLineArt(true)
	settle()
	a.showUnderlay.Set(true)
	a.showContours.Set(true)
	a.showHatches.Set(true)
	bed := a.previewBed(a.canvas.Bounds(), 256)
	p := a.activeLayer().box(bed, a.plotConfig().placementOffset()).Center()
	tt.PressButton(p, 0, 1)
	tt.MoveTo(ui.Point{X: p.X + 8, Y: p.Y})
	tt.Frame()
	if a.imageDrag.mode != imageDragMove {
		t.Fatal("line cannot move")
	}
	tt.CancelPress()
}

func TestLineArtComponents(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, 10, 10))
	l := artworkLayer{src: src, w: 10, h: 10, x: 9, lineArt: true}
	in := traceInput{scene: sceneFor([]artworkLayer{{src: src, w: 10, h: 10}, l, {src: src, w: 10, h: 10, x: 18}}), options: traceOptions{WidthMM: 10, HeightMM: 10, HSL: emptyHSL, Mode: modeAnimeSkeleton, ContourPasses: 3, ProtectText: true, Adaptive: true}, vectorTolerance: .1}
	cache := in.components()
	if len(cache) != 3 || cache[0].opt.HSL != nil || cache[1].opt.HSL != emptyHSL || cache[1].opt.ContourPasses != 1 || cache[1].opt.ProtectText || !cache[1].opt.Adaptive || cache[1].tolerance != 0 {
		t.Fatal("line layer bridges groups or inherits ordinary trace options")
	}
	in.image, in.scene, in.lineArt = src, nil, true
	if !cache[1].matches(in.components()[0]) {
		t.Fatal("single-layer fast path differs")
	}
	regular := in
	regular.lineArt = false
	if sameColorLayout(in, regular) || sameLocalScene(cache[1].scene, regular.components()[0].scene) {
		t.Fatal("type change reused old trace")
	}
}

func TestLineArtLayerState(t *testing.T) {
	a := layerEditor(t)
	a.selectLayer(0)
	a.toggleLayer(1)
	want := a.activeLayer()
	want.lineArt = true
	a.outputReady = true
	a.clipApproved.Set(true)
	a.setLineArt(true)
	if a.activeLayer() != want || a.layers[0].lineArt || a.outputReady || a.clipApproved.Peek() || want.borderLayer().lineArt {
		t.Fatal("type changed other selection, layout, border or kept stale output")
	}
	a.toggleHidden(1)
	a.reorderLayers(1, 0)
	a.selectLayer(0)
	a.selectLayer(2)
	a.toggleHidden(2)
	a.scanning.Set(true)
	a.setLineArt(false)
	a.scanning.Set(false)
	if a.activeLayer() != want {
		t.Fatal("lost type during edit or scan")
	}
	a.addRectangle()
	a.setLineArt(true)
	if a.activeLayer().lineArt {
		t.Fatal("rectangle became line art")
	}
	a.finishImport(0, "copy", want.src, nil)
	if a.activeLayer().lineArt || !a.layers[2].lineArt {
		t.Fatal("type leaked between imports")
	}
	a.publishImport(0, "replacement", want.src, nil, nil, true)
	if len(a.layers) != 1 || a.activeLayer().lineArt {
		t.Fatal("replacement kept type")
	}
	a.deleteLayer()
	a.setLineArt(true)
}
