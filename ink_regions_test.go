package main

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"math"
	"slices"
	"testing"
)

func TestInkTraceIslands(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 40))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	red := image.NewUniform(color.NRGBA{R: 255, A: 255})
	green := image.NewUniform(color.NRGBA{G: 130, A: 255}) // Same luma as red.
	draw.Draw(img, image.Rect(5, 5, 35, 35), red, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(50, 5, 80, 35), red, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(80, 5, 110, 35), green, image.Point{}, draw.Src)
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 60, 20, 0
	opt.Preprocess = preprocessOptions{Brightness: 5}
	run := func() traceResult {
		in := traceInput{image: img, options: opt, layerID: 8}
		cache := in.components()
		if err := cache.resolve(t.Context(), new(scaleCache)); err != nil {
			t.Fatal(err)
		}
		return cache.publish(nil)
	}
	if r := run(); r.inks != nil || r.parts[0].trace.inks != nil {
		t.Fatal("single-color trace retained assignment grid")
	}
	opt.MultiColor = true
	for _, adaptive := range []bool{false, true} {
		if adaptive {
			opt.Adaptive = true
			opt.Pressure = pressureTones{Count: 2, Gray: [4]int{0, 170}}
		}
		r := run()
		inks := r.parts[0].trace.inks
		if inks == nil || len(inks.source) != 3 || inks.idAt(.35, .5) != 0 {
			t.Fatalf("adaptive=%v: expected three fill islands separated by paper", adaptive)
		}
		_, layer, _, _ := r.parts[0].scene.inkAt(.15, .5)
		if layer != 8 {
			t.Fatalf("wrong anchor layer %d", layer)
		}
		left, middle, right := inks.idAt(.15, .5), inks.idAt(.55, .5), inks.idAt(.8, .5)
		if left == middle || inks.source[left] != (tracePixel{255, 0, 0}) || inks.source[middle] != inks.source[left] || inks.source[right] != (tracePixel{0, 130, 0}) {
			t.Fatalf("adaptive=%v: islands %d, %d, %d; original colors %v", adaptive, left, middle, right, inks.source)
		}
		if len(r.ids) != len(r.Paths)-r.ContourCount || adaptive && len(r.ids) != len(r.levels) {
			t.Fatalf("adaptive=%v: inconsistent hatch metadata", adaptive)
		}
		for i, line := range r.Paths[r.ContourCount:] {
			for _, p := range line {
				if p.x < 20 && int32(r.ids[i]) != left || p.x >= 20 && p.x < 40 && int32(r.ids[i]) != middle || p.x >= 40 && int32(r.ids[i]) != right {
					t.Fatalf("adaptive=%v: line %v crosses island %d", adaptive, line, r.ids[i])
				}
			}
		}
	}
}

func TestInkRepeatedRasterAndText(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 60, 40))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for _, x := range []int{4, 12} {
		draw.Draw(img, image.Rect(x, 5, x+4, 35), image.Black, image.Point{}, draw.Src)
	}
	draw.Draw(img, image.Rect(25, 5, 55, 35), image.Black, image.Point{}, draw.Src)
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.MultiColor, opt.HatchAngleDeg, opt.HatchSpacingMM = true, 90, .4
	opt.PenWidthMM, opt.Preprocess = .1, preprocessOptions{}
	opt.WidthMM, opt.HeightMM = 30, 20
	in := traceInput{image: img, layerID: 1, options: opt}
	cache := in.components()
	if err := cache.resolve(t.Context(), new(scaleCache)); err != nil {
		t.Fatal(err)
	}
	r := cache[0].result
	if r.inks.idAt(.1, .5) != 0 || r.inks.idAt(.23, .5) != 0 || r.inks.idAt(.7, .5) == 0 {
		t.Fatal("text accepted as fill or fill lost")
	}
	if !slices.ContainsFunc(r.Paths[r.ContourCount:], func(line []point) bool { return line[0].x < 10 }) {
		t.Fatal("classification removed previously printable text hatches")
	}
	in.layerID = 2
	next := in.components()
	if !next.reuse(cache) {
		t.Fatal("same bitmap retraced just to change layer identity")
	}
	if _, _, ok := next[0].scene.inkPosition(1, .7, .5); ok {
		t.Fatal("duplicate bitmap inherited original anchor")
	}
	if _, _, ok := next[0].scene.inkPosition(2, .7, .5); !ok {
		t.Fatal("duplicate bitmap lost its own anchor")
	}
}

func TestInkAdaptiveRegeneration(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 40, 40))
	for i := range img.Pix {
		img.Pix[i] = 70
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 20, 20, 0
	opt.MultiColor, opt.Adaptive = true, true
	opt.Pressure = pressureTones{Count: 2, Gray: [4]int{0, 190}}
	in := traceInput{image: img, layerID: 1, options: opt}
	cache := in.components()
	var full scaleCache
	if err := cache.resolve(t.Context(), &full); err != nil {
		t.Fatal(err)
	}
	before := cache[0].result
	in.image, in.layerID = image.NewGray(img.Bounds()), 2
	next := append(slices.Clone(cache), in.components()...)
	if err := next.resolve(t.Context(), &full); err != nil {
		t.Fatal(err)
	}
	after := next[0].result
	if !slices.Contains(before.levels, 0) || slices.Contains(before.levels, 1) || !slices.Contains(after.levels, 1) || slices.Contains(after.levels, 0) {
		t.Fatalf("old and recomputed pressures: %v, %v", before.levels, after.levels)
	}
	for _, r := range []*traceResult{before, after} {
		id := r.inks.idAt(.5, .5)
		if id == 0 || r.inks.source[id] != (tracePixel{70, 70, 70}) || !slices.Contains(r.ids, int(id)) {
			t.Fatalf("lost adaptive fill region %d", id)
		}
	}
	other := next[1].result.inks
	if id := other.idAt(.5, .5); id == 0 || other.source[id] != (tracePixel{}) {
		t.Fatal("black source mistaken for empty paper")
	}
}

func TestInkNonFillAndShortHatches(t *testing.T) {
	r := solidHatchRaster()
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 10, 10, 0
	opt.MultiColor, opt.PenWidthMM, opt.MinStrokeMM = true, .1, 1.1
	classes, excluded := make([]uint8, len(r.lum)), make([]bool, len(r.lum))
	for i := range classes {
		switch i % r.w {
		case 5, 6:
			classes[i] = classStroke
		case 7, 8:
			classes[i] = classText
		case 9:
			excluded[i] = true
		default:
			classes[i] = classFill
		}
	}
	regions, err := prepareHatchRegions(t.Context(), r, opt, nil, excluded, nil, classes)
	if err != nil {
		t.Fatal(err)
	}
	h, ids, levels, err := regions.generate(t.Context(), r, opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, ids, _ = filterHatches(h, ids, levels, opt.MinStrokeMM)
	row := regions.labels[r.w:]
	if row[4] == row[5] || row[5] != row[8] || !slices.Contains(ids, int(row[5])) || row[9] != 0 || row[10] == 0 || slices.Contains(ids, int(row[10])) {
		t.Fatalf("labels %v, printed ids %v", row[:r.w], ids)
	}
	d := traceDetails{inks: &inkRegions{w: r.w, h: r.h, labels: regions.labels}, inkClasses: classes}
	scene := sceneFor([]artworkLayer{{id: 1, src: image.NewGray(image.Rect(0, 0, 10, 10)), w: 10, h: 10}})
	inks, err := d.printableInks(t.Context(), scene, ids)
	if err != nil || len(inks.source) != 1 || inks.idAt(.2, .5) == 0 || inks.idAt(.6, .5) != 0 || inks.idAt(1, 1) != 0 {
		t.Fatalf("non-fill or rejected hatch eligible for assignment: %v", err)
	}
}

func TestInkShortHatchBoundaries(t *testing.T) {
	for _, rows := range []int{2, 3} {
		r, opt := shortHatchFixture(rows)
		opt.MultiColor = true
		for i := range r.pix {
			if (i/r.w+14)/30 == 1 {
				r.pix[i] = tracePixel{107, 0, 0} // Same luma as the gray rows.
			}
		}
		paths, _, _, err := regionHatches(t.Context(), r, &opt, nil, nil)
		if err != nil || len(paths) != rows || len(filterShortPaths(paths, opt.MinStrokeMM)) != 0 {
			t.Fatalf("%d rows joined across colors: %v (%v)", rows, paths, err)
		}
	}
	// All four diagonal samples are inside region 1. A cell touched only at
	// the corner belongs to a second region and must block the connector.
	r := solidHatchRaster()
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM = 10, 10
	for _, cell := range []int{r.w + 2, 2*r.w + 1} {
		regions, err := prepareHatchRegions(t.Context(), r, opt, nil, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		regions.angles = append(regions.angles, 0)
		regions.labels[cell] = 2
		for _, multi := range []bool{false, true} {
			opt.MultiColor = multi
			_, ok := hatchMean(r, opt, point{.5, 9.5}, point{3.5, 6.5}, nil, &regions, 1)
			if ok == multi {
				t.Fatalf("cell %d: connector allowed=%v in multi-color=%v", cell, ok, multi)
			}
		}
	}
}

func TestInkMovedHatchLeg(t *testing.T) {
	r, opt := shortHatchFixture(2)
	opt.HatchSpacingMM, opt.HeightMM, opt.WidthMM, opt.MinStrokeMM = .6, .7, .7, 1.6
	opt.MultiColor = true
	// Both rows and the intended diagonal are clear. Only the upper leg
	// would hit this spot after the two-line rescue shifts it by 0.05 mm.
	for x := 30; x < 50; x++ {
		r.pix[3*r.w+x] = tracePixel{107, 0, 0}
	}
	paths, _, _, err := regionHatches(t.Context(), r, &opt, nil, nil)
	if err != nil || len(paths) != 2 || len(filterShortPaths(paths, opt.MinStrokeMM)) != 0 {
		t.Fatalf("rescue leg moved across island: %v (%v)", paths, err)
	}
}

func TestInkRepresentativeAndFilteredSnapshot(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 7, 5))
	img.SetNRGBA(3, 1, color.NRGBA{R: 100, A: 255})
	img.SetNRGBA(3, 2, color.NRGBA{G: 100, A: 255})
	scene := sceneFor([]artworkLayer{{id: 10, src: img, w: 7, h: 5}})
	d := traceDetails{inks: &inkRegions{w: 9, h: 7, labels: make([]int32, 63)}, inkClasses: make([]uint8, 63)}
	for y, row := range []string{"0011100", "0111110", "0111110", "0001000", "0000002"} {
		for x, label := range row {
			i := (y+1)*9 + x + 1
			d.inks.labels[i], d.inkClasses[i] = int32(label-'0'), classFill
		}
	}
	first, err := d.printableInks(t.Context(), scene, []int{1, 2})
	if err != nil || first.source[1] != (tracePixel{100, 0, 0}) || first.idAt(1, 1) != 0 {
		t.Fatalf("expected first longest run midpoint, no transparent source: %v", err)
	}
	img.SetNRGBA(6, 4, color.NRGBA{B: 100, A: 255})
	next, err := d.printableInks(t.Context(), scene, []int{2})
	if err != nil || next.idAt(1, 1) != 2 || next.idAt(1.001, 1) != 0 || next.idAt(.5, .5) != 0 || first.idAt(.5, .5) != 1 || first.idAt(1, 1) != 0 {
		t.Fatalf("new filtered lookup affected previous preview: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.printableInks(ctx, scene, []int{1}); err != context.Canceled {
		t.Fatalf("canceled lookup returned %v", err)
	}
}

func TestInkOriginalCompositionAndAnchors(t *testing.T) {
	base := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	base.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	fg := image.NewNRGBA(image.Rect(8, 7, 12, 9))
	fg.SetNRGBA(8, 8, color.NRGBA{G: 255, A: 128})
	layers := []artworkLayer{
		{id: 10, src: base, x: 10, y: 20, w: 100, h: 80},
		{id: 20, src: fg, x: 30, y: 30, w: 20, h: 40, pre: preprocessOptions{RotateSteps: 1, Invert: true}},
		{id: 30, src: rectangleImage, x: 30, y: 30, w: 20, h: 40},
	}
	scene := sceneFor(layers)
	const x, y = .25, .4375
	rgb, id, u, v := scene.inkAt(x, y)
	if id != 20 || u != .125 || v != .75 || rgb != (tracePixel{127, 128, 0}) {
		t.Fatalf("wrong source blend %v, layer %d at %v,%v", rgb, id, u, v)
	}
	if _, _, ok := scene.inkPosition(10, x, y); ok {
		t.Fatal("covered layer remained selectable")
	}
	if c, top, _, _ := scene.inkAt(.35, y); top != 10 || c != (tracePixel{255, 0, 0}) {
		t.Fatal("transparent pixel hid background")
	}
	layers[1].hidden = true
	if _, _, ok := scene.inkPosition(id, u, v); ok {
		t.Fatal("hidden layer remained selectable")
	}
	if _, _, ok := scene.inkPosition(10, x, y); !ok {
		t.Fatal("hiding foreground did not restore background anchor")
	}
	layers[1].hidden, layers[0].hidden = false, true
	if got, _, _, _ := scene.inkAt(x, y); got != (tracePixel{127, 255, 127}) {
		t.Fatalf("white background blend: %v", got)
	}
	layers[1].x, layers[1].y, layers[1].w, layers[1].h = 35, 40, 40, 20
	for step, want := range []point{{.125, .75}, {.25, .125}, {.875, .25}, {.75, .875}} {
		layers[1].pre.RotateSteps = step
		a, b, ok := scene.inkPosition(id, u, v)
		if !ok || math.Abs(a-(25+40*want.x)/100) > 1e-12 || math.Abs(b-(40+20*want.y)/80) > 1e-12 {
			t.Fatalf("rotation %d: anchor at %v,%v, visible=%v", step, a, b, ok)
		}
	}
}
