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

func setTestPens(a *appState, hexes ...string) {
	next := *a.inks.Peek()
	next.active = nil
	if len(hexes) > 0 {
		next.active = make(map[string]bool, len(hexes))
		for _, hex := range hexes {
			next.active[hex] = true
		}
	}
	a.publishInks(&next)
}

func setHatchRules(t *testing.T, a *appState, rules ...hatchRule) {
	t.Helper()
	next := *a.inks.Peek()
	for _, rule := range rules {
		if err := next.setRule(-1, rule); err != nil {
			t.Fatal(err)
		}
	}
	a.inks.Set(&next)
}

func TestInkCanvasRulesAndFinalShapes(t *testing.T) {
	a, tt, stats, settle := previewEditor(t)
	setTestPens(a)
	a.finishImport(0, "块.png", colorArtwork(), nil)
	a.imageScale.Set(150)
	a.imageX.Set(44)
	a.imageY.Set(75)
	a.placementXY.Set(point{136, 134})
	settle()
	check := func(want [3]int) {
		t.Helper()
		settle()
		v := a.preview.Peek()
		got := [3]int{-1, -1, -1}
		for i, path := range v.Paths {
			pen := v.penIndex(i)
			if len(v.RegionIDs) == 0 || v.RegionIDs[i] == 0 {
				if pen != 0 {
					t.Fatal("contour assigned to non-default pen")
				}
				continue
			}
			j := int((path[0].x - 52) / 50)
			if j < 0 || j > 2 || pen != want[j] {
				t.Fatalf("stroke %v uses pen %d, want %v", path, pen, want)
			}
			got[j] = pen
		}
		if got != want || len(v.ContourPaths) == 0 {
			t.Fatalf("hatches %v, want %v; contours %d", got, want, len(v.ContourPaths))
		}
	}
	check([3]int{-1, -1, -1})
	a.inkTool.Set("查看分配")
	inkClick(a, tt, .5, .5)
	if !strings.Contains(a.inkInfo.Peek(), "HSL 0° 100% 50%") || !strings.Contains(a.inkInfo.Peek(), "未覆盖") {
		t.Fatal(a.inkInfo.Peek())
	}
	red := hatchRule{hslRange{350, 10, 50, 100, 0, 100}, "#0000FF", 1}
	setHatchRules(t, a, red)
	check([3]int{2, 2, -1})
	inkClick(a, tt, .5, .5)
	if !strings.Contains(a.inkInfo.Peek(), "蓝 #0000FF") {
		t.Fatal(a.inkInfo.Peek())
	}
	setHatchRules(t, a, hatchRule{hslRange{90, 150, 50, 100, 0, 100}, "#0000FF", 1})
	check([3]int{2, 2, 2})
	job, err := a.currentJob()
	if err != nil {
		t.Fatal(err)
	}
	if batches, err := job.colorBatches(); err != nil || len(batches) != 2 {
		t.Fatalf("two ranges using the same pen should share a batch, got %d %v", len(batches), err)
	}
	*stats = geometryStats{}
	version := a.traceVersion
	next := *a.inks.Peek()
	red.hex = "#FF0000"
	if err := next.setRule(0, red); err != nil {
		t.Fatal(err)
	}
	a.inks.Set(&next)
	check([3]int{1, 1, 2})
	if version != a.traceVersion || stats.trace != 0 || stats.clip != 0 {
		t.Fatalf("pen reassignment recalculated geometry: %+v", stats)
	}
	before := a.inks.Peek()
	a.preprocessPinned.Set(true)
	inkClick(a, tt, .5, .5)
	a.preprocessPinned.Set(false)
	setTestPens(a, "#000000")
	check([3]int{})
	setTestPens(a)
	check([3]int{1, 1, 2})
	if !slices.Equal(a.inks.Peek().rules, before.rules) {
		t.Fatal("preview or pen toggle discarded rules")
	}
	a.addRectangle()
	a.imageX.Set(55)
	a.imageY.Set(80)
	a.rectWidth.Set(76)
	a.rectHeight.Set(18)
	settle()
	a.finalPreview.Set(true)
	check([3]int{1, 1, 2})
	if len(a.outputParts) == 0 {
		t.Fatal("missing final composition")
	}
	job, err = a.currentJob()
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
		t.Fatal("HSL rule lost after rotation and placement")
	}
	a.deleteLayer()
	settle()
	if !slices.Equal(a.inks.Peek().rules, before.rules) {
		t.Fatal("emptying canvas discarded saved ranges")
	}
}

func TestInkRulesApplyToAllLayers(t *testing.T) {
	a, _, _, settle := previewEditor(t)
	setTestPens(a)
	img := colorArtwork()
	add := func() {
		a.finishImport(0, "copy.png", img, nil)
		a.imageX.Set(20)
		a.imageY.Set(44)
		a.imageScale.Set(90)
		settle()
	}
	add()
	setHatchRules(t, a, hatchRule{hslRange{350, 10, 50, 100, 0, 100}, "#FF0000", 1})
	add()
	a.toggleHidden(1)
	settle()
	if !slices.Contains(a.preview.Peek().PenIndices, 1) {
		t.Fatal("hidden copy hid the original assignment")
	}
	a.toggleHidden(1)
	a.imageX.Set(130)
	settle()
	a.selectLayer(0)
	a.deleteLayer()
	settle()
	if !slices.Contains(a.preview.Peek().PenIndices, 1) {
		t.Fatal("deleting original removed the rule from its copy")
	}
}

func TestInkMixedSVGAndBitmap(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	setTestPens(a)
	a.finishImport(0, "色块.png", colorArtwork(), nil)
	a.imageX.Set(20)
	a.imageY.Set(50)
	a.imageScale.Set(90)
	settle()
	a.inkTool.Set("查看分配")
	setHatchRules(t, a, hatchRule{hslRange{350, 10, 50, 100, 0, 100}, "#0000FF", 1})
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

func TestPenEnabledArtworkAndRestart(t *testing.T) {
	d := sheetWorkspace(t, nil)
	red := initialColors[1]
	profile := penProfile{Depths: depthSelection{Count: 2, Ticks: [4]int{30, 10}}, Widths: [4]float64{.55, .2}}
	d.inkTarget.Set(red.Hex)
	if err := d.savePen("保存修改", red, profile); err != nil {
		t.Fatal(err)
	}
	for i, c := range []penColor{initialColors[1], initialColors[2], initialColors[0]} {
		if err := d.setPenEnabled(c.Hex, i != 2); err != nil {
			t.Fatal(err)
		}
	}
	m := *d.inks.Peek()
	for i, rule := range []hatchRule{
		{hslRange{90, 150, 0, 100, 0, 100}, "#000000", 1},
		{hslRange{350, 10, 20, 100, 0, 100}, red.Hex, 3},
		{hslRange{220, 260, 20, 100, 0, 100}, "#0000FF", 1},
	} {
		if err := m.setRule(-1, rule); err != nil {
			t.Fatal(i, err)
		}
	}
	if !d.saveAssignments(&m) {
		t.Fatal(d.inkError.Peek())
	}
	d.publishImport(0, "drawing.png", lineTestImage(), nil, nil, true)
	d.setLineArt(true)
	d.settleSheet(t)
	v := d.preview.Peek()
	if !slices.Equal(v.Config.inks.colors, initialColors[1:]) || len(v.Paths) != 4 || len(d.previewPens.Peek()) != 2 || len(d.inks.Peek().rules) != 3 {
		t.Fatal("replacement or active pen filter", v.Config.inks.colors, len(v.Paths), d.previewPens.Peek())
	}
	job, err := newPlotJob(v, true)
	if err != nil {
		t.Fatal(err)
	}
	d.penHeightsConfirmed.Set(true)
	d.contactZ.Set(1.5)
	if err := d.setPenEnabled(red.Hex, false); err != nil {
		t.Fatal(err)
	}
	d.settleSheet(t)
	v = d.preview.Peek()
	if d.multiColor.Peek() || v.Config.inks.pen(0).Hex != "#0000FF" || len(v.Paths) != 4 || d.penHeightsConfirmed.Peek() || d.contactZ.Peek() >= 0 {
		t.Fatal("single blue pen inherited assignments or confirmation")
	}
	batches, err := job.colorBatches()
	if err != nil || len(batches) != 2 || batches[0].pen() != red || batches[1].pen() != initialColors[2] {
		t.Fatal("switch changed frozen batches", err)
	}
	if err := d.setPenEnabled(red.Hex, true); err != nil {
		t.Fatal(err)
	}
	if err := d.setPenEnabled("#0000FF", false); err != nil {
		t.Fatal(err)
	}
	d.settleSheet(t)
	withStoredCalibration(t, func(a *appState, _ *ui.Tester) {
		cfg := a.plotConfig()
		if len(cfg.inks.colors) != 1 || cfg.inks.pen(0) != red || cfg.Pressure.Count != 2 || cfg.Pressure.Widths[0] != .55 || !slices.Equal(a.inks.Peek().rules, m.rules) || a.penHeightsConfirmed.Peek() {
			t.Fatal("restart lost active red pressure, saved ranges or reset semantics", cfg.inks.colors, cfg.Pressure)
		}
	})
	if d.packets.Len() != 0 {
		t.Fatal("switches moved printer")
	}
}

func TestColorPalettePersistence(t *testing.T) {
	a, _ := deviceTestState(t)
	if !slices.Equal(a.inks.Peek().colors, initialColors) || a.multiColor.Peek() {
		t.Fatal("incorrect first launch")
	}
	p := penProfile{Depths: depthSelection{Count: 2, Ticks: [4]int{40, 10}}, Widths: [4]float64{.7, .25}}
	for _, c := range []penColor{{" ", "#abcdef"}, {"a\nb", "#abcdef"}, {"a", "#abcdeg"}, {"a", "#fff"}, {"a", "#ff0000"}} {
		if a.savePen("新增", c, p) == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	if normalizeColors(nil) == nil {
		t.Fatal("accepted empty palette")
	}
	if err := a.savePen("新增", penColor{" 紫 ", "#bb55ee"}, p); err != nil {
		t.Fatal(err)
	}
	if err := a.savePen("设为默认", penColor{}, penProfile{}); err != nil {
		t.Fatal(err)
	}
	want := slices.Concat([]penColor{{"紫", "#BB55EE"}}, initialColors)
	if got, err := loadPenColors(); err != nil || !slices.Equal(got.colors, want) || got.profiles["#BB55EE"] != p {
		t.Fatal(got, err)
	}
	if single := a.singleInk.Peek(); single.pen(0) != want[0] || single.profiles["#BB55EE"] != p {
		t.Fatal("default profile not selected for single-color output")
	}
	if err := a.savePen("新增", penColor{"紫副本", "#cc66ff"}, p); err != nil {
		t.Fatal(err)
	}
	a.inkTarget.Set("#BB55EE")
	updated := penProfile{Depths: depthSelection{Count: 1, Ticks: [4]int{20}}}
	if err := a.savePen("保存修改", want[0], updated); err != nil {
		t.Fatal(err)
	}
	if a.singleInk.Peek().profiles["#BB55EE"] != updated || a.inks.Peek().profiles["#CC66FF"] != p {
		t.Fatal("profile-only edit missed the default or changed its clone")
	}
	setHatchRules(t, a, hatchRule{hslRange{0, 360, 0, 100, 0, 100}, "#BB55EE", 1})
	old := a.inks.Peek()
	if a.savePen("删除", penColor{}, penProfile{}) == nil {
		t.Fatal("deleted a referenced color")
	}
	if err := a.savePen("保存修改", penColor{"绿", "#008800"}, updated); err != nil {
		t.Fatal(err)
	}
	m := a.inks.Peek()
	if m.rules[0].hex != "#008800" || old.rules[0].hex != "#BB55EE" || old.palette != m.palette {
		t.Fatal("change did not preserve snapshots")
	}
	if _, stale := m.profiles["#BB55EE"]; stale || m.profiles["#008800"] != updated || old.profiles["#BB55EE"] != updated {
		t.Fatal("color change lost a profile or mutated the old palette")
	}
	if got := newInkState().inks.Peek(); got.pen(0) != m.pen(0) || got.profiles["#008800"] != updated ||
		got.profiles["#CC66FF"] != p || !slices.Equal(got.rules, m.rules) || got.palette.match(tracePixel{}) != 1 {
		t.Fatal("palette or renamed pen's range lost")
	}
	a.clearInks()
	if err := a.savePen("删除", penColor{}, penProfile{}); err != nil {
		t.Fatal(err)
	}
	if _, stale := a.inks.Peek().profiles["#008800"]; stale || a.inks.Peek().profiles["#CC66FF"] != p {
		t.Fatal("deletion left a stale profile or removed its clone")
	}
	path, err := userAppFilePath("colors.json")
	if err != nil {
		t.Fatal(err)
	}
	before := a.inks.Peek()
	for _, bad := range []penProfile{{}, {Depths: depthSelection{Count: 2, Ticks: [4]int{10, 20}}}} {
		if a.savePen("保存修改", before.pen(0), bad) == nil || before != a.inks.Peek() {
			t.Fatal("invalid profile replaced an existing pen")
		}
	}
	if a.savePen("新增", penColor{strings.Repeat("x", maxAppSettingsSize), "#ABCDEF"}, p) == nil || before != a.inks.Peek() {
		t.Fatal("saved a palette that cannot be reloaded")
	}
	if got, err := loadPenColors(); err != nil || !slices.Equal(got.colors, before.colors) || got.profiles["#CC66FF"] != p {
		t.Fatal("failed save overwrote stored palette", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "blocked"), 0700); err != nil {
		t.Fatal(err)
	}
	if a.savePen("新增", penColor{"新", "#ABCDEF"}, p) == nil || before != a.inks.Peek() {
		t.Fatal("failed save published palette")
	}
}

func TestDamagedPaletteIsNotOverwritten(t *testing.T) {
	a, _ := deviceTestState(t)
	path, err := userAppFilePath("colors.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{
		`[]`,
		`[{"name":"蓝","hex":"#0000ff","kind":"invalid"}]`,
		`[{"name":"蓝","hex":"#0000ff","profile":null}]`,
		`[{"name":"蓝","hex":"#0000ff","profile":{"depths":{"Count":5}}}]`,
		`[{"name":"蓝","hex":"#0000ff","profile":{"depths":{"Count":2,"Ticks":[20]}}}]`,
		`[{"name":"蓝","hex":"#0000ff","profile":{"depths":{"Count":1,"Ticks":[20]},"widths":[null]}}]`,
		`[{"name":"蓝","hex":"#0000ff","profile":{"depths":{"Count":1,"Ticks":[20]},"widths":[-1]}}]`,
		`[{"name":"蓝","hex":"#0000ff","profile":{"depths":{"Count":1,"Ticks":[20]},"widths":[0,-1]}}]`,
		`[{"name":"蓝","hex":"#0000ff"}]` + strings.Repeat(" ", maxAppSettingsSize),
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		a.inkState = newInkState()
		a.migratePens()
		if a.inkError.Peek() == "" {
			t.Fatalf("accepted corrupt palette: %.100s", data)
		}
		a.inkError.Set("")
		if err := a.savePen("新增", penColor{"新", "#ABCDEF"}, penProfile{Depths: depthSelection{Count: 1}}); err == nil {
			t.Fatal("allowed overwrite after failed load")
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != data {
			t.Fatal("corrupt file replaced", err)
		}
	}
}

func TestInkPaletteMigrationAndRules(t *testing.T) {
	a, _ := deviceTestState(t)
	path, err := userAppFilePath("colors.json")
	if err != nil {
		t.Fatal(err)
	}
	legacy := `[{"name":"紫","hex":"#bb55ee"},{"name":"朱红","hex":"#ff0000","kind":"brush"},
		{"name":"蓝","hex":"#0000ff","profile":{"depths":{"Count":2,"Ticks":[17,8,0,0]},"widths":[0.5,0.2,0,0]}}]`
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	a.inkState = newInkState()
	old := a.inks.Peek()
	old.contourHex = "#BB55EE"
	old.contours = []inkOverride{{layerID: 7, u: .2, v: .3, hex: "#FF0000", level: 1}}
	purple, red := a.legacyProfile(a.penKind.Peek()), a.legacyProfile(brush)
	blue := penProfile{Depths: depthSelection{Count: 2, Ticks: [4]int{17, 8}}, Widths: [4]float64{.5, .2}}
	a.migratePens()
	m := a.inks.Peek()
	if m.profiles["#BB55EE"] != purple || m.profiles["#FF0000"] != red || m.profiles["#0000FF"] != blue ||
		a.singleInk.Peek().profiles["#BB55EE"] != purple || len(old.profiles) != 1 {
		t.Fatal("migration failed to fill only missing profiles")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != legacy {
		t.Fatal("migration rewrote the palette on startup", err)
	}
	a.inkTarget.Set("#FF0000")
	if err := a.savePen("删除", penColor{}, penProfile{}); err == nil {
		t.Fatal("removed a pen assigned to one contour")
	}
	if err := a.savePen("保存修改", penColor{"暖红", "#ff1100"}, red); err != nil {
		t.Fatal(err)
	}
	edited := a.inks.Peek()
	got := newInkState().inks.Peek()
	if got.profiles["#FF1100"] != red || got.profiles["#BB55EE"] != purple || got.profiles["#0000FF"] != blue ||
		got.contourHex != "" || len(got.contours) != 0 || edited.contours[0].hex != "#FF1100" || old.contours[0].hex != "#FF0000" {
		t.Fatalf("rename lost profiles, mutated snapshot, or persisted assignments: %+v", got)
	}
	if data, err := os.ReadFile(path); err != nil || strings.Contains(string(data), `"kind"`) {
		t.Fatal("legacy metadata persisted after editing", err)
	}
	cleared := *edited
	cleared.retarget("#FF1100", "")
	if cleared.referenced("#FF1100") || !cleared.referenced("#BB55EE") || !edited.referenced("#FF1100") || cleared.profiles["#FF1100"] != red {
		t.Fatal("clearing current pen changed another assignment, profile or snapshot")
	}
	a.clearInks()
	if a.inks.Peek().profiles["#FF1100"] != red || a.inks.Peek().referenced("#BB55EE") {
		t.Fatal("clearing assignments lost the profile or kept a contour assignment")
	}
	frozen := got.frozen()
	delete(got.profiles, "#0000FF")
	if frozen.profiles["#0000FF"] != blue {
		t.Fatal("frozen job shares profiles with palette")
	}
}

func TestInkSVGContourEditingAndFinalOutput(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	setTestPens(a)
	a.showContours.Set(true)
	a.inks.Set(&inkMapping{colors: initialColors, contourHex: "#0000FF"})
	src := newSVGPreviewImage(svgArtwork{Width: 10, Height: 10, Paths: [][]point{
		{{1, 2.5}, {9, 2.5}}, {{1, 7.5}, {9, 7.5}},
	}})
	add := func(x float64) {
		a.finishImport(0, "横线.svg", src, nil)
		a.imageX.Set(x)
		a.imageY.Set(55)
		a.imageScale.Set(60)
		settle()
	}
	add(20)
	a.inkTool.Set("指定单轮廓")
	a.inkTarget.Set("#FF0000")
	inkClick(a, tt, .5, .25)
	settle()
	first := a.inks.Peek()
	if len(first.contours) != 1 || !slices.Equal(a.preview.Peek().PenIndices, []int{1, 2}) {
		t.Fatalf("SVG pick without hatching: %s, pens=%v", a.inkInfo.Peek(), a.preview.Peek().PenIndices)
	}
	inkClick(a, tt, .5, .5)
	if a.inks.Peek() != first {
		t.Fatal("blank SVG area reassigned a contour")
	}
	add(130)
	if !slices.Equal(a.preview.Peek().PenIndices, []int{1, 2, 2, 2}) {
		t.Fatal("duplicate import inherited contour assignment")
	}
	a.selectLayer(0)
	a.rotateBy(1)
	a.imageX.Set(35)
	a.imageScale.Set(80)
	settle()
	a.inkTool.Set("查看分配")
	inkClick(a, tt, .75, .5)
	if !strings.Contains(a.inkInfo.Peek(), "红 #FF0000 · 单轮廓") || a.inks.Peek() != first {
		t.Fatal("rotation or inspection changed mapping", a.inkInfo.Peek())
	}
	a.addRectangle()
	a.imageX.Set(30)
	a.imageY.Set(50)
	a.rectWidth.Set(180)
	a.rectHeight.Set(100)
	settle()
	a.finalPreview.Set(true)
	settle()
	job, err := a.currentJob()
	if err != nil || !slices.Equal(job.PenIndices, []int{1, 2, 2, 2, 2}) || math.Abs(job.Paths[0][0].x-95) > .01 {
		t.Fatalf("final merge lost rotated SVG assignment: %v, %v", job.PenIndices, err)
	}
	a.finalPreview.Set(false)
	a.selectLayer(0)
	settle()
	a.inkTool.Set("清除单轮廓")
	inkClick(a, tt, .75, .5)
	settle()
	if len(a.inks.Peek().contours) != 0 || !slices.Equal(a.preview.Peek().PenIndices, []int{2, 2, 2, 2, 2}) || len(first.contours) != 1 {
		t.Fatal("clearing one contour did not restore bulk assignment")
	}
	a.inkTool.Set("指定单轮廓")
	inkClick(a, tt, .75, .5)
	settle()
	a.deleteLayer()
	settle()
	if a.inks.Peek().referenced("#FF0000") || !a.inks.Peek().referenced("#0000FF") {
		t.Fatal("deleted layer left a contour rule or removed global rule")
	}
}

func TestPenArtworkPressureAndPalette(t *testing.T) {
	a, _, _, settle := previewEditor(t)
	img := image.NewGray(image.Rect(0, 0, 120, 60))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for i, gray := range []uint8{35, 175} {
		draw.Draw(img, image.Rect(i*60+5, 5, i*60+55, 55), image.NewUniform(color.Gray{Y: gray}), image.Point{}, draw.Src)
	}
	setTestPens(a)
	a.finishImport(0, "灰阶.png", img, nil)
	a.imageX.Set(40)
	a.imageY.Set(60)
	a.imageScale.Set(120)
	p := penProfile{Depths: depthSelection{Count: 4, Ticks: [4]int{40, 30, 20, 10}}, Widths: [4]float64{.8, .6, .4, .2}}
	a.centerContactZ.Set(1.5)
	if err := a.savePen("保存修改", initialColors[0], p); err != nil {
		t.Fatal(err)
	}
	m := *a.inks.Peek()
	m.contourHex, m.contourLevel = "#000000", 3
	rule := hatchRule{hslRange{0, 360, 0, 100, 0, 100}, "#000000", 0b1001}
	if err := m.setRule(-1, rule); err != nil {
		t.Fatal(err)
	}
	a.inks.Set(&m)
	check := func(dark, light float64) {
		t.Helper()
		settle()
		v := a.preview.Peek()
		job, err := a.currentJob()
		if err != nil {
			t.Fatal(err)
		}
		var present [3]bool
		for i, path := range job.Paths {
			group := 0
			if v.RegionIDs[i] != 0 {
				group = 1
				if path[0].x > 100 {
					group = 2
				}
			}
			present[group] = true
			want := [...]float64{1.35, dark, light}[group]
			if math.Abs(job.downZ(i)-want) > 1e-6 {
				t.Fatalf("group %d: Z=%g want %g", group, job.downZ(i), want)
			}
		}
		if present != [3]bool{true, true, true} {
			t.Fatal("missing contour or hatch", present)
		}
		var code strings.Builder
		if err := writeGCode(&code, job); err != nil || !strings.Contains(code.String(), "G1 Z1.350 ") {
			t.Fatal("missing contour pressure", err)
		}
	}
	check(1.3, 1.45)
	a.adaptivePressure.Set(true)
	check(1.3, 1.45)
	version := a.traceVersion
	next := m
	rule.levels = 0b0010
	if err := next.setRule(0, rule); err != nil {
		t.Fatal(err)
	}
	a.inks.Set(&next)
	check(1.4, 1.4)
	if version != a.traceVersion || m.rules[0].levels != 9 {
		t.Fatal("changing levels retraced the image or changed a snapshot")
	}
	if err := a.savePen("保存修改", initialColors[0], penProfile{Depths: depthSelection{Count: 1}}); err == nil || a.inks.Peek() != &next {
		t.Fatal("removing selected pressure levels invalidated existing assignments")
	}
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
