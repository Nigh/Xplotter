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
	single := run()
	if single.inks != nil || single.parts[0].trace.inks != nil {
		t.Fatal("single-color trace retained assignment data")
	}
	opt.HSL = &hslPalette{}
	if r := run(); r.ContourCount != single.ContourCount || len(r.Paths) != r.ContourCount {
		t.Fatal("empty palette must keep contours alone")
	}
	// The brightness adjustment moves both colors out of these ranges.
	opt.HSL = &hslPalette{ranges: []hslRange{
		{HMin: 350, HMax: 10, SMin: 90, SMax: 100, LMin: 49, LMax: 51},
		{HMin: 110, HMax: 130, SMin: 90, SMax: 100, LMin: 25, LMax: 26},
	}}
	for _, adaptive := range []bool{false, true} {
		if adaptive {
			opt.Adaptive = true
			opt.Pressure = pressureTones{Count: 2, Gray: [4]int{0, 170}}
		}
		r := run()
		inks := r.parts[0].trace.inks
		_, layer, _, _ := r.parts[0].scene.inkAt(.15, .5)
		if layer != 8 {
			t.Fatalf("wrong anchor layer %d", layer)
		}
		if len(r.ids) != len(r.Paths)-r.ContourCount || adaptive && len(r.ids) != len(r.levels) {
			t.Fatalf("adaptive=%v: inconsistent hatch metadata", adaptive)
		}
		var islands [3]int
		for i, line := range r.Paths[r.ContourCount:] {
			id := r.ids[i]
			for _, p := range line {
				var area int
				switch {
				case p.x >= 2.5 && p.x < 17.5:
					area = 0
				case p.x >= 25 && p.x < 40:
					area = 1
				case p.x >= 40 && p.x < 55:
					area = 2
				default:
					t.Fatalf("hatch on paper: %v", line)
				}
				if islands[area] != 0 && islands[area] != id || inks.rules[id] != [3]int{1, 1, 2}[area] {
					t.Fatalf("adaptive=%v: line %v in island %d with rule %d", adaptive, line, id, inks.rules[id])
				}
				islands[area] = id
			}
		}
		if slices.Contains(islands[:], 0) || islands[0] == islands[1] {
			t.Fatalf("missing or merged islands: %v", islands)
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
	opt.HatchAngleDeg, opt.HatchSpacingMM = 90, .4
	opt.HSL = &hslPalette{ranges: []hslRange{{HMax: 360, SMax: 100, LMax: 100}}}
	opt.PenWidthMM, opt.Preprocess = .1, preprocessOptions{}
	opt.WidthMM, opt.HeightMM = 30, 20
	in := traceInput{image: img, layerID: 1, options: opt}
	cache := in.components()
	if err := cache.resolve(t.Context(), new(scaleCache)); err != nil {
		t.Fatal(err)
	}
	r := cache[0].result
	onText := func(line []point) bool { return line[0].x < 10 }
	if !slices.ContainsFunc(r.Paths[r.ContourCount:], onText) {
		t.Fatal("unprotected text lost its hatches")
	}
	protected := in.components()
	protected[0].opt.ProtectText = true
	if err := protected.resolve(t.Context(), new(scaleCache)); err != nil {
		t.Fatal(err)
	}
	p := protected[0].result
	if len(p.ids) == 0 || slices.ContainsFunc(p.Paths[p.ContourCount:], onText) {
		t.Fatal("text protection lost fill or allowed text hatches")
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
	opt.Adaptive = true
	opt.HSL = &hslPalette{ranges: []hslRange{
		{HMax: 360, SMax: 100, LMax: 10},
		{HMax: 360, SMax: 100, LMin: 10, LMax: 100},
	}}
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
	for r, want := range map[*traceResult]int{before: 2, after: 2, next[1].result: 1} {
		if len(r.ids) == 0 || slices.ContainsFunc(r.ids, func(id int) bool { return r.inks.rules[id] != want }) {
			t.Fatalf("lost adaptive mapping to rule %d: ids %v", want, r.ids)
		}
	}
}

func TestInkExcludedAndShortHatches(t *testing.T) {
	r := solidHatchRaster()
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 10, 10, 0
	opt.PenWidthMM, opt.MinStrokeMM = .1, 1.1
	opt.HSL = &hslPalette{ranges: []hslRange{
		{HMax: 360, SMax: 100, LMax: 13},
		{HMax: 360, SMax: 100, LMin: 13, LMax: 100},
	}}
	excluded := make([]bool, len(r.lum))
	for i := range excluded {
		switch i % r.w {
		case 5, 6, 7, 8:
			r.setTone(i, tracePixel{34, 34, 34})
		case 9:
			excluded[i] = true
		}
	}
	regions, err := prepareHatchRegions(t.Context(), r, opt, nil, excluded, nil, nil)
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
	if regions.rules[row[4]] != 1 || regions.rules[row[5]] != 2 || regions.rules[row[10]] != 1 {
		t.Fatalf("short stroke filtering changed rule assignments: %v", regions.rules)
	}
}

func TestInkShortHatchBoundaries(t *testing.T) {
	for _, rows := range []int{2, 3} {
		r, opt := shortHatchFixture(rows)
		opt.HSL = &hslPalette{ranges: []hslRange{
			{HMax: 360, SMax: 100, LMax: 13},
			{HMax: 360, SMax: 100, LMin: 13, LMax: 100},
		}}
		for i := range r.pix {
			if (i/r.w+14)/30 == 1 {
				r.setTone(i, tracePixel{34, 34, 34}) // Too close to split by local contrast.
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
			if multi {
				opt.HSL = emptyHSL
			}
			_, ok := hatchMean(r, opt, point{.5, 9.5}, point{3.5, 6.5}, nil, &regions, 1)
			opt.HSL = nil
			if ok == multi {
				t.Fatalf("cell %d: connector allowed=%v in multi-color=%v", cell, ok, multi)
			}
		}
	}
}

func TestInkMovedHatchLeg(t *testing.T) {
	r, opt := shortHatchFixture(2)
	opt.HatchSpacingMM, opt.HeightMM, opt.WidthMM, opt.MinStrokeMM = .6, .7, .7, 1.6
	opt.HSL = &hslPalette{ranges: []hslRange{{HMax: 360, SMax: 100, LMax: 13}}}
	// Both rows and the intended diagonal are clear. Only the upper leg
	// would hit this spot after the two-line rescue shifts it by 0.05 mm.
	for x := 30; x < 50; x++ {
		r.setTone(3*r.w+x, tracePixel{34, 34, 34})
	}
	paths, _, _, err := regionHatches(t.Context(), r, &opt, nil, nil)
	if err != nil || len(paths) != 2 || len(filterShortPaths(paths, opt.MinStrokeMM)) != 0 {
		t.Fatalf("rescue leg moved across island: %v (%v)", paths, err)
	}
}

func TestInkAngledPairStaysInsideImage(t *testing.T) {
	r, opt := shortHatchFixture(2)
	// On this narrow strip, moving the two legs towards each other
	// would push opposite ends past the top and bottom edges.
	opt.WidthMM, opt.HeightMM = 14, .14
	opt.HatchSpacingMM, opt.HatchAngleDeg = 1, 10
	opt.HSL = &hslPalette{ranges: []hslRange{{HMax: 360, SMax: 100, LMax: 13}}}
	paths, _, _, err := regionHatches(t.Context(), r, &opt, nil, nil)
	if err != nil || len(paths) != 2 || len(filterShortPaths(paths, opt.MinStrokeMM)) != 0 {
		t.Fatalf("off-image connector rescued short hatches: %v, %v", paths, err)
	}
}

func TestInkGradientRanges(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 102, 40))
	for i := range img.Pix {
		img.Pix[i] = uint8(51 + i%img.Stride)
	}
	for _, mode := range []traceMode{modeAnimeLineHatch, modeAnimeFlow, modeRealisticSketch} {
		opt := traceTestOptions(mode)
		opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 51, 20, 0
		opt.Preprocess = preprocessOptions{Brightness: 20}
		opt.HSL = &hslPalette{ranges: []hslRange{
			{HMax: 360, SMax: 100, LMin: 20, LMax: 40},
			{HMax: 360, SMax: 100, LMin: 40, LMax: 50},
		}}
		in := traceInput{image: img, options: opt}
		cache := in.components()
		var full scaleCache
		if err := cache.resolve(t.Context(), &full); err != nil {
			t.Fatal(err)
		}
		// Gray 102 starts at 25.5 mm, gray 128 at 38.5 mm. Brighter
		// pixels have no rule, even when the scan direction reverses.
		r := cache[0].result
		var seen [3]bool
		for i, line := range r.Paths[r.ContourCount:] {
			rule := r.inks.rules[r.ids[i]]
			seen[rule] = true
			for _, p := range line {
				if p.x >= 38.5 || (p.x < 25.5) != (rule == 1) {
					t.Fatalf("%s: line %v crosses rule %d", mode, line, rule)
				}
			}
		}
		if !seen[1] || !seen[2] {
			t.Fatalf("%s: missing gradient hatches: %v", mode, seen)
		}
		in.options.HSL = &hslPalette{ranges: opt.HSL.ranges[1:]}
		next := in.components()
		if next.reuse(cache) {
			t.Fatal("changed ranges reused stale islands")
		}
		if err := next.resolve(t.Context(), &full); err != nil {
			t.Fatal(err)
		}
		r = next[0].result
		if len(r.ids) == 0 {
			t.Fatalf("%s: remaining rule lost its hatches", mode)
		}
		for i, line := range r.Paths[r.ContourCount:] {
			for _, p := range line {
				if p.x < 25.5 || p.x >= 38.5 || r.inks.rules[r.ids[i]] != 1 {
					t.Fatalf("%s: stale rule after deletion: %v", mode, line)
				}
			}
		}
	}
}

func TestInkHatchesUseOriginalComposite(t *testing.T) {
	base := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	base.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	fg := image.NewNRGBA(image.Rect(8, 7, 10, 8))
	fg.SetNRGBA(8, 7, color.NRGBA{G: 255, A: 128})
	scene := sceneFor([]artworkLayer{
		{id: 1, src: base, w: 20, h: 40},
		{id: 2, src: fg, w: 20, h: 40, pre: preprocessOptions{RotateSteps: 1, Invert: true}},
	})
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.HatchAngleDeg = 0
	// Only the original half-opaque green over red matches, not either
	// source alone and not the inverted composite used for luminance.
	opt.HSL = &hslPalette{ranges: []hslRange{{HMin: 60, HMax: 61, SMax: 100, LMin: 25, LMax: 26}}}
	cache := traceInput{scene: scene, options: opt}.components()
	if err := cache.resolve(t.Context(), new(scaleCache)); err != nil {
		t.Fatal(err)
	}
	r := cache[0].result
	if len(r.ids) == 0 {
		t.Fatal("lost rotated overlay")
	}
	for _, line := range r.Paths[r.ContourCount:] {
		for _, p := range line {
			if p.y < 20 {
				t.Fatalf("hatch under transparent half: %v", line)
			}
		}
	}
	// Inversion can darken transparent paper but cannot create source ink.
	opt.Preprocess = preprocessOptions{Invert: true}
	opt.HSL = &hslPalette{ranges: []hslRange{{HMax: 360, SMax: 100, LMax: 100}}}
	var n int
	paths, err := traceWithContourCount(t.Context(), image.NewNRGBA(image.Rect(0, 0, 40, 40)), opt, &n)
	if err != nil || len(paths) != n {
		t.Fatalf("transparent source produced hatches: %v (%v)", paths, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := prepareHatchRegions(ctx, solidHatchRaster(), opt, nil, nil, nil, scene); err != context.Canceled {
		t.Fatalf("canceled region preparation returned %v", err)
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
