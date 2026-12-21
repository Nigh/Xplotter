package main

import (
	"context"
	"math"
	"strings"
	"testing"
)

func TestSVGPhysicalCurveTolerance(t *testing.T) {
	art, err := decodeSVG(strings.NewReader(`<svg viewBox="0 0 20 20">
		<g transform="rotate(90 10 10)">
			<circle cx="6" cy="5" r="3"/>
			<ellipse transform="matrix(1 .3 .4 1 0 0)" cx="7" cy="4" rx="3" ry="2"/>
			<path d="M2 5 A4 2 0 0 1 10 5 M2 6 C2 2 6 2 6 6 s4 4 4 0 Q12 2 14 6 t4 0"/>
		</g></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	opt := traceOptions{WidthMM: 260, HeightMM: 110}
	opt.Preprocess.RotateSteps = 1
	const tol = .015
	paths, err := traceSVGPaths(context.Background(), art, opt, tol)
	if err != nil || len(paths) != 4 {
		t.Fatalf("got %d paths, err %v", len(paths), err)
	}
	// Two quarter-turns, unequal physical scales, and the plotter's Y flip.
	check := func(index int, x, y float64) {
		p := point{(20 - x) * 13, y * 5.5}
		line := paths[index]
		d := math.Inf(1)
		for i := 1; i < len(line); i++ {
			d = min(d, segmentDistanceSquared(p, line[i-1], line[i]))
		}
		if !(d <= tol*tol) {
			t.Fatalf("path %d misses %+v by %g mm", index, p, math.Sqrt(d))
		}
	}
	for i := 0; i <= 512; i++ {
		u := float64(i) / 512
		s, c := math.Sincos(2 * math.Pi * u)
		check(0, 6+3*c, 5+3*s)
		x, y := 7+3*c, 4+2*s
		check(1, x+.4*y, .3*x+y)
		s, c = math.Sincos(math.Pi * u)
		check(2, 6-4*c, 5-2*s)
		x = 4 * u * u * (3 - 2*u)
		y = u * (1 - u)
		check(3, 2+x, 6-12*y)
		check(3, 6+x, 6+12*y)
		check(3, 10+4*u, 6-8*y)
		check(3, 14+4*u, 6+8*y)
	}
}

func TestSVGCircleResamplesAtOutputScale(t *testing.T) {
	art, err := decodeSVG(strings.NewReader(`<svg viewBox="0 0 2 2"><circle cx="1" cy="1" r="1"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	for _, diameter := range []float64{2, 200} {
		opt := traceOptions{WidthMM: diameter, HeightMM: diameter}
		paths, err := traceSVGPaths(context.Background(), art, opt, 0)
		if err != nil || len(paths) != 1 {
			t.Fatalf("got %d paths, err %v", len(paths), err)
		}
		line := paths[0]
		if line[0] != line[len(line)-1] {
			t.Fatal("circle does not close exactly")
		}
		r := diameter / 2
		for i := 1; i < len(line); i++ {
			a, b := line[i-1], line[i]
			d := math.Hypot((a.x+b.x)/2-r, (a.y+b.y)/2-r)
			if math.Abs(r-d) > minArcToleranceMM {
				t.Fatalf("diameter %g: chord error %g mm", diameter, math.Abs(r-d))
			}
		}
	}
	_, err = traceSVGPaths(context.Background(), art, traceOptions{WidthMM: 1e12, HeightMM: 1e12}, .01)
	if err == nil {
		t.Fatal("accepted a curve exceeding the output point budget")
	}
}

func TestSVGCollinearCubicRetainsReversals(t *testing.T) {
	art, err := decodeSVG(strings.NewReader(`<svg viewBox="0 0 10 10"><path d="M5 5 C10 5 0 5 5 5"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	paths, err := traceSVGPaths(context.Background(), art, traceOptions{WidthMM: 100, HeightMM: 100}, .01)
	if err != nil || len(paths) != 1 {
		t.Fatalf("got %d paths, err %v", len(paths), err)
	}
	lo, hi := 50.0, 50.0
	for _, p := range paths[0] {
		lo, hi = min(lo, p.x), max(hi, p.x)
	}
	if lo > 36 || hi < 64 {
		t.Fatalf("lost cubic turnaround: x range [%g, %g]", lo, hi)
	}
}

func TestSVGRejectsInvalidTrailerAndExcessivePreview(t *testing.T) {
	const valid = `<svg viewBox="0 0 1 1"><line x2="1"/></svg>`
	for _, input := range []string{
		valid + `<!--`, valid + `<!DOCTYPE svg>`, valid + `<svg/>`,
		`<svg viewBox="0 0 1 1"><circle r="1" transform="scale(1e12)"/></svg>`,
	} {
		if _, err := decodeSVG(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted invalid SVG %q", input)
		}
	}
}
