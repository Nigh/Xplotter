package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func waitPreviewFrame(t *testing.T, tt *ui.Tester, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		tt.Frame()
		if ready() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("preview frame timeout")
		}
		time.Sleep(time.Millisecond)
	}
}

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
		a.protectBW.Set(false)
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
	settle := func() { t.Helper(); waitPreviewFrame(t, tt, func() bool { return !a.previewBusy.Peek() }) }
	pixel := func() color.RGBA {
		p := a.canvas.Bounds().Center()
		return tt.Image().RGBAAt(int(p.X), int(p.Y))
	}
	settle()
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
	if gray != (color.RGBA{A: 255}) {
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
	tt.MoveTo(to)
	want := buildToneLUT(a.currentPreprocess())[0]
	waitPreviewFrame(t, tt, func() bool { return pixel() == (color.RGBA{want, want, want, 255}) })
	if got := pixel(); got.R <= gray.R+20 || got.R >= 245 || got.G > got.R+5 {
		t.Fatalf("brightness did not update the held preview: %v to %v", gray, got)
	}
	to.X = slider.Bounds.X + slider.Bounds.W + 10
	tt.MoveTo(to)
	tt.ReleaseButton(to, 0)
	if pixel() != original || !a.finalPreview.Peek() || !a.showClasses.Peek() || a.showUnderlay.Peek() || a.showContours.Peek() || a.showHatches.Peek() {
		t.Fatal("release outside the slider did not restore the selected layers")
	}
	settle()
	a.finalPreview.Set(false)
	tt.Frame()
	if a.previewBusy.Peek() || pixel() != original || len(a.preview.Peek().Paths) != 0 {
		t.Fatal("empty trace should display original without stale classification or output paths")
	}

	a.layers = []artworkLayer{{src: src, x: 78, y: 78, w: 100, h: 100}}
	a.selected.Set(0)
	a.border.Set(imageBorder{enabled: true, linked: true, left: 2, right: 2, top: 2, bottom: 2})
	a.brightness.Set(20)
	a.layersChanged()
	settle()
	slider, _ = tt.AccessByRole(ui.RoleSlider, "亮度")
	center = slider.Bounds.Center()
	to = center
	start := center
	start.X += (slider.Bounds.W - 20) * .1
	tt.PressButton(start, 0, 1)
	for _, fraction := range []float32{.15, .2, .25} {
		to.X = center.X + slider.Bounds.W*fraction
		tt.MoveTo(to)
		if got := pixel(); got.R < 20 {
			t.Fatalf("bordered preview flashed back to black original: %v", got)
		}
	}
	tt.ReleaseButton(to, 0)
	settle()
	if a.underlayBitmap.Peek() != nil || len(a.lastColorParts) > 0 {
		t.Fatal("border retained temporary frame")
	}
}

func TestPreprocessColorPreview(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	colors := []color.RGBA{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}, {80, 120, 160, 255}, {0, 0, 0, 255}, {255, 255, 255, 255}}
	img := image.NewRGBA(image.Rect(0, 0, 120, 60))
	for i, c := range colors {
		draw.Draw(img, image.Rect(i*20, 0, i*20+20, 60), image.NewUniform(c), image.Point{}, draw.Src)
	}
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.penDownZ.Set(1)
		a.denoise.Set(0)
		a.showClasses.Set(true)
		a.penWidth.Set(.8)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() { settingsPanel(a); previewPanel(a) })
		watchPreviewCalculation(a)
		watchPreviewRepaint(a)
	}, 1280, 1050)
	defer tt.Close()
	defer a.closeLife()
	settle := func() { t.Helper(); waitPreviewFrame(t, tt, func() bool { return !a.previewBusy.Peek() }) }
	a.finishImport(0, "color.png", img, nil)
	a.imageScale.Set(120)
	a.imageX.Set(68)
	a.imageY.Set(98)
	settle()
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	slider := func(name string) ui.Rect {
		t.Helper()
		v, ok := tt.AccessByRole(ui.RoleSlider, name)
		if !ok || v.Bounds.Empty() {
			t.Fatal("missing slider", name)
		}
		return v.Bounds
	}
	pixel := func(i int) color.RGBA {
		bed := a.previewBed(a.canvas.Bounds(), 256)
		box := a.activeLayer().box(bed, a.plotConfig().placementOffset())
		return tt.Image().RGBAAt(int(box.X+(float32(i)+.5)*box.W/6), int(box.Center().Y))
	}
	check := func(i int, want color.RGBA) {
		t.Helper()
		c := pixel(i)
		if math.Abs(float64(c.R)-float64(want.R)) > 2 || math.Abs(float64(c.G)-float64(want.G)) > 2 || math.Abs(float64(c.B)-float64(want.B)) > 2 {
			t.Fatalf("block %d: %v want %v", i, c, want)
		}
	}
	output := func() string {
		t.Helper()
		job, err := newPlotJob(a.preview.Peek(), a.clipApproved.Peek())
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err = writeGCode(&buf, job, false); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	a.clipApproved.Set(true)
	before, version, canvas, classified := output(), a.traceVersion, a.canvas.Bounds(), pixel(3)
	b := slider("亮度")
	center := b.Center()
	tt.Press(center, 0)
	for i, c := range colors {
		check(i, c)
	}
	tt.CancelPress()
	if pixel(3) != classified || a.colorPreviewActive() {
		t.Fatal("classification not restored")
	}
	a.playing.Set(true)
	click("锁定彩色预览")
	if !a.colorPreviewActive() || a.playing.Peek() || !tt.HasText("返回路径") || canvas != a.canvas.Bounds() || output() != before || !a.clipApproved.Peek() || a.traceVersion != version {
		t.Fatal("pin changed job, layout or playback", a.previewError.Peek())
	}
	for _, label := range []string{"分类底图", "轮廓", "排线", "空驶", "落笔长度", "底图对照", "纸面等高线", "最终效果预览"} {
		if n, ok := tt.AccessNamed(label); !ok || !n.Disabled {
			t.Fatal("active path switch", label)
		}
	}
	click("返回路径")
	if pixel(3) != classified || output() != before || !a.clipApproved.Peek() || a.traceVersion != version {
		t.Fatal("unlock changed job")
	}
	click("锁定彩色预览")
	tt.Press(center, 0)
	to := center
	for _, f := range []float32{.25, -.18, .3, -.3, .1} {
		to.X = center.X + f*(b.W-20)
		tt.MoveTo(to)
	}
	if a.brightness.Peek() != 20 {
		t.Fatal(a.brightness.Peek())
	}
	bright := color.RGBA{131, 171, 211, 255}
	waitPreviewFrame(t, tt, func() bool { return pixel(3) == bright })
	check(4, colors[4])
	check(5, colors[5])
	tt.Release(to)
	check(3, bright)
	settle()
	check(3, bright)
	if a.underlayBitmap.Peek() != nil || len(a.lastColorParts) > 0 {
		t.Fatal("completed frame retained quick data")
	}
	tt.Press(to, 0)
	tt.MoveTo(ui.Point{X: center.X + 80, Y: center.Y})
	tt.MoveTo(center)
	tt.Release(center)
	settle()
	check(3, colors[3])
	if a.previewBusy.Peek() || a.underlayBitmap.Peek() != nil {
		t.Fatal("stale quick frame after fast release")
	}
	for _, label := range []string{"对比度", "Gamma（中间调）", "保边降噪", "细节锐化"} {
		r := slider(label)
		from := r.Center()
		to := from
		to.X += r.W * .1
		tt.Press(from, 0)
		tt.MoveTo(to)
		if !a.preprocessHeld.Peek() {
			t.Fatal(label, "not held")
		}
		tt.Release(to)
		settle()
		check(4, colors[4])
		check(5, colors[5])
		if !a.colorPreviewActive() || a.preprocessHeld.Peek() {
			t.Fatal(label, "pin lost")
		}
	}
	click("重置")
	settle()
	check(3, colors[3])
	click("黑白反色")
	settle()
	check(3, color.RGBA{175, 135, 95, 255})
	check(4, colors[5])
	check(5, colors[4])
	click("图像前处理")
	if !a.colorPreviewActive() {
		t.Fatal("collapse cleared pin")
	}
	p := canvas.Center()
	tt.Drag(p, ui.Point{X: p.X + 20, Y: p.Y + 10})
	if a.imageX.Peek() != 68 || a.imageY.Peek() != 98 || a.previewPanX == 0 {
		t.Fatal("color drag moved artwork")
	}
	click("返回路径")
	if !a.showClasses.Peek() || a.colorPreviewActive() {
		t.Fatal("failed to restore class mode")
	}
}

func TestPreprocessColorComponents(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	add := func(c color.NRGBA, x float64) {
		img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
		draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
		a.finishImport(a.importVersion, "same.png", img, nil)
		a.imageX.Set(x)
		a.imageY.Set(80)
		a.imageScale.Set(60)
		a.denoise.Set(0)
	}
	pixel := func(x float64) color.RGBA {
		bed := a.previewBed(a.canvas.Bounds(), 256)
		p := previewPoint(point{x, 110}, bed.x, bed.y, bed.scale, bed.size)
		return tt.Image().RGBAAt(int(p[0]), int(p[1]))
	}
	add(color.NRGBA{R: 255, A: 255}, 30)
	add(color.NRGBA{B: 255, A: 128}, 30)
	a.rotateSteps.Set(1)
	add(color.NRGBA{G: 255, A: 255}, 160)
	settle()
	a.preprocessPinned.Set(true)
	tt.Frame()
	if c := pixel(60); c.R < 125 || c.R > 130 || c.B < 125 || c.B > 130 || c.G > 2 || pixel(190).G < 253 {
		t.Fatal("component positions/alpha", c, pixel(190))
	}
	a.reorderLayers(2, 1)
	settle()
	if c := pixel(60); c.R != 255 || c.B != 0 {
		t.Fatal("front red missing after reorder", c)
	}
	a.reorderLayers(1, 3)
	settle()
	if c := pixel(60); c.B < 125 || c.B > 130 {
		t.Fatal("blue not restored", c)
	}
	a.selectLayer(1)
	tt.Frame()
	if !a.colorPreviewActive() {
		t.Fatal("visible switch cleared pin")
	}
	a.preprocessHeld.Set(true)
	a.brightness.Set(20)
	waitPreviewFrame(t, tt, func() bool { return a.underlayBitmap.Peek() != nil && pixel(60).G > 20 })
	a.preprocessHeld.Set(false)
	settle()
	if c := pixel(60); c.G < 23 || c.G > 28 || c.B < 125 || c.B > 130 {
		t.Fatal("composite tone", c)
	}
	a.toggleHidden(1)
	settle()
	if a.colorPreviewActive() || a.preprocessPinned.Peek() || a.underlayBitmap.Peek() != nil || len(a.lastColorParts) > 0 {
		t.Fatal("hidden layer retained frame")
	}
	a.selectLayer(0)
	a.preprocessPinned.Set(true)
	tt.Frame()
	if pixel(60).B > 2 {
		t.Fatal("hidden blue visible")
	}
	a.addRectangle()
	tt.Frame()
	if a.preprocessPinned.Peek() {
		t.Fatal("rectangle retained pin")
	}
	a.deleteLayer()
	a.preprocessPinned.Set(true)
	a.finishImport(a.importVersion, "vector.svg", newSVGPreviewImage(svgArtwork{Width: 1, Height: 1, Paths: [][]point{{{0, 0}, {1, 1}}}}), nil)
	tt.Frame()
	if a.preprocessPinned.Peek() || a.preprocessHeld.Peek() {
		t.Fatal("SVG retained color preview")
	}
	a.deleteLayer()
	a.selectLayer(0)
	a.preprocessPinned.Set(true)
	a.preprocessHeld.Set(true)
	a.brightness.Set(-20)
	tt.Frame()
	a.editorTab.Set(1)
	tt.Frame()
	if a.preprocessPinned.Peek() || a.preprocessHeld.Peek() || a.underlayBitmap.Peek() != nil || len(a.lastColorParts) > 0 {
		t.Fatal("scan retained frame")
	}
	a.editorTab.Set(0)
	settle()
	a.preprocessPinned.Set(true)
	a.toggleLayer(1)
	a.toggleLayer(2)
	a.deleteLayer()
	tt.Frame()
	if a.image.Peek() != nil || a.preprocessPinned.Peek() || a.underlayBitmap.Peek() != nil || len(a.lastColorParts) > 0 {
		t.Fatal("deleted layers retained color")
	}
	add(color.NRGBA{R: 80, G: 100, B: 140, A: 255}, 30)
	a.preprocessPinned.Set(true)
	a.brightness.Set(100)
	waitPreviewFrame(t, tt, func() bool { return !a.previewBusy.Peek() })
	if a.previewError.Peek() == "" || pixel(60) != (color.RGBA{255, 255, 255, 255}) {
		t.Fatal("empty paths lost processed color or error", pixel(60), a.previewError.Peek())
	}
	a.preprocessPinned.Set(false)
	tt.Frame()
	if pixel(60).R != 80 {
		t.Fatal("empty path fallback", pixel(60))
	}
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
