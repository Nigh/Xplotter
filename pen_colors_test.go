package main

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func colorArtwork() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 180, 60))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for i, c := range []color.RGBA{{255, 0, 0, 255}, {255, 0, 0, 255}, {0, 130, 0, 255}} {
		draw.Draw(img, image.Rect(i*60+6, 6, i*60+54, 54), image.NewUniform(c), image.Point{}, draw.Src)
	}
	return img
}

func inkClick(a *appState, tt *ui.Tester, u, v float32) {
	bed := a.previewBed(a.canvas.Bounds(), 256)
	b := a.activeLayer().box(bed, a.plotConfig().placementOffset())
	tt.ClickAt(ui.Point{X: b.X + b.W*u, Y: b.Y + b.H*v})
}

func TestInkCanvasRulesAndFinalShapes(t *testing.T) {
	a, tt, stats, settle := previewEditor(t)
	a.multiColor.Set(true)
	a.finishImport(0, "块.png", colorArtwork(), nil)
	a.imageScale.Set(150)
	a.imageX.Set(44)
	a.imageY.Set(75)
	a.placementXY.Set(point{136, 134})
	settle()
	*stats = geometryStats{}
	version := a.traceVersion
	check := func(want [3]int) {
		t.Helper()
		settle()
		v := a.preview.Peek()
		var present [3]bool
		for i, path := range v.Paths {
			pen := v.penIndex(i)
			if v.RegionIDs[i] == 0 {
				if pen != 0 {
					t.Fatal("contour assigned to non-default pen")
				}
				continue
			}
			j := int((path[0].x - 52) / 50)
			if j < 0 || j > 2 || pen != want[j] {
				t.Fatalf("stroke %v uses pen %d, want %v", path, pen, want)
			}
			present[j] = true
		}
		if present != [3]bool{true, true, true} {
			t.Fatalf("missing hatch: %v", present)
		}
	}
	assign := func(tool, hex string, u float32) {
		t.Helper()
		a.inkTarget.Set(hex)
		a.inkTool.Set(tool)
		inkClick(a, tt, u, .5)
		if !strings.Contains(a.inkInfo.Peek(), "原色 #FF0000") {
			t.Fatal(a.inkInfo.Peek())
		}
	}
	check([3]int{})
	assign("指定同原色", "#0000FF", 1.0/6)
	check([3]int{2, 2, 0})
	assign("指定单块", "#FF0000", .5)
	check([3]int{2, 1, 0})
	assign("指定同原色", "#000000", 1.0/6)
	check([3]int{0, 1, 0})
	assign("指定同原色", "#0000FF", .5)
	check([3]int{2, 1, 0})
	assign("清除单块", "#FF0000", .5)
	check([3]int{2, 2, 0})
	assign("指定单块", "#000000", 1.0/6)
	check([3]int{0, 2, 0})
	assign("清除同原色", "#0000FF", .5)
	check([3]int{})
	assign("指定同原色", "#0000FF", 1.0/6)
	check([3]int{0, 2, 0})
	assign("指定单块", "#FF0000", 1.0/6)
	check([3]int{1, 2, 0})
	if version != a.traceVersion || stats.trace != 0 || stats.clip != 0 {
		t.Fatalf("mapping recalculated geometry: %+v", stats)
	}
	before := a.inks.Peek()
	inkClick(a, tt, 1.0/3, .5)
	if a.inks.Peek() != before || a.inkInfo.Peek() != "此处没有可绘制的色块" {
		t.Fatal("blank click changed assignment")
	}
	a.preprocessPinned.Set(true)
	inkClick(a, tt, .5, .5)
	a.preprocessPinned.Set(false)
	a.multiColor.Set(false)
	check([3]int{})
	a.multiColor.Set(true)
	check([3]int{1, 2, 0})
	if a.inks.Peek() != before {
		t.Fatal("preview or color toggle discarded rules")
	}
	a.addRectangle()
	a.imageX.Set(55)
	a.imageY.Set(80)
	a.rectWidth.Set(76)
	a.rectHeight.Set(18)
	settle()
	a.finalPreview.Set(true)
	check([3]int{1, 2, 0})
	if len(a.outputParts) == 0 {
		t.Fatal("missing final composition")
	}
	job, err := a.currentJob()
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := job.colorBatches()
	if err != nil || len(jobs) != 3 {
		t.Fatalf("final batches %d %v", len(jobs), err)
	}
	a.finalPreview.Set(false)
	a.deleteLayer()
	settle()
	a.rotateBy(1)
	a.imageScale.Set(100)
	a.imageX.Set(80)
	a.imageY.Set(40)
	settle()
	if !slices.Contains(a.preview.Peek().PenIndices, 1) {
		t.Fatal("override lost after rotation and placement")
	}
	assign("清除单块", "#FF0000", .5)
	settle()
	if !slices.Contains(a.preview.Peek().PenIndices, 1) {
		t.Fatal("clearing another island removed override")
	}
	a.deleteLayer()
	settle()
	if len(a.inks.Peek().bySource)+len(a.inks.Peek().overrides) != 0 {
		t.Fatal("empty canvas retained rules")
	}
}

func TestInkLayerOwnership(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.multiColor.Set(true)
	img := colorArtwork()
	add := func() {
		a.finishImport(0, "copy.png", img, nil)
		a.imageX.Set(20)
		a.imageY.Set(44)
		a.imageScale.Set(90)
		settle()
	}
	add()
	a.inkTool.Set("指定单块")
	a.inkTarget.Set("#FF0000")
	inkClick(a, tt, .5, .5)
	settle()
	check := func(want bool) {
		t.Helper()
		settle()
		if slices.Contains(a.preview.Peek().PenIndices, 1) != want {
			t.Fatalf("wrong assignment with %d layers, want red=%v", len(a.layers), want)
		}
	}
	check(true)
	add()
	check(false)
	a.toggleHidden(1)
	check(true)
	a.toggleHidden(1)
	check(false)
	a.imageX.Set(130)
	check(true)
	a.selectLayer(0)
	a.deleteLayer()
	check(false)
	if len(a.inks.Peek().overrides) != 0 {
		t.Fatal("deleted layer retained an override")
	}
}

func TestInkMixedSVGAndBitmap(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.multiColor.Set(true)
	a.finishImport(0, "色块.png", colorArtwork(), nil)
	a.imageX.Set(20)
	a.imageY.Set(50)
	a.imageScale.Set(90)
	settle()
	a.inkTool.Set("指定同原色")
	a.inkTarget.Set("#0000FF")
	inkClick(a, tt, .5, .5)
	settle()
	m := a.inks.Peek()
	art := svgArtwork{Width: 10, Height: 10, Paths: [][]point{{{0, 0}, {10, 10}}}}
	a.finishImport(0, "斜线.svg", newSVGPreviewImage(art), nil)
	a.imageX.Set(140)
	a.imageY.Set(50)
	a.imageScale.Set(50)
	settle()
	inkClick(a, tt, .5, .5)
	if a.inks.Peek() != m {
		t.Fatal("SVG click created an assignment")
	}
	v := a.preview.Peek()
	vector, blue := false, false
	for i, line := range v.Paths {
		if line[0].x >= 140 {
			vector = true
			if v.penIndex(i) != 0 {
				t.Fatal("SVG inherited a bitmap pen")
			}
		} else if v.penIndex(i) == 2 {
			blue = true
		}
	}
	if !vector || !blue {
		t.Fatal("mixed preview lost SVG or bitmap assignment")
	}
}

func TestInkMergedRegionClearAndPriority(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.multiColor.Set(true)
	img := image.NewGray(image.Rect(0, 0, 100, 60))
	for i := range img.Pix {
		img.Pix[i] = 90
	}
	a.finishImport(0, "合并.png", img, nil)
	a.imageScale.Set(90)
	a.imageX.Set(70)
	a.imageY.Set(50)
	settle()
	id := a.activeLayer().id
	// Two existing anchors now fall inside a single printable fill.
	m := &inkMapping{colors: initialColors, bySource: map[tracePixel]string{{90, 90, 90}: "#FF0000"},
		overrides: []inkOverride{{id, .25, .5, "#0000FF"}, {id, .75, .5, "#000000"}}}
	a.inks.Set(m)
	settle()
	if a.preview.Peek().PenIndices != nil {
		t.Fatal("latest explicit default lost to earlier assignment")
	}
	a.inkTool.Set("清除单块")
	inkClick(a, tt, .5, .5)
	settle()
	if len(a.inks.Peek().overrides) != 0 || !slices.Contains(a.preview.Peek().PenIndices, 1) || len(m.overrides) != 2 {
		t.Fatal("clearing merged fill did not reveal bulk rule or changed old snapshot")
	}
}

func TestColorPalettePersistence(t *testing.T) {
	a, _ := deviceTestState(t)
	if !slices.Equal(a.inks.Peek().colors, initialColors) || a.multiColor.Peek() {
		t.Fatal("incorrect first launch")
	}
	for _, c := range []penColor{{" ", "#abcdef"}, {"a\nb", "#abcdef"}, {"a", "#abcdeg"}, {"a", "#fff"}, {"a", "#ff0000"}} {
		if a.changePalette("新增", c) == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	if normalizeColors(nil) == nil {
		t.Fatal("accepted empty palette")
	}
	if err := a.changePalette("新增", penColor{" 紫 ", "#bb55ee"}); err != nil {
		t.Fatal(err)
	}
	if err := a.changePalette("设为默认", penColor{}); err != nil {
		t.Fatal(err)
	}
	want := slices.Concat([]penColor{{"紫", "#BB55EE"}}, initialColors)
	if got, err := loadPenColors(); err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	source := tracePixel{12, 34, 56}
	old := &inkMapping{colors: want, bySource: map[tracePixel]string{source: "#BB55EE"}, overrides: []inkOverride{{7, .1, .1, "#BB55EE"}}}
	a.inks.Set(old)
	if a.changePalette("删除", penColor{}) == nil {
		t.Fatal("deleted a referenced color")
	}
	if err := a.changePalette("保存修改", penColor{"绿", "#008800"}); err != nil {
		t.Fatal(err)
	}
	m := a.inks.Peek()
	if m.bySource[source] != "#008800" || m.overrides[0].hex != "#008800" || old.bySource[source] != "#BB55EE" || old.overrides[0].hex != "#BB55EE" {
		t.Fatal("change did not preserve snapshots")
	}
	if got := newInkState().inks.Peek(); got.pen(0) != m.pen(0) || len(got.overrides)+len(got.bySource) != 0 {
		t.Fatal("rules persisted or palette lost")
	}
	a.clearInks()
	if err := a.changePalette("删除", penColor{}); err != nil {
		t.Fatal(err)
	}
	path, err := userAppFilePath("colors.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	bad := newInkState()
	if data, err := os.ReadFile(path); err != nil || string(data) != "[]" || bad.inkError.Peek() == "" {
		t.Fatal("corrupt file hidden or replaced")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "blocked"), 0700); err != nil {
		t.Fatal(err)
	}
	before := a.inks.Peek()
	if a.changePalette("新增", penColor{"新", "#ABCDEF"}) == nil || before != a.inks.Peek() {
		t.Fatal("failed save published palette")
	}
}

func TestPenArtworkPressureAndPalette(t *testing.T) {
	a, _, _, settle := previewEditor(t)
	img := image.NewGray(image.Rect(0, 0, 120, 60))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for i, gray := range []uint8{35, 175} {
		draw.Draw(img, image.Rect(i*60+5, 5, i*60+55, 55), image.NewUniform(color.Gray{Y: gray}), image.Point{}, draw.Src)
	}
	a.multiColor.Set(true)
	a.finishImport(0, "灰阶.png", img, nil)
	a.imageX.Set(40)
	a.imageY.Set(60)
	a.imageScale.Set(120)
	a.inks.Set(&inkMapping{colors: initialColors, bySource: map[tracePixel]string{{35, 35, 35}: "#FF0000", {175, 175, 175}: "#0000FF"}})
	check := func(light float64) {
		t.Helper()
		settle()
		job, err := a.currentJob()
		if err != nil {
			t.Fatal(err)
		}
		batches, err := job.colorBatches()
		if err != nil || len(batches) != 3 {
			t.Fatalf("missing outlines or fills: %d %v", len(batches), err)
		}
		for i, b := range batches {
			want := 1.
			if i == 2 {
				want = light
			}
			for j := range b.Paths {
				if b.downZ(j) != want {
					t.Fatalf("pen %d: Z=%g want %g", i, b.downZ(j), want)
				}
			}
		}
	}
	check(1)
	a.switchPen(brush)
	a.penDownZ.Set(1)
	a.pressureCount.Set(2)
	check(1.1)
	a.adaptivePressure.Set(true)
	check(1.1)
	a.switchPen(gel)
	check(1)
}

func TestColorPlaybackAndTravel(t *testing.T) {
	a, _ := deviceTestState(t)
	v := plotPreview{Paths: [][]point{{{10, 10}, {20, 20}}, {{21, 20}, {23, 24}}, {{26, 28}, {32, 36}}}, PenIndices: []int{0, 1, 1}, RegionIDs: []int{7, 7, 7}}
	v.Config = a.plotConfig()
	v.Config.inks = a.inks.Peek()
	a.preview.Set(v)
	a.advancePlayback()
	if a.playEnd.Peek() != 1 {
		t.Fatal("playback skipped pen change")
	}
	a.advancePlayback()
	if a.playEnd.Peek() != 3 {
		t.Fatal("playback split one color and region")
	}
	want := math.Hypot(108, 108) + math.Hypot(107, 108) + 5
	if lifts, mm := previewMotion(v); lifts != 3 || math.Abs(mm-want) > 1e-8 {
		t.Fatal(lifts, mm)
	}
	var legs [][2]point
	v.eachTravel(10, 10, 2, func(a, b point) { legs = append(legs, [2]point{a, b}) })
	if len(legs) != 3 || legs[0][1] != (point{128, 128}) || legs[1][0] != legs[0][1] {
		t.Fatal(legs)
	}
}
