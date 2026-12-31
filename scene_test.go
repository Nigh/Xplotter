package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestLayerTranslationReuse(t *testing.T) {
	a, tt, stats, settle := previewEditor(t)
	a.switchPen(brush)
	a.penWidth.Set(.6)
	a.penDownZ.Set(1)
	a.pressureCount.Set(2)
	a.adaptivePressure.Set(true)
	a.showClasses.Set(true)
	for i, gray := range []byte{60, 90, 90} {
		img := image.NewGray(image.Rect(0, 0, 96, 96))
		for j := range img.Pix {
			img.Pix[j] = gray
		}
		a.finishImport(0, fmt.Sprintf("%d.png", i), img, nil)
		a.imageX.Set(20 + 70*float64(i))
		a.imageY.Set(40)
		a.imageScale.Set(40)
		if i == 0 {
			a.correction.Set(imageCorrection{src: img, box: rect{.2, .2, .8, .8}, class: classFill})
			settle()
			first := a.traces[0].result
			a.imageX.Set(21)
			settle()
			if a.traces[0].result != first || !a.preview.Peek().orderDirty {
				t.Fatal("single image retraced or reordered")
			}
		}
	}
	settle()
	before := a.preview.Peek()
	if len(a.traces) != 3 || before.Config.Pressure.Used != 3 || before.Config.Pressure.Gray[0] != 60 || before.Config.Pressure.Gray[1] != 90 {
		t.Fatalf("canvas tones %+v", before.Config.Pressure)
	}
	*stats = geometryStats{}
	traceVersion, previewVersion := a.traceVersion, a.previewVersion
	a.selectLayer(0)
	a.showClasses.Set(false)
	a.previewZoom.Set(1.1)
	settle()
	if a.traceVersion != traceVersion || a.previewVersion != previewVersion {
		t.Fatalf("view or selection invalidated calculation: trace %d/%d preview %d/%d work %+v", traceVersion, a.traceVersion, previewVersion, a.previewVersion, *stats)
	}
	bed := a.previewBed(a.canvas.Bounds(), 256)
	start := a.activeLayer().box(bed, point{}).Center()
	end := ui.Point{X: start.X + bed.scale*7, Y: start.Y + bed.scale*3}
	tt.PressButton(start, 0, 1)
	tt.MoveTo(end)
	tt.Frame()
	if a.imageDrag.mode != imageDragMove || a.imageX.Peek() != 21 || a.previewBusy.Peek() {
		t.Fatal("drag mutated placement or started worker")
	}
	tt.CancelPress()
	a.selectLayer(1)
	a.selectLayer(0)
	tt.PressButton(start, 0, 1)
	tt.MoveTo(end)
	a.selectLayer(1)
	tt.Release(end)
	a.selectLayer(0)
	tt.PressButton(start, 0, 1)
	tt.Release(start)
	settle()
	if a.previewVersion != previewVersion || a.imageX.Peek() != 21 {
		t.Fatal("cancel, switch or zero delta committed drag")
	}
	a.imageX.Set(28)
	a.imageY.Set(37)
	tt.Frame()
	if a.previewBusy.Peek() {
		t.Fatal("safe translation queued work")
	}
	v := a.preview.Peek()
	if !v.orderDirty || *stats != (geometryStats{}) {
		t.Fatalf("unexpected translation work: %+v", *stats)
	}
	for i, g := range v.geometry.groups {
		old := before.geometry.groups[i]
		if g.local != old.local || g.trace != old.trace || g.trace.classes == nil {
			t.Fatalf("group %d lost local cache", i)
		}
		delta := point{}
		if i == 0 {
			delta = point{7, -3}
		} else if &g.preview.Paths[0][0] != &old.preview.Paths[0][0] {
			t.Fatal("copied stationary path")
		}
		for j, line := range g.preview.Paths {
			for k, p := range line {
				q := old.preview.Paths[j][k]
				if math.Hypot(p.x-q.x-delta.x, p.y-q.y-delta.y) > 1e-6 {
					t.Fatal("machine point shifted incorrectly")
				}
			}
		}
	}
	a.drawFeed.Set(1111)
	a.extraZ[0].Set(1.2)
	settle()
	v = a.preview.Peek()
	if v.Config.DrawFeed != 1111 || v.Config.Pressure.ExtraZ[0] != 1.2 || *stats != (geometryStats{}) {
		t.Fatalf("feed or Z recomputation: %+v", *stats)
	}
	a.finalPreview.Set(true)
	settle()
	ordered := a.preview.Peek()
	if ordered.orderDirty || stats.order != 1 || stats.trace != 0 {
		t.Fatalf("order refresh %+v", *stats)
	}
	scene := a.snapshotScene()
	source := a.traceSource
	source.scene = scene
	cold, _, err := source.components().finalPreview(t.Context(), scene, ordered.Config, a.byRegion.Peek(), plotPreview{})
	if err != nil {
		t.Fatal(err)
	}
	output := func(v plotPreview) string {
		job, e := newPlotJob(v, false)
		if e != nil {
			t.Fatal(e)
		}
		var buf bytes.Buffer
		if e = writeGCode(&buf, job); e != nil {
			t.Fatal(e)
		}
		return buf.String()
	}
	if output(cold) != output(ordered) || len(cold.RegionIDs) != len(ordered.RegionIDs) {
		t.Fatal("cold and moved output differ")
	}
	for i, id := range cold.RegionIDs {
		if id != ordered.RegionIDs[i] || ordered.PathZ[i] != cold.PathZ[i] {
			t.Fatal("playback metadata differs")
		}
	}
	a.finalPreview.Set(false)
	*stats = geometryStats{}
	a.imageX.Set(75)
	settle()
	if len(a.traces) != 2 || stats.trace != 1 || a.traces[1].result != before.geometry.groups[2].trace {
		t.Fatalf("merge invalidation: %+v", *stats)
	}
	a.toggleLayer(1)
	*stats = geometryStats{}
	a.imageDrag = imageDragState{mode: imageDragMove, x: 90, y: 40, previewX: 91, previewY: 41, previewScale: 40}
	a.finishImageDrag(true)
	settle()
	if *stats != (geometryStats{}) {
		t.Fatalf("rigid overlap move: %+v", *stats)
	}
	a.selectLayer(0)
	a.imageX.Set(28)
	settle()
	if len(a.traces) != 3 || stats.trace != 2 {
		t.Fatalf("split: %+v", *stats)
	}
	*stats = geometryStats{}
	a.imageX.Set(-10)
	settle()
	if a.preview.Peek().OutSegments == 0 || a.clipApproved.Peek() {
		t.Fatal("missing clip gate")
	}
	a.clipApproved.Set(true)
	a.imageX.Set(28)
	settle()
	if stats.trace != 0 || a.clipApproved.Peek() || a.preview.Peek().OutSegments != 0 || len(a.preview.Peek().Paths) != len(ordered.Paths) {
		t.Fatal("did not restore original paths")
	}
}

func TestCanvasCompositesAfterIndependentProcessing(t *testing.T) {
	bottom := image.NewGray(image.Rect(0, 0, 2, 1))
	top := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	top.SetNRGBA(1, 0, color.NRGBA{A: 255})
	scene := canvasScene{layers: []artworkLayer{{src: bottom, w: 20, h: 10, pre: preprocessOptions{Brightness: 20}}, {src: top, w: 20, h: 10, pre: preprocessOptions{Invert: true}}}, frame: artworkLayer{w: 20, h: 10}}
	raster, _, err := scene.compose(context.Background(), traceOptions{WidthMM: 20, HeightMM: 10, PenWidthMM: .35}, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := raster.At(0, 0).RGBA(); r/257 != 51 {
		t.Fatalf("transparent overlap lost lower layer: %d", r/257)
	}
	if r, _, _, _ := raster.At(99, 0).RGBA(); r != 65535 {
		t.Fatalf("opaque upper layer not inverted: %d", r)
	}
	scene.layers[1] = artworkLayer{src: bottom, x: 10, w: 10, h: 10, pre: preprocessOptions{Brightness: 20, ProtectBW: true}}
	raster, _, err = scene.compose(t.Context(), traceTestOptions(modeAnimeLineHatch), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if raster.At(10, 5) != (color.RGBA{51, 51, 51, 255}) || raster.At(90, 5) != (color.RGBA{A: 255}) {
		t.Fatal("shared source lost layer protection")
	}
}

func TestAdaptiveShapeOutputAndClassification(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			ui.Column().Style(s.Width(330)).Children(func() { pressureControls(a) })
			previewPanel(a)
		})
		watchPreviewCalculation(a)
		watchPreviewRepaint(a)
	}, 1200, 840)
	defer tt.Close()
	defer a.closeLife()
	a.switchPen(brush)
	tt.Frame()
	a.penDownZ.Set(1)
	a.penWidth.Set(.6)
	a.hatchAngle.Set(0)
	a.hatchSpacing.Set(1)
	a.pressureCount.Set(2)
	a.showClasses.Set(true)
	tt.Frame()
	img := image.NewGray(image.Rect(0, 0, 100, 100))
	for i := range img.Pix {
		img.Pix[i] = 100
		if i%100 >= 50 {
			img.Pix[i] = 155
		}
	}
	a.finishImport(0, "tones.png", img, nil)
	a.imageScale.Set(50)
	a.imageX.Set(40)
	a.imageY.Set(40)
	a.addRectangle()
	a.imageX.Set(42)
	a.imageY.Set(50)
	a.rectWidth.Set(45)
	a.rectHeight.Set(20)
	if err := tt.Click("自适应笔压灰度"); err != nil {
		t.Fatal(err)
	}
	settle := func() {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for {
			tt.Frame()
			if !a.previewBusy.Peek() {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("preview timeout")
			}
			time.Sleep(time.Millisecond)
		}
		if msg := a.previewError.Peek() + a.editorError.Peek(); msg != "" {
			t.Fatal(msg)
		}
	}
	settle()
	v := a.preview.Peek()
	tones := v.Config.Pressure.Gray
	if tones[0] < 80 || tones[1] < 140 || a.traceResult.Peek().classes == nil || len(v.PathZ) != len(v.Paths) {
		t.Fatalf("missing adaptive result: %v", tones)
	}
	if !tt.HasText(fmt.Sprintf("1 档 · 灰度 %d", tones[1])) || !tt.HasText(fmt.Sprintf("2 档 · 灰度 %d", tones[0])) {
		t.Fatal("missing classification legend")
	}
	if a.pressureGray[0].Peek() != 0 || a.pressureGray[1].Peek() != 128 {
		t.Fatal("adaptive mode overwrote manual profile")
	}
	bed := a.previewBed(a.canvas.Bounds(), 256)
	a.showContours.Set(false)
	a.showHatches.Set(false)
	tt.Frame()
	sample := func(x float64) color.RGBA {
		p := previewPoint(point{x, 61}, bed.x, bed.y, bed.scale, bed.size)
		return tt.Image().RGBAAt(int(p[0]), int(p[1]))
	}
	if sample(52) == sample(77) {
		t.Fatal("pressure areas use same color")
	}
	a.prepareShapeOutput(nil)
	settle()
	job, err := a.currentJob()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := writeGCode(&out, job); err != nil {
		t.Fatal(err)
	}
	data := out.Bytes()
	if !bytes.Contains(data, []byte("G1 Z1.100")) || !bytes.Contains(data, []byte("X87.000 Y70.000")) {
		t.Fatal("output missing pressure or rectangle")
	}
	if len(a.preview.Peek().HatchPaths) >= len(v.HatchPaths) {
		t.Fatal("no clearance for overlapping horizontal rectangle edges")
	}
	if err := tt.Click("自适应笔压灰度"); err != nil {
		t.Fatal(err)
	}
	settle()
	if a.preview.Peek().Config.Pressure.Gray[1] != 128 {
		t.Fatal("manual gray not restored")
	}
}

func TestContactReadOnlyArtwork(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.level.Set(contactTestMap())
	a.centerContactZ.Set(1.2)
	a.placementXY.Set(point{138, 133})
	a.finishImport(0, "ink.png", image.NewGray(image.Rect(0, 0, 32, 32)), nil)
	a.brightness.Set(40)
	a.imageX.Set(40)
	a.imageY.Set(60)
	a.imageScale.Set(40)
	a.showTravel.Set(false)
	a.showContours.Set(false)
	a.showHatches.Set(false)
	settle()
	at := func(q point) ui.Point {
		bed := a.previewBed(a.canvas.Bounds(), 256)
		pos := previewPoint(q, bed.x, bed.y, bed.scale, bed.size)
		return ui.Point{X: pos[0], Y: pos[1]}
	}
	pixel := func(q point) color.RGBA {
		p := at(q)
		return tt.Image().RGBAAt(int(p.X), int(p.Y))
	}
	inside := point{70, 85}
	processed := pixel(inside)
	if processed.R == 0 || processed.R > 200 {
		t.Fatalf("expected processed underlay, got %v", processed)
	}
	a.editorTab.Set(1)
	settle()
	a.calibrationMode.Set(adjustContact)
	settle()
	if got := pixel(inside); got != processed {
		t.Fatalf("processed underlay changed in paper adjustment: %v vs %v", got, processed)
	}
	a.editorTab.Set(0)
	settle()
	a.addRectangle()
	a.imageX.Set(100)
	a.imageY.Set(50)
	a.rectWidth.Set(60)
	a.rectHeight.Set(40)
	a.showContours.Set(true)
	a.showHatches.Set(true)
	a.showUnderlay.Set(false)
	settle()
	layer := a.activeLayer()
	a.editorTab.Set(1)
	settle()
	if len(a.preview.Get().Paths) != 0 || a.plotUnavailableReason() == "" || a.outlineBounds.Get() != ([5]point{}) {
		t.Fatal("read-only artwork became a job")
	}
	edge := point{140, 95}
	if c := pixel(edge); c.R > 170 || c.G > 180 {
		t.Fatalf("missing rectangle at placed coordinates: %v", c)
	}
	for _, q := range []point{inside, {140, 75}, {170, 55}} {
		tt.Drag(at(q), at(point{210, 180}))
		settle()
		if a.activeLayer() != layer || a.selected.Get() != 1 || a.imageDrag.mode != imageDragNone {
			t.Fatal("probe gesture edited or selected artwork")
		}
	}
	tt.ClickAt(at(point{215, 180}))
	settle()
	if a.probePoint() != (point{215, 180}) || pixel(edge).R > 170 || a.activeLayer() != layer {
		t.Fatal("selecting blank paper moved the artwork")
	}
	a.calibrationMode.Set(drawLadder)
	settle()
	if pixel(edge).R < 220 {
		t.Fatal("artwork leaked into raw calibration pattern")
	}
	a.editorTab.Set(0)
	settle()
	if a.activeLayer() != layer || len(a.preview.Get().Paths) == 0 {
		t.Fatal("lost artwork on return to editor")
	}
}

func TestCanvasSelectionRectangleAndScan(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.penWidth.Set(2)
		a.penDownZ.Set(1)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			header(a)
			ui.Row().Style(s.Grow(1), s.Align(s.Stretch)).Children(func() { settingsPanel(a); previewPanel(a) })
		})
		watchPreviewCalculation(a)
		watchPreviewRepaint(a)
	}, 1440, 960)
	defer tt.Close()
	defer a.closeLife()
	a.protectBW.Set(false)
	a.finishImport(0, "first.png", image.NewGray(image.Rect(0, 0, 8, 8)), nil)
	a.brightness.Set(30)
	a.imageScale.Set(12)
	a.finishImport(0, "second.png", image.NewGray(image.Rect(0, 0, 8, 8)), nil)
	a.brightness.Set(-20)
	a.imageScale.Set(14)
	tt.Frame()
	if err := tt.Click("first.png"); err != nil {
		t.Fatal(err)
	}
	if a.protectBW.Peek() || a.brightness.Peek() != 30 || a.imageScale.Peek() != 12 {
		t.Fatal("first layer settings lost")
	}
	if err := tt.Click("second.png"); err != nil {
		t.Fatal(err)
	}
	if !a.protectBW.Peek() || a.brightness.Peek() != -20 {
		t.Fatal("second layer settings lost")
	}
	a.protectBW.Set(false)
	a.rotateSteps.Set(1)
	a.resetPreprocess()
	if !a.protectBW.Peek() || a.rotateSteps.Peek() != 1 {
		t.Fatal("reset protection or rotation")
	}
	if err := tt.Click("添加矩形"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("矩形宽度 mm") || !tt.HasText("矩形高度 mm") {
		t.Fatal("missing shape controls")
	}
	a.rectWidth.Set(80)
	a.rectHeight.Set(35)
	a.imageX.Set(20)
	a.imageY.Set(20)
	settle := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			tt.Frame()
			if !a.previewBusy.Peek() {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("preview timeout")
			}
			time.Sleep(time.Millisecond)
		}
		if msg := a.previewError.Peek(); msg != "" {
			t.Fatal(msg)
		}
	}
	settle()
	v := a.preview.Peek()
	found := false
	for _, line := range v.ContourPaths {
		if len(line) == 5 && math.Abs(polylineLength(line)-230) < .001 {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing 80 × 35 rectangle: %d contours", len(v.ContourPaths))
	}
	version := a.traceVersion
	a.rectWidth.Set(60)
	a.imageX.Set(30)
	a.rectHeight.Set(25)
	a.imageY.Set(40)
	settle()
	if a.traceVersion != version {
		t.Fatal("shape edit retraced images")
	}
	moved := a.preview.Peek()
	if len(v.HatchPaths) == 0 || &v.HatchPaths[0][0] != &moved.HatchPaths[0][0] {
		t.Fatal("shape edit rebuilt hatches")
	}
	box, err := outlineRectangle(moved.Paths)
	if err != nil || box[2] != (point{90, 65}) {
		t.Fatalf("stale shape bounds: %v %v", box, err)
	}
	a.rectWidth.Set(80)
	a.rectHeight.Set(35)
	a.imageX.Set(20)
	a.imageY.Set(20)
	settle()
	d := updateImageDrag(imageDragState{mode: imageDragScale, width: 80, height: 35, x: 20, y: 20, scale: 80}, ui.Point{X: 50, Y: 211}, previewBedLayout{scale: 1, size: 256}, 1, 1)
	if d.previewWidth != 30 || d.previewHeight != 10 || d.previewY != 45 {
		t.Fatalf("nonuniform resize: %+v", d)
	}
	if err := tt.Click("画纸管理"); err != nil {
		t.Fatal(err)
	}
	settle()
	if btn, ok := tt.AccessByRole(ui.RoleButton, "导入图片"); !ok || !btn.Disabled {
		t.Fatal("import active during scan")
	}
	a.finishImport(a.importVersion, "late.png", image.NewGray(image.Rect(0, 0, 1, 1)), nil)
	a.handleCanvasFileDrop([]string{"late.png"})
	a.addRectangle()
	if len(a.layers) != 3 {
		t.Fatal("scan changed artwork")
	}
	a.levelBox.Set(levelMap{X: 108, Y: 93, W: 40, H: 70})
	settle()
	frame := a.outlineBounds.Peek()
	if frame[2].x-frame[0].x != 38 || math.Abs(frame[2].y-frame[0].y-68.8) > 1e-9 {
		t.Fatalf("wrong scan outline: %v", frame)
	}
	bed := a.previewBed(a.canvas.Bounds(), 256)
	center := previewPoint(point{128, 128}, bed.x, bed.y, bed.scale, bed.size)
	end := ui.Point{X: center[0] + bed.scale*10, Y: center[1]}
	tt.PressButton(ui.Point{X: center[0], Y: center[1]}, 0, 1)
	tt.MoveTo(end)
	tt.Release(end)
	tt.Frame()
	if math.Abs(a.outlineBounds.Peek()[0].x-frame[0].x-10) > .1 {
		t.Fatal("scan outline did not follow drag")
	}
	job, err := a.currentJob()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := writeGCode(&buf, job); err != nil {
		t.Fatal(err)
	}
	for _, z := range []string{"G1 Z1.000", "G1 Z1.025", "G1 Z1.400"} {
		if !strings.Contains(buf.String(), z) {
			t.Fatal("missing " + z)
		}
	}
	if err := tt.Click("图像处理"); err != nil {
		t.Fatal(err)
	}
	settle()
	if !isRectangle(a.image.Peek()) || a.rectWidth.Peek() != 80 || len(a.layers) != 3 {
		t.Fatal("scan did not restore artwork")
	}
}
