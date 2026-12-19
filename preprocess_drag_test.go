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
	paper := pixel()
	tt.PressButton(center, 0, 1)
	if pixel() != gray {
		t.Fatal("final preview suppressed the held slider's underlay")
	}
	to := center
	to.X += slider.Bounds.W * .15
	previous := a.underlayBitmap.Peek()
	tt.MoveTo(to)
	settle(previous)
	if got := pixel(); got.R <= gray.R+20 || got.R >= paper.R || got.G > got.R+5 {
		t.Fatalf("brightness did not update the held preview: %v to %v", gray, got)
	}
	to.X = slider.Bounds.X + slider.Bounds.W + 10
	tt.MoveTo(to)
	tt.ReleaseButton(to, 0)
	if pixel() != paper || !a.finalPreview.Peek() || !a.showClasses.Peek() || a.showUnderlay.Peek() || a.showContours.Peek() || a.showHatches.Peek() {
		t.Fatal("release outside the slider did not restore the selected layers")
	}
	settle(nil)
	a.finalPreview.Set(false)
	tt.Frame()
	if a.previewBusy.Peek() || pixel().R < 245 || len(a.preview.Peek().Paths) != 0 {
		t.Fatal("release reused stale classification or strokes after brightening to white")
	}
}
