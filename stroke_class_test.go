package main

import (
	"context"
	"image"
	"image/draw"
	"math"
	"reflect"
	"testing"
)

func strokeFixture(t *testing.T, shapes ...image.Rectangle) (traceRaster, traceOptions) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 100, 64))
	for _, box := range shapes {
		draw.Draw(img, box, image.Black, image.Point{}, draw.Src)
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM, opt.PenWidthMM = 100, 64, 1
	r, err := buildTraceRaster(context.Background(), img, opt.Preprocess)
	if err != nil {
		t.Fatal(err)
	}
	return r, opt
}

func TestPressureClassBitmap(t *testing.T) {
	r := traceRaster{w: 6, h: 5, lum: make([]float64, 30)}
	classes := make([]uint8, len(r.lum))
	excluded := make([]bool, len(classes))
	opt := traceOptions{Pressure: pressureTones{Count: 4, Gray: [4]int{0, 40, 120, 200}}}
	for x, lum := range []float64{19, 21, 120, 200} {
		i := r.w + x + 1
		classes[i], r.lum[i] = classFill, lum
		classes[i+r.w], r.lum[i+r.w] = classStroke, lum
		classes[i+2*r.w], r.lum[i+2*r.w] = classText, lum
	}
	classes[2*r.w+4] = classPaper
	excluded[2*r.w+3], excluded[3*r.w+3] = true, true

	plain := classBitmap(r, classes)
	img := pressureClassBitmap(r, classes, excluded, opt)
	if img.Bounds() != plain.Bounds() || img.At(3, 1) != plain.At(3, 1) {
		t.Fatal("pressure overlay changed bounds or colored paper")
	}
	for x, want := range pressureColors {
		if got := img.At(x, 0); got != want {
			t.Fatalf("fill at x=%d: got %v, want %v", x, got, want)
		}
	}
	for y := 1; y <= 2; y++ {
		if img.At(2, y) != plain.At(2, y) || img.At(0, y) == img.At(1, y) {
			t.Fatalf("row %d lost excluded ink or printable pressure distinction", y)
		}
	}
	if img.At(0, 1) == img.At(0, 2) || img.At(0, 1) == img.At(0, 0) || img.At(0, 2) == img.At(0, 0) {
		t.Fatal("same pressure obscured stroke, text or fill classification")
	}

	opt.Pressure.Count = 1
	if !reflect.DeepEqual(pressureClassBitmap(r, classes, nil, opt), plain) {
		t.Fatal("single pressure changed classification overlay")
	}
}

func TestStrokeStylePreservesFillAndReplacesDoubleEdges(t *testing.T) {
	r, opt := strokeFixture(t, image.Rect(5, 10, 85, 19), image.Rect(10, 30, 42, 60))
	original := [][]point{{{5, 54}, {85, 54}}, {{5, 45}, {85, 45}}, {{10, 34}, {42, 34}}}
	paths, excluded, classes, err := classifyStrokes(context.Background(), r, opt, original)
	if err != nil || excluded != nil || !reflect.DeepEqual(paths, original) {
		t.Fatalf("classification alone changed the drawing: %v %v", paths, err)
	}
	ink, fill := 15*r.w+21, 41*r.w+21
	if classes[ink] != classStroke || classes[fill] != classFill || classes[0] != classPaper {
		t.Fatalf("stroke, fill, sentinel: %v %v %v", classes[ink], classes[fill], classes[0])
	}
	bitmap := classBitmap(r, classes)
	if bitmap.Bounds() != image.Rect(0, 0, 100, 64) || bitmap.At(20, 10) == bitmap.At(20, 9) || bitmap.At(20, 14) == bitmap.At(20, 40) {
		t.Fatal("class overlay is shifted or lacks contrast")
	}
	opt.RegionAngle = "按色相"
	paths, excluded, _, err = classifyStrokes(context.Background(), r, opt, original)
	if err != nil || !reflect.DeepEqual(paths, original) || !excluded[ink] || excluded[fill] {
		t.Fatalf("region mode must exclude only ink and preserve contours: %v %v", paths, err)
	}
	opt.StrokeStyle = "居中单线"
	paths, excluded, _, err = classifyStrokes(context.Background(), r, opt, original)
	if err != nil || len(paths) != 2 || !reflect.DeepEqual(paths[0], original[2]) || !excluded[ink] || excluded[fill] {
		t.Fatalf("unexpected single-line drawing: %v %v", paths, err)
	}
	for _, p := range paths[1] {
		if math.Abs(p.y-49.5) > .51 {
			t.Fatalf("stroke not centered: %v", p)
		}
	}
}

func TestStrokeAdaptiveOffsetsRespectWidthAndCrossings(t *testing.T) {
	r, opt := strokeFixture(t, image.Rect(5, 20, 50, 29), image.Rect(50, 24, 95, 25), image.Rect(22, 5, 31, 45))
	opt.StrokeStyle = "自适应多线"
	paths, _, _, err := classifyStrokes(context.Background(), r, opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	var thick, thin, junction []float64
	cuts := map[float64]*[]float64{15: &thick, 70: &thin, 26.5: &junction}
	for _, line := range paths {
		for i, a := range line[1:] {
			b := line[i]
			if r.lum[hatchPixelIndex(r, a.x, opt.HeightMM-a.y, opt.WidthMM, opt.HeightMM)] > 0 {
				t.Fatalf("offset left ink at %v", a)
			}
			if math.Abs(a.x-b.x) <= math.Abs(a.y-b.y) {
				continue
			}
			for x, hits := range cuts {
				if min(a.x, b.x) <= x && max(a.x, b.x) > x {
					*hits = append(*hits, a.y)
				}
			}
		}
	}
	if len(thin) != 1 || len(junction) != 1 || len(thick) < 3 || len(thick)%2 != 1 {
		t.Fatalf("expected paired passes only on wide spans; thick %v, thin %v, crossing %v", thick, thin, junction)
	}
	var sum float64
	for _, y := range thick {
		sum += y - 39.5
	}
	if math.Abs(sum) > .01 {
		t.Fatalf("offsets not symmetric: %v", thick)
	}
}

func TestStrokeProtectedTextKeepsCountersAndDetachedDot(t *testing.T) {
	var shapes []image.Rectangle
	for _, x := range []int{10, 30, 50} {
		shapes = append(shapes, image.Rect(x, 15, x+3, 36), image.Rect(x+11, 15, x+14, 36))
		for _, y := range []int{15, 24, 33} {
			shapes = append(shapes, image.Rect(x, y, x+14, y+3))
		}
	}
	r, opt := strokeFixture(t, append(shapes, image.Rect(12, 9, 15, 12), image.Rect(80, 16, 98, 40))...)
	opt.ProtectText = true
	paths, excluded, classes, err := classifyStrokes(context.Background(), r, opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []image.Point{{10, 16}, {31, 32}, {56, 25}, {13, 10}} {
		i := (p.Y+1)*r.w + p.X + 1
		if classes[i] != classText || !excluded[i] {
			t.Fatalf("unprotected text at %v, class %d", p, classes[i])
		}
	}
	if classes[21*r.w+17] != classPaper || excluded[21*r.w+17] || excluded[21*r.w+90] {
		t.Fatal("text swallowed paper or an independent color block")
	}
	dot, body := false, false
	for _, line := range paths {
		for _, p := range line {
			dot = dot || p.y > 51
			body = body || p.y < 49
			if r.lum[hatchPixelIndex(r, p.x, opt.HeightMM-p.y, opt.WidthMM, opt.HeightMM)] > 0 {
				t.Fatalf("stroke entered counter at %v", p)
			}
		}
	}
	if !dot || !body {
		t.Fatalf("dot or body lost: %v", paths)
	}
}

func TestStrokeCorrectionUsesTopLeftAndSplitsSimplifiedEdge(t *testing.T) {
	r, opt := strokeFixture(t, image.Rect(35, 4, 65, 23), image.Rect(35, 41, 65, 60))
	opt.Override, opt.OverrideClass = rect{.3, 0, .7, .5}, classText
	original := [][]point{{{0, 54}, {100, 54}}}
	paths, excluded, classes, err := classifyStrokes(context.Background(), r, opt, original)
	if err != nil {
		t.Fatal(err)
	}
	if classes[11*r.w+51] != classText || !excluded[11*r.w+51] || classes[51*r.w+51] != classFill || excluded[51*r.w+51] || classes[2*r.w+51] != classPaper {
		t.Fatal("correction flipped, filled paper, or exceeded the selection")
	}
	if len(paths) < 3 || paths[0][0].x != 0 || paths[0][len(paths[0])-1].x >= 35 || paths[1][0].x <= 65 || paths[1][len(paths[1])-1].x != 100 {
		t.Fatalf("long source segment not split around replacement: %v", paths)
	}
}
