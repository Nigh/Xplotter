package main

import (
	"context"
	"math"
	"slices"
	"testing"
)

func TestWideGaussianImpulse(t *testing.T) {
	const w, h = 139, 127
	src := make([]float64, w*h)
	src[h/2*w+w/2] = 1
	for _, sigma := range []float64{7, 17.92} {
		blur, err := separableGaussian(t.Context(), src, w, h, sigma)
		if err != nil {
			t.Fatal(err)
		}
		var mass, vx, vy float64
		for i, v := range blur {
			x, y := i%w-w/2, i/w-h/2
			mass += v
			vx += v * float64(x*x)
			vy += v * float64(y*y)
		}
		if math.Abs(mass-1) > 1e-10 || math.Abs(vx-vy) > 1e-9 || math.Abs(vx/(sigma*sigma)-1) > .06 {
			t.Fatalf("sigma %g: mass=%g, variance=(%g,%g)", sigma, mass, vx, vy)
		}
		if src[h/2*w+w/2] != 1 {
			t.Fatal("blur modified source luminance")
		}
	}
}

func TestWideGaussianOriginalBudget(t *testing.T) {
	// A shallow panorama can require a much larger ring than the image.
	src := make([]float64, 200000)
	if _, err := separableGaussian(t.Context(), src, len(src), 1, 200); err == nil {
		t.Fatal("unbounded panorama blur")
	}
}

func TestWideGaussianClampsShortAxes(t *testing.T) {
	src := []float64{10, 40, 60, 90}
	row, err := separableGaussian(t.Context(), src, len(src), 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	col, err := separableGaussian(t.Context(), src, 1, len(src), 7)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range row {
		if math.Abs(v-col[i]) > 1e-10 || math.Abs(v+row[len(row)-1-i]-100) > 1e-10 || (i > 0 && v <= row[i-1]) {
			t.Fatalf("asymmetric or flattened blur: row=%v, column=%v", row, col)
		}
	}
}

func TestThinReactivatesInteriorAndRetainsOtherPhase(t *testing.T) {
	// With west and south fixed, the center is deletable only in phase two.
	m := []bool{false, false, false, true, true, false, false, true, false}
	if err := thin(t.Context(), m, 3, 3); err != nil {
		t.Fatal(err)
	}
	if m[4] || !m[3] || !m[7] {
		t.Fatalf("wrong corner after thinning: %v", m)
	}
	const w, h = 65, 21
	m = make([]bool, w*h)
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			m[y*w+x] = true
		}
	}
	if err := thin(t.Context(), m, w, h); err != nil {
		t.Fatal(err)
	}
	for y := range h {
		for x := h; x < w-h; x++ {
			if m[y*w+x] != (y == h/2) {
				t.Fatalf("thick stroke did not converge to its centerline at (%d,%d)", x, y)
			}
		}
	}
}

func TestAdaptiveSkeletonOutlinesFillButReinforcesStroke(t *testing.T) {
	const w, h = 164, 150
	r := traceRaster{w: w, h: h, lum: make([]float64, w*h)}
	for i := range r.lum {
		x, y := i%w, i/w
		switch {
		case x >= 20 && x <= 144 && (y >= 20 && y <= 76 || y >= 104 && y <= 128):
			r.lum[i] = 48
		case x >= 152 && x <= 158 && y >= 20 && y <= 80:
			r.lum[i] = 96 // Midtone puts the dark gray inside the Otsu core.
		default:
			r.lum[i] = 255
		}
	}
	mask, err := adaptiveSkeletonMask(t.Context(), r, 240)
	if err != nil {
		t.Fatal(err)
	}
	var crossings []int
	for y := range h {
		if mask[y*w+w/2] {
			crossings = append(crossings, y)
		}
	}
	if len(crossings) != 3 || crossings[0] > 32 || crossings[1] < 64 || crossings[2] != 116 {
		t.Fatalf("want two fill boundaries and one stroke centerline, got rows %v", crossings)
	}
}

func TestRasterFiltersRespectCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := traceRaster{w: 5, h: 5, lum: make([]float64, 25)}
	if _, err := separableGaussian(ctx, r.lum, r.w, r.h, 7); err != context.Canceled {
		t.Fatalf("wide blur: %v", err)
	}
	if _, err := adaptiveSkeletonMask(ctx, r, 50); err != context.Canceled {
		t.Fatalf("adaptive skeleton: %v", err)
	}
	m := make([]bool, 25)
	m[6], m[7], m[11], m[12] = true, true, true, true
	before := slices.Clone(m)
	if err := thin(ctx, m, r.w, r.h); err != context.Canceled || !slices.Equal(before, m) {
		t.Fatalf("canceled thinning: mask=%v, err=%v", m, err)
	}
}
