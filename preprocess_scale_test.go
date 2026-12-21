package main

import (
	"context"
	"image"
	"image/color"
	"math"
	"testing"
)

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
