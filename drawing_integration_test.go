package main

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestIslandDrawingDoesNotRevisitOrBridgeWhite(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 200))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	ink := image.NewUniform(color.Gray{Y: 45})
	for _, x := range []int{10, 110} {
		draw.Draw(img, image.Rect(x, 30, x+80, 170), ink, image.Point{}, draw.Src)
	}
	draw.Draw(img, image.Rect(36, 70, 64, 130), image.White, image.Point{}, draw.Src)
	opt := traceTestOptions(modeAnimeLineHatch)
	opt.WidthMM, opt.HeightMM = 100, 100
	opt.CrossHatch = true
	opt.RegionAngle = "固定"
	opt.HatchAngleDeg = 0
	var details traceDetails
	var n int
	ctx := context.Background()
	paths, err := new(scaleCache).traceArtwork(ctx, img, opt, &n, &details)
	if err != nil {
		t.Fatal(err)
	}
	cfg := defaultPlotConfig()
	cfg.ImageWidth, cfg.ImageHeight, cfg.ImageScale = 100, 100, 100
	p, err := prepareRegions(ctx, paths, n, cfg, details.ids, details.levels, true)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	last := 0
	for i, id := range p.RegionIDs {
		if id != last && id != 0 && seen[id] {
			t.Fatalf("region %d revisited", id)
		}
		last = id
		if id == 0 {
			continue
		}
		seen[id] = true
		for j, b := range p.Paths[i][1:] {
			for _, white := range []rect{{46, 17, 54, 83}, {19, 36, 31, 64}} {
				if _, _, _, _, ok := clipSegment(p.Paths[i][j], b, white); ok {
					t.Fatalf("ink crossed white %v: %v", white, p.Paths[i])
				}
			}
		}
	}
	if len(seen) != 2 {
		t.Fatalf("expected two independent regions, got %v", seen)
	}
}

func TestCorrectionDragUsesImageCoordinates(t *testing.T) {
	a := &appState{image: ui.NewSignal[image.Image](image.NewGray(image.Rect(0, 0, 100, 100))), rotateSteps: ui.NewSignal(1), correction: ui.NewSignal(imageCorrection{}), correctionTool: ui.NewSignal("标为文字"), busy: ui.NewSignal(false), sdActive: ui.NewSignal(false)}
	tt := ui.NewTester(func() { a.canvas = ui.Box() }, 300, 300)
	defer tt.Close()
	tt.Frame()
	a.imageDrag = imageDragState{mode: correctionDrag, box: ui.Rect{X: 20, Y: 40, W: 200, H: 100}, start: ui.Point{X: 170, Y: 90}}
	a.applyCorrection(ui.Point{X: 70, Y: 10})
	fix := a.correction.Peek()
	if fix.class != 2 || fix.rotation != 1 || fix.box != (rect{.25, 0, .75, .5}) {
		t.Fatalf("wrong reverse selection: %+v", fix)
	}
}
