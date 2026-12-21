package main

import (
	"context"
	"image"
	"os"
	"testing"
)

func drawingImage(b *testing.B) image.Image {
	f, err := os.Open("_test.png")
	if os.IsNotExist(err) {
		b.Skip("_test.png not present")
	}
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	img, err := decodeTraceImage(f)
	if err != nil {
		b.Fatal(err)
	}
	return img
}

func BenchmarkDrawingEdges(b *testing.B) {
	img, err := scaleRaster(b.Context(), drawingImage(b), 640, true, false)
	if err != nil {
		b.Fatal(err)
	}
	r, err := buildTraceRaster(b.Context(), img, defaultPreprocessOptions())
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		chromaEdgeMask(b.Context(), r, 80)
	}
}

func BenchmarkDrawingTrace(b *testing.B) {
	img := drawingImage(b)
	for _, mode := range []traceMode{modeAnimeSkeleton, modeAnimeLineHatch, modeAnimeFlow, modeRealisticSketch} {
		b.Run(string(mode), func(b *testing.B) {
			opt := traceTestOptions(mode)
			opt.WidthMM, opt.HeightMM = 40, 50
			b.ReportAllocs()
			for b.Loop() {
				paths, err := trace(context.Background(), img, opt)
				if err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(float64(len(paths)), "paths/op")
			}
		})
	}
}
