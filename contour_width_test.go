package main

import (
	"context"
	"image"
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestFixedContourSpacing(t *testing.T) {
	for n := 1; n <= 3; n++ {
		opt := traceTestOptions(modeAnimeLineHatch)
		opt.WidthMM, opt.HeightMM, opt.PenWidthMM, opt.ContourPasses = 100, 100, .45, n
		art := svgArtwork{Width: 100, Height: 100, Paths: [][]point{{{10, 80}, {40, 40}}, {{0, 0}, {100, 0}}, {{20, 20}, {80, 20}, {80, 80}, {20, 80}, {20, 20}}}}
		got, err := traceSVGPaths(context.Background(), art, opt, 0)
		if err != nil || len(got) != 3*n {
			t.Fatalf("%d passes: %v %v", n, got, err)
		}
		for j := range n {
			offset := (float64(j) - float64(n-1)/2) * opt.PenWidthMM
			for k, p := range got[j] {
				ref := art.Paths[0][k]
				delta := point{p.x - ref.x, p.y - (100 - ref.y)}
				if math.Abs(delta.x+.8*offset) > 1e-8 || math.Abs(delta.y-.6*offset) > 1e-8 {
					t.Fatalf("offset = %v, want %g", delta, offset)
				}
			}
			if math.Abs(got[n+j][0].y-(100-float64(n-1-j)*opt.PenWidthMM)) > 1e-8 {
				t.Fatalf("edge lanes: %v", got[n:2*n])
			}
			loop := got[2*n+j]
			if !samePoint(loop[0], loop[len(loop)-1]) || math.Abs(loop[0].x-(20-offset)) > 1e-8 {
				t.Fatalf("open or displaced corner: %v", loop)
			}
		}
	}
}

func TestBitmapContourPassesDoNotMultiplyHatching(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 120, 120))
	for y := range 120 {
		for x := range 120 {
			if x < 20 || y < 20 || x >= 100 || y >= 100 {
				img.Pix[y*img.Stride+x] = 255
			}
		}
	}
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.HatchAngleDeg = 0
	var base, fill int
	for n := 1; n <= 3; n++ {
		opt.ContourPasses = n
		var contours int
		paths, err := traceWithContourCount(context.Background(), img, opt, &contours)
		if err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			base, fill = contours, len(paths)-contours
		}
		if base == 0 || fill == 0 || contours != base*n || len(paths)-contours > fill+2 {
			t.Fatalf("%d passes: %d outlines, %d fills; baseline %d/%d", n, contours, len(paths)-contours, base, fill)
		}
	}
}

func TestPreviewStatusKeepsCanvasBounds(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() { a = newAppState(ui.Current()); previewPanel(a) }, 1100, 900)
	defer tt.Close()
	defer a.closeLife()
	tt.Frame()
	initial := a.canvas.Bounds()
	control, ok := tt.AccessByRole(ui.RoleCheckBox, "分类底图")
	if !ok || control.Bounds.Y >= initial.Y {
		t.Fatal("classification toggle missing above canvas")
	}
	a.image.Set(image.NewGray(image.Rect(0, 0, 40, 40)))
	v := plotPreview{Config: defaultPlotConfig(), Paths: [][]point{{{20, 20}, {30, 30}}}, RegionIDs: []int{2}}
	for i := range 6 {
		a.previewBusy.Set(i%2 == 0)
		if i == 3 {
			v.OutSegments = 4
		}
		if i == 5 {
			a.previewError.Set(strings.Repeat("错误", 300))
		}
		a.preview.Set(v)
		tt.Frame()
		if got := a.canvas.Bounds(); got != initial {
			t.Fatalf("state %d changed canvas: %+v vs %+v", i, got, initial)
		}
	}
}
