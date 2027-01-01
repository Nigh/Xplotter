package main

import (
	"image"
	"image/color"
	"image/draw"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestHSLSampledBounds(t *testing.T) {
	red, green, blue := tracePixel{255, 0, 0}, tracePixel{0, 255, 0}, tracePixel{0, 0, 255}
	for _, tc := range []struct {
		colors []tracePixel
		want   hslRange
	}{
		{[]tracePixel{red}, hslRange{0, 1, 99, 100, 50, 51}},
		{[]tracePixel{{255, 255, 255}}, hslRange{0, 1, 0, 1, 99, 100}},
		{[]tracePixel{{0, 0, 0}, {128, 128, 128}, {255, 255, 255}}, hslRange{0, 1, 0, 1, 0, 100}},
		{[]tracePixel{red, {255, 0, 1}, {255, 9, 0}}, hslRange{359, 3, 99, 100, 50, 51}},
		{[]tracePixel{blue, red, green}, hslRange{0, 241, 99, 100, 50, 51}},
		{[]tracePixel{red, green, {0, 255, 255}, blue, {255, 0, 255}}, hslRange{120, 1, 99, 100, 50, 51}},
		{[]tracePixel{green, blue, red, blue}, hslRange{0, 241, 99, 100, 50, 51}},
		{[]tracePixel{blue, {255, 0, 1}}, hslRange{240, 360, 99, 100, 50, 51}},
	} {
		var samples hslSamples
		for _, c := range tc.colors {
			samples.add(c)
		}
		b := samples.bounds()
		if box := b.spectrumBox(b.spectrumOrigin(), false); box.x1 > 360 || box.x1-box.x0 != tc.want.hueWidth() {
			t.Fatalf("samples %v split across the spectrum: %+v", tc.colors, box)
		}
		if b != tc.want {
			t.Fatalf("%v enclosed by %+v, want %+v", tc.colors, b, tc.want)
		}
		m := &inkMapping{colors: initialColors}
		if err := m.setRule(-1, hatchRule{b, initialColors[0].Hex, 1}); err != nil {
			t.Fatal(err)
		}
		for _, c := range tc.colors {
			if m.palette.match(c) != 1 {
				t.Fatalf("output excludes sampled color %v in %+v", c, b)
			}
		}
	}
}

func TestHSLDragSamplesThinRotatedPixels(t *testing.T) {
	// A single native pixel in the middle must survive a coalesced pointer
	// move, even at a scale far below one screen pixel per source pixel.
	img := image.NewNRGBA(image.Rect(8, 7, 10, 4103))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.NRGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	img.SetNRGBA(9, 333, color.NRGBA{B: 255, A: 255})
	l := artworkLayer{id: 1, src: img, w: 80, h: 5}
	l.pre.RotateSteps = 1
	src := &hslSource{layers: sceneFor([]artworkLayer{l}).inkLayers()}
	for _, reverse := range []bool{false, true} {
		from, to := point{.01, .75}, point{.99, .75}
		if reverse {
			from, to = to, from
		}
		var samples hslSamples
		src.along(from, to, samples.add)
		if got := samples.bounds(); got != (hslRange{240, 1, 99, 100, 50, 51}) {
			t.Fatal("missed one-pixel blue stripe", got)
		}
	}
}

func openHSLForm(t *testing.T, d *colorDevice) {
	t.Helper()
	d.showPens()
	setTestPens(d.appState)
	d.tt.Advance(300 * time.Millisecond)
	// Original colors are available even while path generation is in flight.
	clickHSLPanel(t, d.tt, "添加颜色范围")
	d.tt.Advance(250 * time.Millisecond)
}

func clickHSLPanel(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	box, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing %s", label)
	}
	tt.Scroll(ui.Point{X: 21, Y: 240}, 0, box.Center().Y-300)
	tt.Advance(250 * time.Millisecond)
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

func TestHSLNativeSelectionPreview(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.tt.SetScale(1.25)
	d.finishImport(0, "blocks.png", colorArtwork(), nil)
	d.inkTarget.Set("#0000FF")
	d.inkTool.Set("指定单轮廓")
	d.imageX.Set(38)
	d.imageY.Set(98)
	d.imageScale.Set(180)
	d.penWidth.Set(1.1)
	openHSLForm(t, d)
	// This case also compares the prepared job before and after editing.
	waitPreviewFrame(t, d.tt, func() bool { return !d.previewBusy.Peek() })
	tt := d.tt
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	field := func(name string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(name)
		if !ok || r.Empty() || r.Y < 120 || r.Y+r.H > 680 || r.X < 0 || r.X+r.W > 366 {
			t.Fatalf("%q not visible in compact left panel: %+v", name, r)
		}
		return r
	}
	plane := field("色相与饱和度色谱")
	strip := field("亮度色带")
	if plane.W < 220 || plane.H < 90 || strip.W < 160 {
		t.Fatal("unusable color planes", plane, strip)
	}
	at := func(r ui.Rect, u, v float32) ui.Point { return ui.Point{X: r.X + r.W*u, Y: r.Y + r.H*v} }
	box := d.activeLayer().box(d.previewBed(d.canvas.Bounds(), 256), d.plotConfig().placementOffset())
	red, green := at(box, 1./6, .5), at(box, 5./6, .5)
	pixel := func(q ui.Point) color.RGBA {
		img := tt.Image()
		scale := float32(img.Bounds().Dx()) / 1120
		return img.RGBAAt(int(q.X*scale), int(q.Y*scale))
	}
	want := func(w hslRange) {
		t.Helper()
		if got, msg := d.hslEdit.Peek().readBounds(); got != w || msg != "" {
			t.Fatalf("selection %+v %s, want %+v", got, msg, w)
		}
	}
	inks, version, layer := d.inks.Peek(), d.traceVersion, d.activeLayer()
	from, to := at(plane, .25, .38), at(plane, .41, .004)
	tt.PressButton(from, 0, 1)
	tt.MoveTo(to)
	if r, g := pixel(red), pixel(green); r.R > 160 || g.G < 125 || g.R > 5 {
		t.Fatalf("live selection did not keep only green in color: red=%v green=%v", r, g)
	}
	tt.ReleaseButton(to, 0)
	click("黑白蒙版")
	if r, g := pixel(red), pixel(green); r.R > 3 || g.R < 250 || g.B < 250 {
		t.Fatal("mask disagrees with selection", r, g)
	}
	tt.Drag(at(strip, .8, .5), at(strip, .4, .5))
	if g := pixel(green); g.R > 3 {
		t.Fatal("lightness strip ignored", g)
	}
	click("原图")
	if r := pixel(red); r.R < 250 || r.B > 5 {
		t.Fatal("original stayed masked", r)
	}
	tt.ClickAt(red)
	want(hslRange{0, 1, 99, 100, 50, 51})
	tt.MoveTo(green)
	if !tt.HasText("#008200") || !tt.HasText("H 120°") {
		t.Fatal("hover read the dimmed preview instead of the source")
	}
	tt.ClickAt(green)
	want(hslRange{0, 121, 99, 100, 25, 51})
	click("撤销取色")
	want(hslRange{0, 1, 99, 100, 50, 51})
	click("原图")
	tt.PressButton(green, 0, 1)
	tt.MoveTo(red)
	tt.CancelPress()
	want(hslRange{0, 1, 99, 100, 50, 51})
	if d.hslEdit.Peek().mode.Peek() != hslOriginal {
		t.Fatal("cancelled gesture left the original view")
	}
	if d.hslEdit.Peek().picker.count.Peek() != 1 {
		t.Fatal("pointer cancellation left an extra sample")
	}
	// Both endpoints are red; a white gap lies between them.
	tt.PressButton(red, 0, 1)
	tt.MoveTo(at(box, .5, .5))
	want(hslRange{0, 1, 0, 100, 50, 100})
	tt.ReleaseButton(at(box, .5, .5), 0)
	click("撤销取色")
	want(hslRange{0, 1, 99, 100, 50, 51})
	if d.activeLayer() != layer || d.traceVersion != version || d.inks.Peek() != inks || d.packets.Len() != 0 {
		t.Fatal("draft changed artwork, motion or applied output")
	}
	clickHSLPanel(t, tt, "保存范围")
	d.settleSheet(t)
	if d.selectingHSL() || len(d.inks.Peek().rules) != 1 || d.inks.Peek().rules[0].hex != "#0000FF" {
		t.Fatal("did not apply range to selected pen")
	}
	drawn := false
	for i, id := range d.preview.Peek().RegionIDs {
		if id != 0 {
			drawn = true
			if d.preview.Peek().penIndex(i) != 2 || d.preview.Peek().Paths[i][0].x >= 158 {
				t.Fatal("selected red hatches assigned outside range or to wrong pen")
			}
		}
	}
	if !drawn {
		t.Fatal("sampled red produced no hatches")
	}
	// Even when the final path view is pinned, a draft reads the original
	// pixels and leaves the already prepared output untouched.
	click("最终效果预览")
	d.settleSheet(t)
	before, err := d.currentJob()
	if err != nil {
		t.Fatal(err)
	}
	clickHSLPanel(t, tt, "编辑第 1 个范围")
	tt.Advance(250 * time.Millisecond)
	inkClick(d.appState, tt, 5./6, .5)
	want(hslRange{120, 121, 99, 100, 25, 26})
	after, err := d.currentJob()
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("unsaved picks changed the prepared job", err)
	}
	clickHSLPanel(t, tt, "取消编辑")
	if !d.finalPreview.Peek() || d.selectingHSL() || d.inks.Peek().rules[0].bounds != (hslRange{0, 1, 99, 100, 50, 51}) {
		t.Fatal("cancel did not recover final view and red rule")
	}
	if writes := tt.OwnedWrites(); len(writes) != 0 {
		t.Fatal("reactive writes", writes)
	}
}

func TestHSLSpectrumCollision(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.finishImport(0, "blocks.png", colorArtwork(), nil)
	block := hslRange{330, 30, 30, 100, 40, 70}
	setHatchRules(t, d.appState, hatchRule{block, "#0000FF", 1})
	openHSLForm(t, d)
	tt, e := d.tt, d.hslEdit.Peek()
	plane, _ := tt.Find("色相与饱和度色谱")
	strip, _ := tt.Find("亮度色带")
	at := func(h, s int) ui.Point {
		return ui.Point{X: plane.X + plane.W*(float32(h)+.5)/360, Y: plane.Y + plane.H*(99.5-float32(s))/100}
	}
	light := func(l int) ui.Point { return ui.Point{X: strip.X + strip.W*(float32(l)+.5)/100, Y: strip.Center().Y} }
	want := func(b hslRange) {
		t.Helper()
		if got, msg := e.readBounds(); msg != "" || got != b || got.overlaps(block) {
			t.Fatal("collision", got, b, msg)
		}
	}
	// A wrapped rule is visible on both sides of the unshifted plane.
	img := tt.Image()
	for _, h := range []int{15, 345} {
		p := at(h, 65)
		if c := img.RGBAAt(int(p.X)-5, int(p.Y)); c.R > 100 {
			t.Fatal("missing occupied range marker", h, c)
		}
	}
	tt.Drag(at(70, 50), at(5, 80))
	first := hslRange{30, 71, 50, 81, 0, 100}
	want(first)
	tt.ClickAt(at(350, 70))
	want(first)
	inkClick(d.appState, tt, 1./6, .5)
	want(first)
	if e.picker.count.Peek() != 0 || !tt.HasText("已占用 · 1. 蓝") {
		t.Fatal("occupied sample retained", tt.Texts())
	}
	tt.Drag(at(310, 60), at(355, 90))
	want(hslRange{310, 330, 60, 91, 0, 100})
	tt.Drag(light(5), light(39))
	tt.Drag(at(300, 50), at(350, 80))
	want(hslRange{300, 351, 50, 81, 5, 40})
	tt.Drag(light(39), light(95))
	want(hslRange{300, 351, 50, 81, 5, 40})
	tt.Drag(light(95), light(10))
	want(hslRange{300, 351, 50, 81, 70, 96})
	if err := tt.Click("平移色谱"); err != nil {
		t.Fatal(err)
	}
	tt.Drag(light(10), light(20))
	tt.Drag(at(170, 10), at(200, 80))
	want(hslRange{350, 21, 10, 81, 10, 21})
	tt.Drag(light(20), light(99))
	want(hslRange{350, 21, 10, 81, 10, 40})
	if len(d.inks.Peek().rules) != 1 || d.packets.Len() != 0 {
		t.Fatal("draft changed output")
	}
}

func TestHSLNativeWrapHandlesAndReset(t *testing.T) {
	d := sheetWorkspace(t, nil)
	tt := d.tt
	img := image.NewNRGBA(image.Rect(0, 0, 100, 40))
	draw.Draw(img, image.Rect(0, 0, 40, 40), image.NewUniform(color.NRGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(60, 0, 100, 40), image.NewUniform(color.NRGBA{R: 255, B: 1, A: 255}), image.Point{}, draw.Src)
	d.finishImport(0, "red.png", img, nil)
	d.imageScale.Set(150)
	d.imageX.Set(53)
	d.imageY.Set(98)
	openHSLForm(t, d)
	e := d.hslEdit.Peek()
	inkClick(d.appState, tt, .5, .5)
	if e.picker.count.Peek() != 0 {
		t.Fatal("transparent hole counted as white")
	}
	inkClick(d.appState, tt, .8, .5)
	inkClick(d.appState, tt, .2, .5)
	got, _ := e.readBounds()
	if got != (hslRange{359, 1, 99, 100, 50, 51}) || !tt.HasText("还原色谱") {
		t.Fatal("red samples not shown in one short rectangle", got)
	}
	plane, ok := tt.Find("色相与饱和度色谱")
	if !ok {
		t.Fatal("missing spectrum")
	}
	at := func(h, s int) ui.Point {
		return ui.Point{X: plane.X + plane.W*(float32(h)+.5)/360, Y: plane.Y + plane.H*(99.5-float32(s))/100}
	}
	tt.Drag(at(207, 55), at(153, 85))
	want := hslRange{333, 28, 55, 86, 50, 51}
	if b, _ := e.readBounds(); b != want || e.picker.count.Peek() != 0 {
		t.Fatal("reverse drag or sample reset failed", b)
	}
	if err := tt.Click("还原色谱"); err != nil {
		t.Fatal(err)
	}
	handle := at(27, 55)
	tt.ClickAt(handle)
	if b, _ := e.readBounds(); b != want {
		t.Fatal("grabbing a corner changed the range", b)
	}
	tt.Drag(handle, at(35, 45))
	want.HMax, want.SMin = 36, 45
	if b, _ := e.readBounds(); b != want {
		t.Fatal("seam resize lost opposite corner", b)
	}
	tt.PressButton(at(100, 20), 0, 1)
	tt.MoveTo(at(240, 70))
	tt.CancelPress()
	if b, _ := e.readBounds(); b != want {
		t.Fatal("cancel did not restore the range", b)
	}
	inkClick(d.appState, tt, .2, .5)
	if err := tt.Click("撤销取色"); err != nil {
		t.Fatal(err)
	}
	if b, _ := e.readBounds(); b != want {
		t.Fatal("undo lost pre-sampling range", b)
	}
	if err := tt.Click("重置范围"); err != nil {
		t.Fatal(err)
	}
	if b, _ := e.readBounds(); b != fullHSL() {
		t.Fatal("reset left a partial range", b)
	}
	inkClick(d.appState, tt, .8, .5)
	clickHSLPanel(t, tt, "亮度终点")
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("80")
	tt.Frame()
	if e.picker.count.Peek() != 0 {
		t.Fatal("typing retained sampled colors")
	}
	inkClick(d.appState, tt, .2, .5)
	if b, _ := e.readBounds(); b != (hslRange{0, 1, 99, 100, 50, 51}) {
		t.Fatal("new sample still contained previous colors", b)
	}
	d.toggleHidden(0)
	tt.Frame()
	inkClick(d.appState, tt, .8, .5)
	if e.picker.count.Peek() != 0 || !tt.HasText("可见位图") {
		t.Fatal("hidden raster still selectable")
	}
	d.openInks.Set(false)
	tt.Frame()
	if d.selectingHSL() || d.colorPreviewActive() || len(d.inks.Peek().rules) > 0 {
		t.Fatal("closed editor retained picker or committed changes")
	}
}

func TestHSLOriginalPreviewAndVectorFallback(t *testing.T) {
	d := sheetWorkspace(t, nil)
	tt := d.tt
	d.addRectangle()
	d.imageX.Set(76)
	d.imageY.Set(76)
	d.rectWidth.Set(105)
	d.rectHeight.Set(105)
	openHSLForm(t, d)
	inkClick(d.appState, tt, .5, .5)
	e := d.hslEdit.Peek()
	if e.picker.count.Peek() != 0 || !tt.HasText("可见位图") {
		t.Fatal("vector shape sampled as opaque paper")
	}
	d.finishImport(0, "source.png", colorArtwork(), nil)
	d.imageX.Set(38)
	d.imageY.Set(98)
	d.imageScale.Set(180)
	tt.Frame()
	inkClick(d.appState, tt, .5, .5)
	if b, _ := e.readBounds(); b != (hslRange{0, 1, 99, 100, 50, 51}) {
		t.Fatal("new bitmap is not available for sampling", b)
	}
	d.brightness.Set(55)
	d.invert.Set(true)
	tt.Frame()
	inkClick(d.appState, tt, 5./6, .5)
	if b, _ := e.readBounds(); b != (hslRange{0, 121, 99, 100, 25, 51}) || e.picker.count.Peek() != 2 {
		t.Fatal("tone edits lost samples or changed the source colors", b)
	}
	if err := tt.Click("撤销取色"); err != nil {
		t.Fatal(err)
	}
	d.preprocessPinned.Set(true)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if d.selectingHSL() || !d.preprocessPinned.Peek() || !tt.HasText("返回路径") {
		t.Fatal("closing range editor lost the pinned preprocessing preview")
	}
	if d.packets.Len() != 0 || len(d.inks.Peek().rules) != 0 {
		t.Fatal("preview affected output")
	}
}

func TestHSLNativeCompositeAndCancel(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.tt.Resize(1420, 900)
	d.ctx.SetTheme(ui.DarkTheme())
	red := image.NewRGBA(image.Rect(0, 0, 32, 32))
	draw.Draw(red, red.Bounds(), image.NewUniform(color.RGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	top := image.NewNRGBA(image.Rect(2, 3, 34, 35))
	draw.Draw(top, image.Rect(2, 3, 18, 35), image.NewUniform(color.NRGBA{G: 255, A: 128}), image.Point{}, draw.Src)
	for _, layer := range []image.Image{red, top} {
		d.finishImport(0, "layer.png", layer, nil)
		d.imageX.Set(78)
		d.imageY.Set(78)
		d.imageScale.Set(100)
	}
	d.rotateSteps.Set(1)
	d.brightness.Set(40)
	d.placementXY.Set(point{141, 148})
	openHSLForm(t, d)
	d.tt.Frame()
	before := d.activeLayer()
	m := d.inks.Peek()
	d.zoomAtCenter(1.3)
	d.tt.Frame()
	d.tt.HoldModifiers(ui.Ctrl)
	center := d.canvas.Bounds().Center()
	end := ui.Point{X: center.X + 26, Y: center.Y - 35}
	d.tt.PressButton(center, 0, 1)
	d.tt.MoveTo(end)
	d.tt.ReleaseButton(end, 0)
	d.tt.HoldModifiers(0)
	editor := d.hslEdit.Peek()
	if editor.picker.count.Peek() != 0 {
		t.Fatal("panning collected a color")
	}
	inkClick(d.appState, d.tt, .5, .25)
	if b, _ := editor.readBounds(); b != (hslRange{60, 61, 99, 100, 25, 26}) {
		t.Fatal("failed to read original premultiplied composite after rotation/zoom/pan", b)
	}
	inkClick(d.appState, d.tt, .5, .75)
	if b, _ := editor.readBounds(); b != (hslRange{0, 61, 99, 100, 25, 51}) {
		t.Fatal("transparent overlay hid the lower layer", b)
	}
	inkClick(d.appState, d.tt, -.05, .75)
	if editor.picker.count.Peek() != 2 {
		t.Fatal("paper treated as a white pixel")
	}
	d.tt.Key(0, ui.KeyEscape)
	d.tt.Frame()
	if d.selectingHSL() || d.inks.Peek() != m || d.activeLayer() != before || d.packets.Len() != 0 {
		t.Fatal("cancel changed output, image placement or device")
	}
}
