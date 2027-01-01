package main

import (
	"context"
	"image"
	"image/color"
	"math"
	"testing"
)

func TestPreprocessProtectBW(t *testing.T) {
	colors := []tracePixel{{}, {8, 10, 12}, {243, 250, 248}, {255, 255, 255}, {12, 12, 12}, {30, 30, 30}, {48, 48, 48}, {0, 96, 160}}
	src := image.NewNRGBA(image.Rect(0, 0, len(colors), 1))
	for x, c := range colors {
		src.SetNRGBA(x, 0, color.NRGBA{c.r, c.g, c.b, 255})
	}
	for _, opt := range []preprocessOptions{{Brightness: 20}, {Brightness: -20}, {Contrast: .5}, {Gamma: 2}} {
		opt.ProtectBW = true
		for _, filtered := range []bool{false, true} {
			if filtered {
				opt.Denoise, opt.Sharpen = 2, 1
			}
			for _, invert := range []bool{false, true} {
				opt.Invert = invert
				r, err := buildTraceRaster(t.Context(), src, opt)
				if err != nil {
					t.Fatal(err)
				}
				if r.pix[0] != colors[3] && !invert || invert && r.pix[0] != colors[0] {
					t.Fatal("paper", r.pix[0])
				}
				preview, err := buildPreprocessPreview(t.Context(), src, opt)
				if err != nil {
					t.Fatal(err)
				}
				layer := image.NewNRGBA(src.Bounds())
				copy(layer.Pix, src.Pix)
				layer.Pix[3] = 87
				if err := processLayer(t.Context(), layer, opt); err != nil {
					t.Fatal(err)
				}
				if layer.Pix[3] != 87 {
					t.Fatal("alpha changed")
				}
				for x, c := range colors {
					i := r.w + 1 + x
					got := r.pix[i]
					if preview.At(x, 0) != (color.NRGBA{got.r, got.g, got.b, 255}) {
						t.Fatal("preview differs from trace", opt, x)
					}
					if invert {
						c = tracePixel{255 - c.r, 255 - c.g, 255 - c.b}
					}
					if x < 5 && got != c {
						t.Fatalf("%+v endpoint %d: %+v want %+v", opt, x, got, c)
					}
					p := layer.NRGBAAt(x, 0)
					if got != (tracePixel{p.R, p.G, p.B}) || math.Abs(r.lum[i]-(.299*float64(p.R)+.587*float64(p.G)+.114*float64(p.B))) > 1e-9 {
						t.Fatal("layer and trace disagree", opt, x)
					}
				}
				if !filtered && !invert && opt.Brightness == 20 {
					for x, want := range []tracePixel{{12, 12, 12}, {56, 56, 56}, {99, 99, 99}, {51, 147, 211}} {
						if got := r.pix[r.w+5+x]; got != want {
							t.Fatal(x, got, want)
						}
					}
				}
			}
		}
	}
	for _, tc := range []struct {
		brightness float64
		x          int
		want       uint8
	}{{20, 0, 51}, {-20, 3, 204}} {
		r, err := buildTraceRaster(t.Context(), src, preprocessOptions{Brightness: tc.brightness})
		if err != nil || r.pix[r.w+1+tc.x].r != tc.want {
			t.Fatal("legacy tone changed", tc, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	opt := defaultPreprocessOptions()
	if _, err := buildTraceRaster(ctx, src, opt); err != context.Canceled {
		t.Fatal(err)
	}
	if err := processLayer(ctx, src, opt); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestPreprocessProtectBWPaths(t *testing.T) {
	a, _, stats, settle := previewEditor(t)
	img := image.NewGray(image.Rect(0, 0, 80, 80))
	for i := range img.Pix {
		if i%80 >= 20 {
			img.Pix[i] = 255
		}
	}
	for i := range 2 {
		a.finishImport(0, "paper", img, nil)
		a.imageScale.Set(40)
		a.imageX.Set(float64(20 + i*100))
		a.imageY.Set(40)
	}
	a.hatch.Set(true)
	a.denoise.Set(0)
	a.brightness.Set(-40)
	a.protectBW.Set(false)
	settle()
	paperInk := func() bool {
		for _, path := range a.preview.Peek().HatchPaths {
			for _, p := range path {
				if p.x > 135 {
					return true
				}
			}
		}
		return false
	}
	if !paperInk() {
		t.Fatal("darkened paper not hatched")
	}
	*stats = geometryStats{}
	a.protectBW.Set(true)
	settle()
	if paperInk() || stats.trace != 1 || len(a.preview.Peek().HatchPaths) == 0 {
		t.Fatal("protected paper or component invalidation", *stats)
	}
}

func TestOriginalResolution(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4800, 48))
	for x := 100; x < 4700; x++ {
		img.SetNRGBA(x, 20, color.NRGBA{R: 255, A: 255})
		img.SetNRGBA(x, 23, color.NRGBA{B: 255, A: 255})
	}
	opt := traceTestOptions(modeAnimeSkeleton)
	opt.WidthMM, opt.HeightMM, opt.PenWidthMM = 100, 1, 2
	opt.Preprocess.Denoise = 0
	var cache scaleCache
	for _, original := range []bool{false, true, false} {
		opt.OriginalResolution = original
		if _, err := cache.trace(t.Context(), img, opt, nil); err != nil {
			t.Fatal(err)
		}
		want := 384
		if original {
			want = 4800
		}
		if cache.scaled.Bounds().Dx() != want || (cache.scaled == img) != original {
			t.Fatal("sampling grid", original, cache.scaled.Bounds())
		}
	}
	opt.OriginalResolution = true
	if traceSide(image.Rect(0, 0, 5000, 5000), opt) != 5000 {
		t.Fatal("automatic pixel budget applied to original")
	}
	scene := sceneFor([]artworkLayer{
		{src: image.NewGray(image.Rect(0, 0, 48, 12)), w: 12, h: 3},
		{src: image.NewNRGBA(image.Rect(0, 0, 40, 80)), w: 8, h: 4, x: 6, pre: preprocessOptions{RotateSteps: 1}},
	})
	raster, _, err := scene.compose(t.Context(), opt, 0, 4096)
	if err != nil || raster.Bounds() != image.Rect(0, 0, 140, 40) {
		t.Fatal("rotated native composite", err, raster)
	}
	scene.layers[1].w, scene.layers[1].h = .01, .005
	if raster, _, err := scene.compose(t.Context(), opt, 0, 4096); err == nil || raster != nil {
		t.Fatal("oversize grid silently reduced")
	}
	d := sheetWorkspace(t, nil)
	d.finishImport(0, "lines.png", img, nil)
	d.setLineArt(true)
	d.denoise.Set(0)
	d.penWidth.Set(2)
	d.imageScale.Set(100)
	d.openPen.Set(true)
	d.settleSheet(t)
	if len(d.preview.Peek().Paths) != 1 {
		t.Fatal("expected merged automatic lines", len(d.preview.Peek().Paths))
	}
	clickHSLPanel(t, d.tt, "按原分辨率处理")
	d.settleSheet(t)
	if len(d.preview.Peek().Paths) != 2 || d.imageInfo.Peek() != "原分辨率处理 · 4800 × 48 px" {
		t.Fatal("missing native detail", len(d.preview.Peek().Paths), d.imageInfo.Peek())
	}
	clickHSLPanel(t, d.tt, "按原分辨率处理")
	d.settleSheet(t)
	if len(d.preview.Peek().Paths) != 1 || d.packets.Len() != 0 {
		t.Fatal("automatic sampling not restored")
	}
}

func TestCompositeRotatedThinLine(t *testing.T) {
	for _, tc := range []struct {
		mode   traceMode
		invert bool
		turns  int
		want   uint32
	}{
		{modeAnimeLineHatch, false, 1, 153}, // One dark column out of four, counted twice.
		{modeAnimeLineHatch, true, -1, 153},
		{modeRealisticSketch, false, 1, 191},
	} {
		img := image.NewGray(image.Rect(0, 0, 15, 10)).SubImage(image.Rect(3, 4, 11, 8)).(*image.Gray)
		for y := 4; y < 8; y++ {
			for x := 3; x < 11; x++ {
				if (x != 3) != tc.invert {
					img.SetGray(x, y, color.Gray{Y: 255})
				}
			}
		}
		pre := preprocessOptions{RotateSteps: tc.turns, Invert: tc.invert}
		scene := sceneFor([]artworkLayer{
			{src: image.NewGray(image.Rect(0, 0, 1, 2)), w: 10, h: 20},
			{src: img, w: 10, h: 20, pre: pre},
		})
		got, _, err := scene.compose(t.Context(), traceTestOptions(tc.mode), 0, 2)
		if err != nil {
			t.Fatal(err)
		}
		if got.Bounds() != image.Rect(0, 0, 1, 2) {
			t.Fatalf("unexpected rotated size: %v", got.Bounds())
		}
		line := 0
		if tc.turns < 0 {
			line = 1
		}
		ink, _, _, _ := got.At(0, line).RGBA()
		paper, _, _, _ := got.At(0, 1-line).RGBA()
		if ink/257 != tc.want || paper != 65535 {
			t.Fatalf("%+v: line %d, paper %d", tc, ink/257, paper/257)
		}
	}
}

func TestCompositeDownsamplePreservesCoverage(t *testing.T) {
	bottom := image.NewRGBA(image.Rect(0, 0, 2, 1))
	for x := range 2 {
		bottom.SetRGBA(x, 0, color.RGBA{R: 255, A: 255})
	}
	top := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for y := range 2 {
		top.SetNRGBA(0, y, color.NRGBA{255, 255, 255, 255})
		top.SetNRGBA(1, y, color.NRGBA{B: 255}) // Invisible color must not leak.
	}
	scene := sceneFor([]artworkLayer{
		{src: bottom, w: 20, h: 10},
		{src: top, w: 20, h: 10, pre: preprocessOptions{Invert: true}},
	})
	for mode, want := range map[traceMode]uint32{modeAnimeLineHatch: 85, modeRealisticSketch: 127} {
		got, _, err := scene.compose(t.Context(), traceTestOptions(mode), 0, 2)
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, a := got.At(0, 0).RGBA()
		if r/257 != want || g != 0 || b != 0 || a != 65535 || got.At(1, 0) != bottom.At(1, 0) {
			t.Fatalf("%s: partial and transparent pixels %v, %v", mode, got.At(0, 0), got.At(1, 0))
		}
	}
}

func TestBilateralClampsPaperAtBandEdges(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 3601, 20)) // Radius five; spans multiple worker bands.
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	r, err := buildTraceRaster(t.Context(), img, preprocessOptions{Denoise: 2})
	if err != nil {
		t.Fatal(err)
	}
	sigma := 2.2 * r.pixelScale()
	for _, p := range []image.Point{{1, 1}, {3, 10}, {6, 11}, {3601, 20}} {
		var total, gray float64
		for dy := -5; dy <= 5; dy++ {
			for dx := -5; dx <= 5; dx++ {
				v := 200.0
				if !image.Pt(p.X-1+dx, p.Y-1+dy).In(img.Bounds()) {
					v = 255
				}
				weight := math.Exp(-0.5 * (float64(dx*dx+dy*dy)/(sigma*sigma) + (v-200)*(v-200)/(46*46)))
				total += weight
				gray += weight * v
			}
		}
		want := uint8(gray/total + .5)
		if got := r.pix[p.Y*r.w+p.X]; got != (tracePixel{want, want, want}) {
			t.Fatalf("at %v: got %+v, want gray %d", p, got, want)
		}
	}
}

func TestUnsharpSinglePixelUsesInvertedBorder(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	img.SetNRGBA(0, 0, color.NRGBA{155, 205, 45, 255})
	r, err := buildTraceRaster(t.Context(), img, preprocessOptions{Invert: true, Sharpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.pix[r.w+1]; got != (tracePixel{175, 88, 255}) {
		t.Fatalf("unsharp color %+v", got)
	}
}

func TestDownsampleCancellationReturnsNoImage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	img, err := scaleRaster(ctx, image.NewRGBA(image.Rect(0, 0, 4, 2)), 2, true, false)
	if img != nil || err != context.Canceled {
		t.Fatalf("image %v, error %v", img, err)
	}
}
