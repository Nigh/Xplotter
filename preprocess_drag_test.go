package main

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPreprocessDragShowsOnlyLiveUnderlayAndRestoresLayers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	src := image.NewGray(image.Rect(0, 0, 64, 64))
	draw.Draw(src, src.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(src, image.Rect(8, 8, 56, 56), image.Black, image.Point{}, draw.Src)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.openStyle.Set(false)
		a.image.Set(src)
		a.imageX.Set(78)
		a.imageY.Set(78)
		a.imageScale.Set(100)
		a.showClasses.Set(true)
		a.showUnderlay.Set(false)
		a.showHatches.Set(false)
		a.showContours.Set(false)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			settingsPanel(a)
			a.canvas = ui.Box().Style(s.Grow(1)).Draw(func(p *ui.Painter, r ui.Rect) { drawPlotPreview(a, p, r) })
		})
		watchPreviewRepaint(a)
		watchPreviewCalculation(a)
	}, 720, 920)
	defer tt.Close()
	defer a.closeLife()
	settle := func(previous *ui.Bitmap) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			tt.Frame()
			if previous != nil && a.underlayBitmap.Peek() != previous || previous == nil && !a.previewBusy.Peek() {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("preview worker did not publish its frame")
			}
			time.Sleep(time.Millisecond)
		}
	}
	pixel := func() color.RGBA {
		p := a.canvas.Bounds().Center()
		return tt.Image().RGBAAt(int(p.X), int(p.Y))
	}
	settle(nil)
	slider, ok := tt.AccessByRole(ui.RoleSlider, "亮度")
	if !ok || slider.Bounds.Empty() {
		t.Fatal("missing brightness slider")
	}
	classified := pixel()
	if int(classified.G)-int(classified.R) < 30 {
		t.Fatalf("expected colored fill classification, got %v", classified)
	}
	center := slider.Bounds.Center()
	tt.PressButton(center, 0, 1)
	gray := pixel()
	if gray.R >= 180 || gray.G > gray.R+5 {
		t.Fatalf("press without movement did not replace classification with processed black: %v", gray)
	}
	tt.CancelPress()
	if pixel() != classified {
		t.Fatal("cancel did not immediately restore classification")
	}

	a.finalPreview.Set(true)
	tt.Frame()
	original := pixel()
	if original.R > 5 || original.G > 5 || original.B > 5 {
		t.Fatalf("no final layers selected: expected black original, got %v", original)
	}
	tt.PressButton(center, 0, 1)
	if pixel() != gray {
		t.Fatal("final preview suppressed the held slider's underlay")
	}
	to := center
	to.X += slider.Bounds.W * .15
	previous := a.underlayBitmap.Peek()
	tt.MoveTo(to)
	settle(previous)
	if got := pixel(); got.R <= gray.R+20 || got.R >= 245 || got.G > got.R+5 {
		t.Fatalf("brightness did not update the held preview: %v to %v", gray, got)
	}
	to.X = slider.Bounds.X + slider.Bounds.W + 10
	tt.MoveTo(to)
	tt.ReleaseButton(to, 0)
	if pixel() != original || !a.finalPreview.Peek() || !a.showClasses.Peek() || a.showUnderlay.Peek() || a.showContours.Peek() || a.showHatches.Peek() {
		t.Fatal("release outside the slider did not restore the selected layers")
	}
	settle(nil)
	a.finalPreview.Set(false)
	tt.Frame()
	if a.previewBusy.Peek() || pixel() != original || len(a.preview.Peek().Paths) != 0 {
		t.Fatal("empty trace should display original without stale classification or output paths")
	}

	a.layers = []artworkLayer{{src: src, x: 78, y: 78, w: 100, h: 100}}
	a.selected.Set(0)
	a.border.Set(imageBorder{enabled: true, linked: true, left: 2, right: 2, top: 2, bottom: 2})
	a.brightness.Set(.25)
	a.layersChanged()
	settle(nil)
	tt.PressButton(center, 0, 1)
	for _, fraction := range []float32{.15, .2, .25} {
		to.X = center.X + slider.Bounds.W*fraction
		tt.MoveTo(to)
		if got := pixel(); got.R < 20 {
			t.Fatalf("bordered preview flashed back to black original: %v", got)
		}
	}
	tt.ReleaseButton(to, 0)
}

func TestPreviewFallbackColorRotationAndAlpha(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.canvas = ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) { drawPlotPreview(a, p, r) })
		watchPreviewRepaint(a)
	}, 512, 512)
	defer tt.Close()
	defer a.closeLife()

	importLayer := func(src image.Image) {
		a.finishImport(a.importVersion, "color.png", src, nil)
		a.imageX.Set(78)
		a.imageY.Set(78)
		a.imageScale.Set(100)
	}
	red := image.NewRGBA(image.Rect(0, 0, 16, 16))
	draw.Draw(red, red.Bounds(), image.NewUniform(color.RGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	importLayer(red)
	blue := image.NewNRGBA(image.Rect(0, 0, 1024, 1024))
	draw.Draw(blue, image.Rect(0, 0, 512, 1024), image.NewUniform(color.NRGBA{B: 255, A: 128}), image.Point{}, draw.Src)
	importLayer(blue)
	if w, h := a.thumbnails[blue].bitmap.Size(); w != 640 || h != 640 {
		t.Fatalf("thumbnail dimensions %d x %d", w, h)
	}
	a.rotateSteps.Set(1)
	a.previewBusy.Set(true)
	a.finalPreview.Set(true)
	a.showUnderlay.Set(false)
	a.previewZoom.Set(1.5)
	a.previewPanX, a.previewPanY = 10, 15
	sample := func() (color.RGBA, color.RGBA) {
		a.canvas.Repaint()
		tt.Frame()
		img := tt.Image()
		cfg := a.plotConfig()
		bed := a.previewBed(a.canvas.Bounds(), cfg.BedSize)
		box := a.activeLayer().box(bed, cfg.placementOffset())
		x := int(box.Center().X)
		return img.RGBAAt(x, int(box.Y+box.H/4)), img.RGBAAt(x, int(box.Y+3*box.H/4))
	}
	for _, held := range []bool{false, true} {
		a.preprocessHeld.Set(held)
		top, bottom := sample()
		if top.R < 110 || top.R > 200 || top.B < 110 || top.B > 200 || top.G > 5 || bottom.R < 250 || bottom.B > 5 || bottom.G > 5 {
			t.Fatalf("held=%v: expected purple above red, got %v and %v", held, top, bottom)
		}
	}
	a.preprocessHeld.Set(false)
	a.previewBusy.Set(false)
	a.finalPreview.Set(false)
	a.showContours.Set(false)
	a.showHatches.Set(true)
	a.showTravel.Set(false)
	a.showClasses.Set(false)
	lines := [][]point{{{90, 90}, {120, 90}}}
	a.preview.Set(plotPreview{Paths: lines, ContourPaths: lines})
	if top, _ := sample(); top.B < 110 || top.R > 200 {
		t.Fatalf("selected hatches absent, lost original: %v", top)
	}
	a.showContours.Set(true)
	if top, _ := sample(); top.G < 240 {
		t.Fatalf("available contours should replace original: %v", top)
	}
	a.preview.Set(plotPreview{})
	a.deleteLayer()
	if _, ok := a.thumbnails[blue]; ok {
		t.Fatal("deleted layer retained thumbnail")
	}
	if top, _ := sample(); top.R < 250 || top.B > 5 || len(a.preview.Peek().Paths) != 0 {
		t.Fatalf("stale fallback after deletion: %v", top)
	}
}
