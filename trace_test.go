package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
	"testing"
)

func traceTestOptions(mode traceMode) traceOptions {
	return traceOptions{
		Mode:                 mode,
		Preprocess:           defaultPreprocessOptions(),
		WidthMM:              100,
		HeightMM:             100,
		HatchSpacingMM:       2,
		HatchAngleDeg:        45,
		HatchInsetMultiplier: defaultHatchInsetMultiplier,
		PenWidthMM:           .35,
		EdgeThreshold:        50,
		WhiteThreshold:       245,
		MinStrokeMM:          0.5,
	}
}

func TestTraceWhiteEmptyAndCancelled(t *testing.T) {
	if _, err := trace(context.Background(), image.NewRGBA(image.Rectangle{}), traceTestOptions(modeRealisticSketch)); err == nil {
		t.Fatal("zero-sized image accepted")
	}
	img := image.NewRGBA(image.Rect(0, 0, 80, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 80; x++ {
			img.Set(x, y, color.White)
		}
	}
	for _, mode := range []traceMode{modeAnimeLineHatch, modeAnimeFlow, modeAnimeXDoG, modeAnimeSkeleton, modeRealisticSketch} {
		paths, err := trace(context.Background(), img, traceTestOptions(mode))
		if err != nil {
			t.Fatalf("mode %s failed: %v", mode, err)
		}
		if len(paths) != 0 {
			t.Fatalf("white image in mode %s produced %d paths", mode, len(paths))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := trace(ctx, img, traceTestOptions(modeRealisticSketch)); err == nil {
		t.Fatal("cancelled trace succeeded")
	}
}

func TestTraceLineArtHollowTransparentShape(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 120, 100))
	for y := 20; y < 80; y++ {
		for x := 25; x < 95; x++ {
			if x < 30 || x >= 90 || y < 25 || y >= 75 {
				img.SetNRGBA(x, y, color.NRGBA{A: 255})
			}
		}
	}
	opt := traceTestOptions(modeAnimeSkeleton)
	paths, err := trace(context.Background(), img, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("transparent frame produced no skeleton paths")
	}
	for _, path := range paths {
		for _, p := range path {
			x := p.x / opt.WidthMM * float64(img.Bounds().Dx())
			y := (opt.HeightMM - p.y) / opt.HeightMM * float64(img.Bounds().Dy())
			if x > 36 && x < 84 && y > 31 && y < 69 {
				t.Fatalf("hollow center was traced at (%v, %v)", x, y)
			}
		}
	}
}

func TestTraceThickGIFLoopUsesOneCenterline(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 120, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 120; x++ {
			v := uint8(255)
			if x >= 24 && x < 96 && y >= 24 && y < 96 && (x < 36 || x >= 84 || y < 36 || y >= 84) {
				v = 0
			}
			img.SetGray(x, y, color.Gray{Y: v})
		}
	}
	var encoded bytes.Buffer
	if err := gif.Encode(&encoded, img, nil); err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeTraceImage(&encoded)
	if err != nil {
		t.Fatal(err)
	}
	opt := traceTestOptions(modeAnimeSkeleton)
	paths, err := trace(context.Background(), decoded, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("thick closed loop produced no centerline")
	}
	closed, count := false, 0
	for _, poly := range paths {
		if len(poly) > 2 && samePoint(poly[0], poly[len(poly)-1]) {
			closed = true
		}
		for _, p := range poly {
			x := p.x / opt.WidthMM * 120
			y := (opt.HeightMM - p.y) / opt.HeightMM * 120
			d := math.Min(math.Min(math.Abs(x-30), math.Abs(x-90)), math.Min(math.Abs(y-30), math.Abs(y-90)))
			if d > 3 {
				t.Fatalf("path deviates from centerline: (%v,%v)", x, y)
			}
			count++
		}
	}
	if !closed {
		t.Fatal("closed loop was broken into open paths")
	}
	if count < 100 {
		t.Fatalf("centerline too short: %d points", count)
	}
}

func TestAnimeLineModesAvoidDoubleTracing(t *testing.T) {
	// 4px thick black rectangle outline on white background (common anime ink line width)
	img := image.NewGray(image.Rect(0, 0, 120, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 120; x++ {
			v := uint8(255)
			if x >= 28 && x < 92 && y >= 28 && y < 92 && (x < 32 || x >= 88 || y < 32 || y >= 88) {
				v = 0
			}
			img.SetGray(x, y, color.Gray{Y: v})
		}
	}
	// Verify XDoG single-line mode produces 2 midline crossings (no double inner/outer edge),
	// and anime-line-hatch outline extraction also produces 2 crossings without double edges.
	opt := traceTestOptions(modeAnimeXDoG)
	opt.Hatch = false
	opt.WhiteThreshold = 240
	paths, err := trace(context.Background(), img, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("mode anime-xdog produced no paths")
	}
	countMidlineCrossings := func(ps [][]point) int {
		crossings := 0
		for _, poly := range ps {
			for i := 1; i < len(poly); i++ {
				y0, y1 := poly[i-1].y, poly[i].y
				if (y0 <= 50 && y1 > 50) || (y1 <= 50 && y0 > 50) {
					crossings++
				}
			}
		}
		return crossings
	}
	if c := countMidlineCrossings(paths); c != 2 {
		t.Fatalf("mode anime-xdog midline crossings = %d, want 2 (no double edges)", c)
	}

	r, err := buildTraceRaster(context.Background(), img, opt.Preprocess)
	if err != nil {
		t.Fatal(err)
	}
	xdog, err := xdogMask(context.Background(), r, opt.EdgeThreshold)
	if err != nil {
		t.Fatal(err)
	}
	chroma := chromaEdgeMask(context.Background(), r, opt.EdgeThreshold)
	for i := range xdog {
		if chroma[i] {
			t.Fatal("grayscale ink rectangle triggered chromaEdgeMask")
		}
	}
	outlinePaths := tracePaths(context.Background(), xdog, r.w, r.h, opt.WidthMM, opt.HeightMM)
	if c := countMidlineCrossings(outlinePaths); c != 2 {
		t.Fatalf("anime-line-hatch outline crossings = %d, want 2", c)
	}
}

func TestTraceSeparatesContoursFromHatches(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 120, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 120; x++ {
			v := uint8(255)
			if x >= 25 && x < 95 && y >= 25 && y < 95 {
				v = 30
			}
			img.SetGray(x, y, color.Gray{Y: v})
		}
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.HatchSpacingMM = 1
	opt.MinStrokeMM = 0
	var contourCount int
	paths, err := traceWithContourCount(context.Background(), img, opt, &contourCount)
	if err != nil {
		t.Fatal(err)
	}
	if contourCount == 0 || contourCount >= len(paths) {
		t.Fatalf("trace layers = %d contours, %d hatches; want both", contourCount, len(paths)-contourCount)
	}
}

func TestAnimeAdaptiveSkeletonHandlesShadedBackground(t *testing.T) {
	// Dark ink line over a light-to-medium gray gradient background
	img := image.NewGray(image.Rect(0, 0, 120, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 120; x++ {
			bg := uint8(165 + x*70/120)
			if y >= 48 && y <= 51 && x >= 20 && x < 100 {
				bg = 20
			}
			img.SetGray(x, y, color.Gray{Y: bg})
		}
	}
	opt := traceTestOptions(modeAnimeSkeleton)
	paths, err := trace(context.Background(), img, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("line over shaded background produced no paths")
	}
	for _, poly := range paths {
		for _, p := range poly {
			py := (opt.HeightMM - p.y) / opt.HeightMM * 100
			if py < 43 || py > 56 {
				t.Fatalf("background gradient turned into spurious stroke at y=%v", py)
			}
		}
	}
}

func TestTraceRegistersAtPixelCenters(t *testing.T) {
	mask := make([]bool, 36)
	mask[8], mask[14] = true, true
	paths := tracePaths(context.Background(), mask, 6, 6, 40, 40)
	if len(paths) != 1 || !samePoint(paths[0][0], point{15, 35}) || !samePoint(paths[0][1], point{15, 25}) {
		t.Fatalf("line does not match bitmap pixel centers: %v", paths)
	}
}

func TestTraceCrossingKeepsStraightStrokes(t *testing.T) {
	const w = 15
	mask := make([]bool, w*w)
	for i := 2; i <= 12; i++ {
		mask[7*w+i], mask[i*w+7] = true, true
	}
	paths := tracePaths(context.Background(), mask, w, w, 13, 13)
	if len(paths) != 2 {
		t.Fatalf("crossing split into %d strokes", len(paths))
	}
	for _, poly := range paths {
		a, b := poly[0], poly[len(poly)-1]
		if math.Hypot(b.x-a.x, b.y-a.y) != 10 {
			t.Fatalf("stroke turns at crossing: %v", poly)
		}
	}
}

func TestTraceJunctionFollowsUniqueShallowTurn(t *testing.T) {
	const w = 9
	mask := make([]bool, w*w)
	for _, i := range []int{2*w + 2, 3*w + 3, 4*w + 4, 4*w + 5, 4*w + 6, 5*w + 3, 6*w + 2} {
		mask[i] = true
	}
	paths := tracePaths(t.Context(), mask, w, w, 7, 7)
	if len(paths) != 2 || len(paths[0]) != 5 || paths[0][2] != (point{3.5, 3.5}) || paths[0][4] != (point{5.5, 3.5}) || len(paths[1]) != 3 {
		t.Fatalf("junction moved, split, or lost a branch: %v", paths)
	}
}

func TestSketchShadedCircle(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 120, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 120; x++ {
			dist := math.Hypot(float64(x-60), float64(y-60))
			v := uint8(255)
			if dist < 45 {
				v = uint8(30 + dist*4)
			}
			img.SetGray(x, y, color.Gray{Y: v})
		}
	}
	opt := traceTestOptions(modeRealisticSketch)
	opt.EdgeThreshold = 80
	var count int
	paths, err := traceWithContourCount(context.Background(), img, opt, &count)
	if err != nil {
		t.Fatal(err)
	}
	var outline float64
	for _, poly := range paths[:count] {
		outline += polylineLength(poly)
	}
	if outline < 190 || count == len(paths) {
		t.Fatalf("expected outline and shading, outline=%.1f mm, hatches=%d", outline, len(paths)-count)
	}
	for _, poly := range paths {
		if len(poly) < 2 || polylineLength(poly) < opt.MinStrokeMM {
			t.Fatalf("short stroke length=%v", polylineLength(poly))
		}
	}
}

func TestSketchLowContrastDiagonals(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		img := image.NewGray(image.Rect(0, 0, 100, 100))
		for y := range 100 {
			boundary := y
			if reverse {
				boundary = 99 - y
			}
			for x := range 100 {
				v := uint8(150)
				if x < boundary {
					v = 180
				}
				img.SetGray(x, y, color.Gray{Y: v})
			}
		}
		opt := traceTestOptions(modeRealisticSketch)
		opt.EdgeThreshold = 80
		var count int
		paths, err := traceWithContourCount(context.Background(), img, opt, &count)
		if err != nil {
			t.Fatal(err)
		}
		var diagonal float64
		for _, poly := range paths[:count] {
			for i, p := range poly {
				if i > 0 && p.x > 5 && p.x < 95 && p.y > 5 && p.y < 95 {
					diagonal += math.Hypot(p.x-poly[i-1].x, p.y-poly[i-1].y)
				}
			}
		}
		if diagonal < 110 || diagonal > 145 {
			t.Fatalf("reverse=%t: expected one diagonal, got %.1f mm", reverse, diagonal)
		}
	}
}

func TestSketchTonalProgression(t *testing.T) {
	r := solidHatchRaster()
	opt := traceTestOptions(modeRealisticSketch)
	opt.HatchMaxSpacingMM = 16 * opt.HatchSpacingMM // Enough density steps for all sampled shades.
	var prev float64
	for _, gray := range []uint8{230, 210, 190, 170, 150, 130, 110, 90, 70, 50, 30, 10} {
		for i := range r.lum {
			r.lum[i] = float64(gray)
			r.pix[i] = tracePixel{gray, gray, gray}
		}
		var ink float64
		for _, poly := range crossHatchPaths(context.Background(), r, opt, nil) {
			ink += polylineLength(poly)
		}
		if ink <= prev {
			t.Fatalf("gray %d: ink %.1f mm, previous %.1f mm", gray, ink, prev)
		}
		prev = ink
	}
}

func TestPreprocessBrightnessContrastGammaInvertAndRotate(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 100, G: 100, B: 100, A: 255})
		}
	}
	rot, err := rotateImage90(context.Background(), img, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rot.Bounds().Dx() != 20 || rot.Bounds().Dy() != 40 {
		t.Fatalf("rotated bounds = %v, want 20x40", rot.Bounds())
	}

	bright := buildToneLUT(preprocessOptions{Brightness: 30, Contrast: 1.0, Gamma: 1.0})
	if bright[100] <= 100 {
		t.Fatalf("positive brightness did not lift midtone: %d", bright[100])
	}
	highContrast := buildToneLUT(preprocessOptions{Contrast: 2.0, Gamma: 1.0})
	if highContrast[80] >= 80 || highContrast[180] <= 180 {
		t.Fatalf("contrast 2x failed to separate: 80->%d, 180->%d", highContrast[80], highContrast[180])
	}
	darkGamma := buildToneLUT(preprocessOptions{Contrast: 1.0, Gamma: 2.0})
	if darkGamma[128] >= 128 {
		t.Fatalf("gamma 2.0 did not darken midtone: %d", darkGamma[128])
	}
	inv := buildToneLUT(preprocessOptions{Contrast: 1.0, Gamma: 1.0, Invert: true})
	if inv[255] != 0 || inv[0] != 255 {
		t.Fatalf("invert LUT wrong: 0->%d, 255->%d", inv[0], inv[255])
	}
}

func TestFilterShortStrokesBelowHalfMM(t *testing.T) {
	paths := [][]point{
		{{0, 0}, {0.2, 0.2}},           // ~0.28 mm < 0.5 mm
		{{1, 1}, {1.2, 1}, {1.2, 1.2}}, // 0.40 mm < 0.5 mm
		{{2, 2}, {2.6, 2}},             // 0.60 mm >= 0.5 mm
	}
	got := filterShortPaths(paths, 0.5)
	if len(got) != 1 || polylineLength(got[0]) < 0.5 {
		t.Fatalf("filtered paths = %+v, want only the 0.6mm stroke", got)
	}
}

func TestTracePreservesEdgeTouchingCanvas(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 80, 64))
	for y := 8; y < 56; y++ {
		for x := 0; x < 42; x++ {
			img.SetGray(x, y, color.Gray{Y: 0})
		}
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	paths, err := trace(context.Background(), img, opt)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, poly := range paths {
		for _, p := range poly {
			if p.x < 2 {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("edge touching image boundary was lost")
	}
}

func TestTraceHatchDarkRegionsDenserAndWhiteDisconnected(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			v := uint8(255)
			if x < 60 {
				v = 30
			} else if x < 115 {
				v = 200
			}
			img.SetGray(x, y, color.Gray{Y: v})
		}
	}
	opt := traceTestOptions(modeAnimeSkeleton)
	opt.Hatch = true
	paths, err := trace(context.Background(), img, opt)
	if err != nil {
		t.Fatal(err)
	}
	dark, light, white := 0, 0, 0
	for _, path := range paths {
		for _, p := range path {
			x := p.x / opt.WidthMM * 120
			if x < 55 {
				dark++
			} else if x < 115 {
				light++
			} else {
				white++
			}
		}
	}
	if dark <= light {
		t.Fatalf("dark hatch density %d not greater than light density %d", dark, light)
	}
	if white != 0 {
		t.Fatalf("white area contains %d hatch points", white)
	}
}

func TestTraceRecomputesHatchesAtImageScale(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetGray(x, y, color.Gray{Y: 80})
		}
	}
	options := traceTestOptions(modeRealisticSketch)
	options.WidthMM, options.HeightMM = 40, 40
	small, err := trace(context.Background(), img, options)
	if err != nil {
		t.Fatal(err)
	}
	options.WidthMM, options.HeightMM = 80, 80
	large, err := trace(context.Background(), img, options)
	if err != nil {
		t.Fatal(err)
	}
	maxX := func(paths [][]point) float64 {
		var maxX float64
		for _, path := range paths {
			for _, p := range path {
				maxX = max(maxX, p.x)
			}
		}
		return maxX
	}
	if len(large) <= len(small) || maxX(large) < maxX(small)*1.9 {
		t.Fatalf("scaled hatch geometry: small=%d paths maxX=%g, large=%d paths maxX=%g", len(small), maxX(small), len(large), maxX(large))
	}

	line := image.NewGray(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			line.SetGray(x, y, color.Gray{Y: 255})
			if x >= 8 && x < 32 && y >= 8 && y < 32 && (x < 12 || x >= 28 || y < 12 || y >= 28) {
				line.SetGray(x, y, color.Gray{Y: 0})
			}
		}
	}
	lineOptions := traceTestOptions(modeAnimeSkeleton)
	lineOptions.Hatch = false
	lineOptions.WidthMM, lineOptions.HeightMM = 40, 40
	smallLines, err := trace(context.Background(), line, lineOptions)
	if err != nil {
		t.Fatal(err)
	}
	lineOptions.WidthMM, lineOptions.HeightMM = 80, 80
	largeLines, err := trace(context.Background(), line, lineOptions)
	if err != nil {
		t.Fatal(err)
	}
	if len(smallLines) == 0 || maxX(largeLines) < maxX(smallLines)*1.9 {
		t.Fatalf("scaled line geometry: small maxX=%g, large maxX=%g", maxX(smallLines), maxX(largeLines))
	}
}

func TestHatchSpacingAndWhiteThreshold(t *testing.T) {
	raster := traceRaster{w: 12, h: 12, pix: make([]tracePixel, 12*12), lum: make([]float64, 12*12)}
	options := traceTestOptions(modeAnimeLineHatch)
	options.WidthMM, options.HeightMM = 10, 10
	options.HatchSpacingMM = .5
	dense := hatchPaths(context.Background(), raster, options, nil)
	options.HatchSpacingMM = 2
	sparse := hatchPaths(context.Background(), raster, options, nil)
	if len(dense) <= len(sparse) {
		t.Fatalf("dense paths %d, sparse paths %d", len(dense), len(sparse))
	}

	options.HatchSpacingMM, options.PenWidthMM = .1, .5
	clamped := hatchPaths(context.Background(), raster, options, nil)
	options.HatchSpacingMM = .5
	penLimited := hatchPaths(context.Background(), raster, options, nil)
	if len(clamped) != len(penLimited) {
		t.Fatalf("spacing below pen width changed path count: %d != %d", len(clamped), len(penLimited))
	}

	for i := range raster.lum {
		raster.lum[i] = 200
	}
	options.WhiteThreshold = 200
	if paths := hatchPaths(context.Background(), raster, options, nil); len(paths) != 0 {
		t.Fatalf("pixels at white threshold produced %d hatch paths", len(paths))
	}
}

func TestHatchSpacingByDirection(t *testing.T) {
	r := solidHatchRaster()
	for _, tc := range []struct {
		mode             traceMode
		gray, upper, pen float64
		// Repeating gaps along the normal of each pass (0, -90, -45 degrees).
		gaps [3][]float64
	}{
		{modeAnimeLineHatch, 0, 3.2, .35, [3][]float64{{.8}, {.96}}},
		{modeAnimeLineHatch, 130, 3.2, .35, [3][]float64{{.8, .8, 1.6}}},
		{modeAnimeLineHatch, 180, 3.2, .35, [3][]float64{{1.6}}},
		{modeAnimeLineHatch, 220, 3.2, .35, [3][]float64{{3.2}}},
		{modeAnimeLineHatch, 180, 4, .35, [3][]float64{{1.6, .8, 1.6}}},
		{modeAnimeLineHatch, 220, 1.3, .35, [3][]float64{{.8}}},
		{modeAnimeLineHatch, 0, .8, .35, [3][]float64{{.8}, {.8}}},
		{modeAnimeLineHatch, 0, 1.3, 1.5, [3][]float64{{1.5}, {1.5}}},
		{modeRealisticSketch, 0, 3.2, .35, [3][]float64{{.8}, {.92}, {1.08}}},
		{modeRealisticSketch, 170, 3.2, .35, [3][]float64{{1.6}, {2.76}}},
		{modeRealisticSketch, 75, 3.2, .35, [3][]float64{{.8}, {.92, 1.84}, {2.16}}},
		{modeRealisticSketch, 220, 3.2, .35, [3][]float64{{3.2}}},
		{modeRealisticSketch, 220, 1.3, .35, [3][]float64{{.8}}},
		{modeRealisticSketch, 0, .8, .35, [3][]float64{{.8}, {.8}, {.8}}},
		{modeRealisticSketch, 0, 1.3, 1.5, [3][]float64{{1.5}, {1.5}, {1.5}}},
		{modeRealisticSketch, 245, .8, .35, [3][]float64{}},
	} {
		for i := range r.lum {
			r.lum[i] = tc.gray
		}
		opt := traceTestOptions(tc.mode)
		opt.WidthMM, opt.HeightMM = 20, 20
		opt.CrossHatch, opt.HatchAngleDeg = true, 0
		opt.HatchSpacingMM, opt.HatchMaxSpacingMM, opt.PenWidthMM = .8, tc.upper, tc.pen
		paths := scanHatches(context.Background(), r, opt, nil, tc.mode == modeRealisticSketch, nil)
		var previous [3]float64
		var count [3]int
		for _, path := range paths {
			a, b := path[0], path[len(path)-1]
			pass, normal := 0, a.y
			switch {
			case math.Abs(a.x-b.x) < 1e-6:
				pass, normal = 1, a.x
			case math.Abs(a.y-b.y) >= 1e-6:
				pass, normal = 2, (a.x-a.y)/math.Sqrt2
			}
			pattern := tc.gaps[pass]
			if len(pattern) == 0 {
				t.Fatalf("%+v: unexpected pass %d", tc, pass)
			}
			if count[pass] > 0 {
				got := math.Abs(normal - previous[pass])
				want := pattern[(count[pass]-1)%len(pattern)]
				if math.Abs(got-want) > 1e-6 {
					t.Fatalf("%+v pass %d row %d: gap %g, want %g", tc, pass, count[pass], got, want)
				}
			}
			previous[pass] = normal
			count[pass]++
		}
		for pass, pattern := range tc.gaps {
			if len(pattern) > 0 && count[pass] <= len(pattern) {
				t.Fatalf("%+v pass %d: only %d strokes", tc, pass, count[pass])
			}
		}
	}
}

func TestTraceHatchSpacingLimits(t *testing.T) {
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.HatchSpacingMM = 5
	if got := opt.withDefaults().HatchMaxSpacingMM; got != 20 {
		t.Fatalf("default upper spacing = %g, want 20", got)
	}
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	for _, v := range []float64{-1, 4.99, math.Inf(1), math.NaN()} {
		opt.HatchMaxSpacingMM = v
		if _, err := trace(context.Background(), img, opt); err == nil {
			t.Fatalf("accepted upper spacing %g", v)
		}
	}
	opt.HatchMaxSpacingMM = math.MaxFloat64
	opt.WidthMM, opt.HeightMM, opt.HatchAngleDeg = 10, 10, 0
	r := solidHatchRaster()
	for i := range r.lum {
		r.lum[i] = 220
	}
	if lines := hatchPaths(context.Background(), r, opt, nil); len(lines) != 1 {
		t.Fatalf("large spacing ratio produced %d lines, want just the first", len(lines))
	}
}

func solidHatchRaster() traceRaster {
	r := traceRaster{w: 12, h: 12, pix: make([]tracePixel, 12*12), lum: make([]float64, 12*12)}
	for i := range r.pix {
		r.pix[i], r.lum[i] = tracePixel{30, 30, 30}, 30
	}
	return r
}

func TestHatchPathsInsetBothEndpointsByPenWidth(t *testing.T) {
	raster := solidHatchRaster()
	options := traceTestOptions(modeAnimeLineHatch)
	options.WidthMM, options.HeightMM = 10, 10
	options.HatchAngleDeg, options.HatchSpacingMM, options.PenWidthMM = 0, 20, 1
	for _, tc := range []struct {
		multiplier, wantStart, wantEnd float64
	}{
		{minHatchInsetMultiplier, .5, 9.5},
		{1, 1, 9},
		{maxHatchInsetMultiplier, 2, 8},
	} {
		options.HatchInsetMultiplier = tc.multiplier
		paths := hatchPaths(context.Background(), raster, options, nil)
		if len(paths) != 1 || len(paths[0]) < 2 {
			t.Fatalf("multiplier %.2f produced %d paths", tc.multiplier, len(paths))
		}
		if math.Abs(paths[0][0].x-tc.wantStart) > 1e-6 || math.Abs(paths[0][len(paths[0])-1].x-tc.wantEnd) > 1e-6 {
			t.Fatalf("multiplier %.2f endpoints = %v, want %.2f..%.2f", tc.multiplier,
				[]point{paths[0][0], paths[0][len(paths[0])-1]}, tc.wantStart, tc.wantEnd)
		}
	}
}

func TestTraceRejectsHatchInsetMultiplierOutsideRange(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	for _, value := range []float64{minHatchInsetMultiplier - .01, maxHatchInsetMultiplier + .01} {
		options := traceTestOptions(modeAnimeLineHatch)
		options.HatchInsetMultiplier = value
		if _, err := trace(context.Background(), img, options); err == nil {
			t.Fatalf("accepted hatch inset multiplier %v", value)
		}
	}
}

func TestHatchSplitsAtColorChange(t *testing.T) {
	raster := solidHatchRaster()
	for y := 0; y < raster.h; y++ {
		for x := 0; x < raster.w; x++ {
			index := y*raster.w + x
			if x < 6 {
				raster.pix[index], raster.lum[index] = tracePixel{255, 0, 0}, 76
			} else {
				raster.pix[index], raster.lum[index] = tracePixel{0, 130, 0}, 76
			}
		}
	}
	options := traceTestOptions(modeAnimeLineHatch)
	options.WidthMM, options.HeightMM = 10, 10
	options.HatchAngleDeg, options.HatchSpacingMM = 0, 5
	for _, path := range hatchPaths(context.Background(), raster, options, nil) {
		minX, maxX := math.Inf(1), math.Inf(-1)
		for _, p := range path {
			minX, maxX = math.Min(minX, p.x), math.Max(maxX, p.x)
		}
		if minX < 5 && maxX > 5 {
			t.Fatalf("hatch connected different color blocks: x range %.2f..%.2f", minX, maxX)
		}
	}
}

func TestHatchClearanceSkipsOnlyParallelContours(t *testing.T) {
	raster := solidHatchRaster()
	options := traceTestOptions(modeAnimeLineHatch)
	options.WidthMM, options.HeightMM = 10, 10
	options.HatchAngleDeg, options.HatchSpacingMM, options.PenWidthMM = 0, 5, .5
	hasMiddleLine := func(paths [][]point) bool {
		for _, path := range paths {
			if len(path) > 1 && math.Abs(path[0].y-5) < 1e-6 && math.Abs(path[len(path)-1].y-5) < 1e-6 {
				return true
			}
		}
		return false
	}
	parallel := hatchPaths(context.Background(), raster, options, [][]point{{{0, 5}, {10, 5}}})
	perpendicular := hatchPaths(context.Background(), raster, options, [][]point{{{5, 0}, {5, 10}}})
	if hasMiddleLine(parallel) {
		t.Fatal("parallel hatch overlaps contour clearance")
	}
	if !hasMiddleLine(perpendicular) {
		t.Fatal("perpendicular contour removed horizontal hatch")
	}
}

func TestTraceIllustrationKeepsEqualLuminanceColorBoundary(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 100; x++ {
			if x < 50 {
				img.Set(x, y, color.RGBA{R: 255, A: 255})
			} else {
				img.Set(x, y, color.RGBA{G: 130, A: 255})
			}
		}
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.Preprocess.Denoise = 0
	paths, err := trace(context.Background(), img, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("color boundary was lost")
	}
	found := false
	for _, path := range paths {
		for _, p := range path {
			if p.x > 45 && p.x < 55 {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("no path near color boundary")
	}
}

func TestAdaptiveSampling(t *testing.T) {
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM = 240
	b := image.Rect(0, 0, 6000, 3000)
	if got := traceSide(b, opt); got != 3429 {
		t.Fatalf("240 mm: %d", got)
	}
	opt.PenWidthMM = .1
	if traceSide(b, opt) != 4096 || traceSide(image.Rect(0, 0, 5000, 5000), opt) > 3163 {
		t.Fatal("sampling budget exceeded")
	}
	opt.PenWidthMM = 1
	if traceSide(b, opt) != 1200 || traceSide(image.Rect(0, 0, 800, 400), opt) != 800 {
		t.Fatal("unexpected upscaling or detail loss")
	}
}

func TestSmallPaperSampling(t *testing.T) {
	opt := traceTestOptions(modeAnimeSkeleton)
	for mm, want := range map[float64]int{100: 1429, 50: 715, 30: 429, 10: 384} {
		opt.WidthMM, opt.HeightMM = mm, mm/2
		if got := traceSide(image.Rect(0, 0, 6000, 3000), opt); got != want {
			t.Fatalf("%g mm: %d px", mm, got)
		}
	}
}

func TestSmallPrintSeparatesOnlyVisibleLines(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 3000, 300))
	for i := range img.Pix {
		x, y := i%3000, i/3000
		img.Pix[i] = 255
		if x > 100 && x < 2900 && (y >= 70 && y < 78 || y >= 85 && y < 93 || y >= 200 && y < 208) {
			img.Pix[i] = 0
		}
	}
	opt := traceTestOptions(modeAnimeSkeleton)
	opt.WidthMM, opt.HeightMM = 30, 3
	paths, err := trace(context.Background(), img, opt)
	if err != nil || len(paths) != 2 {
		t.Fatalf("30 mm print: %d strokes, %v", len(paths), err)
	}
	for _, p := range paths {
		if polylineLength(p) < 26 {
			t.Fatal("lost continuous stroke")
		}
	}
	opt.MinStrokeMM = 29
	paths, err = trace(context.Background(), img, opt)
	if err != nil || len(paths) != 0 {
		t.Fatalf("29 mm minimum: %d strokes, %v", len(paths), err)
	}
}

func TestPrintableContours(t *testing.T) {
	opt := traceTestOptions(modeAnimeSkeleton)
	paths := [][]point{
		{{0, 1}, {1, 1.03}, {2, 1}},
		{{2, 1.1}, {0, 1.1}},
		{{0, 1.5}, {2, 1.5}},
		{{1, 0}, {1, 2}},
		{{3, 3}, {3.2, 3}, {3.2, 3.2}, {3, 3.2}, {3, 3}},
		{{4, 4}, {4.49, 4}},
		{{5, 5}, {5.5, 5}},
	}
	got, err := printableContours(context.Background(), paths, opt, .07)
	if err != nil || len(got) != 4 {
		t.Fatalf("printable contours %v, %v", got, err)
	}
	for _, p := range got {
		if len(p) != 2 || polylineLength(p) < .5 || p[0].y == 1.1 {
			t.Fatalf("unexpected contour %v", p)
		}
	}
}

func TestPrintableContoursKeepExposedEnds(t *testing.T) {
	opt := traceTestOptions(modeAnimeSkeleton)
	for _, width := range []float64{10, 25} {
		// Longer U wins; only the middle of the horizontal line overlaps.
		paths := [][]point{{{1, 4}, {1, 1}, {width - 1, 1}, {width - 1, 4}}, {{0, 1.05}, {width, 1.05}}}
		got, err := printableContours(t.Context(), paths, opt, .07)
		if err != nil || len(got) != 3 || got[1][0].x != 0 || got[2][len(got[2])-1].x != width {
			t.Fatalf("width %v: lost exposed ends: %v, %v", width, got, err)
		}
		for _, p := range got[1:] {
			if d := polylineLength(p); d < .75 || d > 1.05 {
				t.Fatalf("duplicate ink or gap: %v", p)
			}
		}
	}
}

func TestPrintableContoursRejoinClosedSeam(t *testing.T) {
	opt := traceTestOptions(modeAnimeSkeleton)
	paths := [][]point{
		{{0, 0}, {15, 0}},
		{{3, 2}, {3, .05}, {6, .05}, {6, 2}, {3, 2}},
	}
	got, err := printableContours(t.Context(), paths, opt, .07)
	if err != nil || len(got) != 2 || len(got[1]) != 4 || got[1][0] != (point{6, .05}) || got[1][3] != (point{3, .05}) {
		t.Fatalf("open ends must meet the retained stroke, not split at seam: %v, %v", got, err)
	}
}

func TestFragmentJoinDirection(t *testing.T) {
	for _, tc := range []struct {
		next []point
		want int
	}{
		{[]point{{.35, 0}, {.65, 0}}, 1},
		{[]point{{.3, .05}, {.6, .05}}, 2},
		{[]point{{.3, 0}, {.3, .3}}, 2},
		{[]point{{.35, 0}, {.1, 0}}, 2},
	} {
		got, err := assemblePolylines(context.Background(), [][]point{{{0, 0}, {.3, 0}}, tc.next}, .1, nil)
		if err != nil || len(got) != tc.want {
			t.Fatalf("join %v: %v, %v", tc.next, got, err)
		}
	}
}

func TestAdaptiveInkAndPhotoScaling(t *testing.T) {
	src := image.NewNRGBA(image.Rect(3, 5, 2003, 9))
	for y := 5; y < 9; y++ {
		src.SetNRGBA(3, y, color.NRGBA{A: 255})
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, src); err != nil {
		t.Fatal(err)
	}
	img, err := decodeTraceImage(&encoded)
	if err != nil || img.Bounds().Dx() != 2000 {
		t.Fatalf("lost source resolution: %v", err)
	}
	var c scaleCache
	opt := traceTestOptions(modeAnimeLineHatch)
	get := func(side int) image.Image {
		im, e := c.get(context.Background(), img, side, opt)
		if e != nil {
			t.Fatal(e)
		}
		return im
	}
	ink := get(500)
	if ink.Bounds() != image.Rect(0, 0, 500, 1) || get(500) != ink {
		t.Fatal("bad aspect or cache miss")
	}
	opt.Mode = modeRealisticSketch
	photo := get(500)
	a, _, _, _ := ink.At(0, 0).RGBA()
	p, _, _, _ := photo.At(0, 0).RGBA()
	if a >= p || p/257 != 191 {
		t.Fatalf("ink %d photo %d", a/257, p/257)
	}
	if get(2000) != img {
		t.Fatal("native resolution copied")
	}
}

func TestDecodeTraceImageFormats(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 32, 24))
	img.Set(12, 10, color.Black)
	for _, tc := range []struct {
		name   string
		encode func(*bytes.Buffer) error
	}{
		{"jpeg", func(b *bytes.Buffer) error { return jpeg.Encode(b, img, nil) }},
		{"png", func(b *bytes.Buffer) error { return png.Encode(b, img) }},
		{"gif", func(b *bytes.Buffer) error { return gif.Encode(b, img, nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := tc.encode(&b); err != nil {
				t.Fatal(err)
			}
			got, err := decodeTraceImage(&b)
			if err != nil {
				t.Fatal(err)
			}
			if got.Bounds() != img.Bounds() {
				t.Fatalf("bounds %v", got.Bounds())
			}
		})
	}
}

func TestDecodeTraceImagePixelLimitAndCorruption(t *testing.T) {
	if _, err := decodeTraceImage(bytes.NewReader(pngIHDR(6000, 6000))); err == nil || !strings.Contains(err.Error(), "exceed limit") {
		t.Fatalf("oversized PNG error = %v", err)
	}
	if _, err := decodeTraceImage(strings.NewReader("not an image")); err == nil {
		t.Fatal("corrupt image accepted")
	}
}

func pngIHDR(w, h uint32) []byte {
	var b bytes.Buffer
	b.Write([]byte{137, 80, 78, 71, 13, 10, 26, 10})
	chunk := make([]byte, 13)
	binary.BigEndian.PutUint32(chunk, w)
	binary.BigEndian.PutUint32(chunk[4:], h)
	chunk[8], chunk[9], chunk[10], chunk[11], chunk[12] = 8, 2, 0, 0, 0
	binary.Write(&b, binary.BigEndian, uint32(len(chunk)))
	b.WriteString("IHDR")
	b.Write(chunk)
	crc := crc32.ChecksumIEEE(append([]byte("IHDR"), chunk...))
	binary.Write(&b, binary.BigEndian, crc)
	return b.Bytes()
}
