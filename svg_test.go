package main

import (
	"context"
	"math"
	"strings"
	"testing"
)

func TestDecodeSVGPathCommandsAndCurves(t *testing.T) {
	svg := `<?xml version="1.0" encoding="UTF-8"?><svg xmlns="http://www.w3.org/2000/svg" viewBox="10 20 100 80"><path d="M10 20 l10 0 h10 v10 C30 40 40 40 40 30 S50 20 50 30 Q55 40 60 30 T70 30 A10 5 0 0 1 90 30 Z"/></svg>`
	a, err := decodeSVG(strings.NewReader(svg))
	if err != nil {
		t.Fatal(err)
	}
	if a.Width != 100 || a.Height != 80 || len(a.Paths) != 1 || len(a.Paths[0]) < 40 {
		t.Fatalf("unexpected artwork: dimensions %v×%v, paths %d, points %d", a.Width, a.Height, len(a.Paths), len(a.Paths[0]))
	}
	for _, p := range a.Paths[0] {
		if math.IsNaN(p.x) || math.IsNaN(p.y) || math.IsInf(p.x, 0) || math.IsInf(p.y, 0) {
			t.Fatalf("non-finite point: %+v", p)
		}
	}
}

func TestDecodeSVGShapesTransformsAndVisibility(t *testing.T) {
	svg := `<svg width="200" height="100" viewBox="10 20 100 50"><g transform="translate(2 3) scale(2)" style="stroke:black"><rect x="10" y="20" width="5" height="4"/><circle cx="30" cy="30" r="3"/><g visibility="hidden"><line x1="0" y1="0" x2="1" y2="1"/></g><polygon points="1,2 3,4 5,6"/></g></svg>`
	a, err := decodeSVG(strings.NewReader(svg))
	if err != nil {
		t.Fatal(err)
	}
	if a.Width != 100 || a.Height != 50 || len(a.Paths) != 3 {
		t.Fatalf("got dimensions %v×%v and %d paths", a.Width, a.Height, len(a.Paths))
	}
	want := point{12, 23} // transformed by group, then normalized to viewBox origin
	if a.Paths[0][0] != want {
		t.Fatalf("first transformed point = %+v, want %+v", a.Paths[0][0], want)
	}
}

func TestDecodeSVGSeparatesSubpathsAndReadsPhysicalUnits(t *testing.T) {
	a, err := decodeSVG(strings.NewReader(`<svg width="25.4mm" height="12.7mm"><path d="M0 0L10 0 M20 20L30 30"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	if a.Width != 96 || a.Height != 48 || len(a.Paths) != 2 {
		t.Fatalf("dimensions %v×%v, paths %d; want 96×48 and 2 paths", a.Width, a.Height, len(a.Paths))
	}
}

func TestTraceSVGPathsScalesRotatesAndSimplifies(t *testing.T) {
	art := svgArtwork{Width: 100, Height: 50, Paths: [][]point{{{0, 0}, {50, .01}, {100, 0}}}}
	opt := traceOptions{WidthMM: 100, HeightMM: 50}
	paths, err := traceSVGPaths(context.Background(), art, opt, .1)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || len(paths[0]) != 2 {
		t.Fatalf("simplified paths = %v; want one two-point path", paths)
	}

	art.Paths = [][]point{{{0, 0}, {100, 50}}}
	opt.WidthMM, opt.HeightMM = 50, 100
	opt.Preprocess.RotateSteps = 1
	paths, err = traceSVGPaths(context.Background(), art, opt, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0][0] != (point{50, 100}) || paths[0][1] != (point{0, 0}) {
		t.Fatalf("rotated paths = %v; want endpoints (50,100) and (0,0)", paths)
	}
}

func TestDecodeSVGRejectsMalformedUnsafeAndOversized(t *testing.T) {
	for _, svg := range []string{
		`<svg viewBox="0 0 10 10"><path d="M0 0 L"/></svg>`,
		`<svg viewBox="0 0 10 10"><script>alert(1)</script></svg>`,
		`<!DOCTYPE svg [<!ENTITY x "boom">]><svg viewBox="0 0 10 10"><path d="&x;"/></svg>`,
		`<svg viewBox="0 0 0 10"><path d="M0 0L1 1"/></svg>`,
	} {
		if _, err := decodeSVG(strings.NewReader(svg)); err == nil {
			t.Fatalf("accepted invalid SVG: %s", svg)
		}
	}
	if _, err := decodeSVG(strings.NewReader(`<svg viewBox="0 0 100000000 100000000"><path d="M0 0L1 1"/></svg>`)); err == nil {
		t.Fatal("accepted excessive dimensions")
	}
	if _, err := decodeSVG(strings.NewReader(`<svg viewBox="0 0 10 10"><path d="M0 0L1 1"/></svg>` + strings.Repeat(" ", traceMaxBytes))); err == nil {
		t.Fatal("accepted oversized file")
	}
}
