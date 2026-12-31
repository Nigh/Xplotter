package main

import (
	"encoding/json"
	"image"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func contactTestMap() levelMap {
	m := levelMap{X: 28, Y: 28, W: 200, H: 200, BaseZ: 1, Lines: 17, StepTicks: 5, SpanTicks: 80}
	for i := range m.Counts {
		m.Counts[i] = 5 + 2*(i%5)
	}
	return m
}

func TestSurfacePreview(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		previewPanel(a)
	}, 900, 850)
	defer tt.Close()
	defer a.closeLife()
	tt.Frame()
	if box, ok := tt.AccessByRole(ui.RoleCheckBox, "纸面等高线"); !ok || !box.Disabled {
		t.Fatal("surface requires applied calibration")
	}
	m := levelMap{X: 28, Y: 28, W: 200, H: 200, BaseZ: 1}
	for i := range m.Counts {
		m.Counts[i] = 1 + i/5*4
	}
	a.level.Set(m)
	a.centerContactZ.Set(m.contact(point{plotHomeX, plotHomeY}))
	a.appliedDepths.Set(depthSelection{Count: 1})
	tt.Frame()
	if err := tt.Click("纸面等高线"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	bed := a.previewBed(a.canvas.Bounds(), 256)
	img := tt.Image()
	if !strings.Contains(a.surface.Get().legend, "0.937 至红高 1.463") {
		t.Fatal(a.surface.Get().legend)
	}
	for _, pos := range []point{{110, 40}, {110, 216}, {8, 8}, {248, 8}, {8, 248}, {248, 248}} {
		y := pos.y
		p := previewPoint(pos, bed.x, bed.y, bed.scale, bed.size)
		c := img.RGBAAt(int(p[0]), int(p[1]))
		if y < 128 && int(c.R)-int(c.B) < 60 || y > 128 && int(c.B)-int(c.R) < 60 {
			t.Fatalf("wrong elevation color at Y %v: %v", y, c)
		}
	}
	original := a.surface.Get()
	a.applyContactBase(1.35)
	tt.Frame()
	if a.centerContactZ.Peek() != 1.35 || a.surface.Get().bitmap != original.bitmap || !tt.HasText(original.legend) || !tt.HasText("原标定底图") {
		t.Fatal("changing paper replaced the original surface or legend")
	}
	for i := range m.Counts {
		m.Counts[i] = 1
	}
	a.level.Set(m)
	a.centerContactZ.Set(m.contact(point{plotHomeX, plotHomeY}))
	tt.Frame()
	if !tt.HasText("纸面接触 Z 1.000 mm · 绘制区等高") {
		t.Fatal("flat surface legend missing")
	}
	a.finalPreview.Set(true)
	tt.Frame()
	if a.surface.Get().bitmap != nil {
		t.Fatal("surface visible in final preview")
	}
}

func TestLevelPatternAndExtrapolation(t *testing.T) {
	cfg := defaultPlotConfig()
	for _, m := range []levelMap{{X: 5, Y: 5, W: 40, H: 70}, {X: 5, Y: 5, W: 246, H: 70}, {X: 30, Y: 12, W: 40, H: 200}} {
		v, err := levelPreview(cfg, m)
		if err != nil || len(v.Paths) != 425 {
			t.Fatalf("pattern: %v, %d paths", err, len(v.Paths))
		}
		for i, line := range v.Paths {
			width := 4.0
			if (17-i%17)%5 == 0 {
				width = 6
			}
			if i%17%2 != 0 {
				width = -width
			}
			if math.Abs(line[1].x-line[0].x-width) > 1e-9 {
				t.Fatalf("wrong tick length or direction at %d", i)
			}
			if min(line[0].x, line[1].x) < m.X-1e-9 || max(line[0].x, line[1].x) > m.X+m.W+1e-9 || line[0].y < m.Y-1e-9 || line[0].y > m.Y+m.H+1e-9 || math.Abs(v.PathZ[i]-float64(16-i%17)*.025) > 1e-9 {
				t.Fatalf("line %d: %v Z=%g", i, line, v.PathZ[i])
			}
		}
		if v.Paths[0][0] != (point{m.X + 1, m.Y + m.H}) || v.Paths[424][1].x != m.X+m.W-1 {
			t.Fatal("pattern order or extent")
		}
	}
	for _, m := range []levelMap{{X: 5, Y: 5, W: 39.99, H: 80}, {X: 5, Y: 5, W: 100, H: 69.99}, {X: 6, Y: 5, W: 246, H: 70}} {
		if _, err := levelPreview(cfg, m); err == nil {
			t.Fatalf("accepted invalid frame %+v", m)
		}
	}
	m := levelMap{X: 25, Y: 30, W: 106, H: 112.8}
	cfg.PenUpZ = .499
	if _, err := levelPreview(cfg, m); err == nil {
		t.Fatal("insufficient ladder clearance")
	}
	for i := range m.Counts {
		m.Counts[i] = 4 + i%5 + 2*(i/5)
	}
	for _, p := range []point{{28, 136.4}, {40.5, 123.9}, {128, 36.4}, {3, 161.4}, {178, 11.4}} {
		want := .025 * (4 + (p.x-28)/25 + 2*(136.4-p.y)/25)
		if math.Abs(m.height(p)-want) > 1e-9 {
			t.Fatalf("height at %v = %g want %g", p, m.height(p), want)
		}
	}
}

func TestLevelPanel(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			settingsPanel(a)
			previewPanel(a)
		})
	}, 1420, 1100)
	defer tt.Close()
	defer a.closeLife()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("画纸管理")
	// Leave room for negative correction beyond the zero-ink corner.
	a.calibrationZ.Set(1)
	run := a.scanSnapshot()
	if !run.valid() {
		t.Fatal("missing calibration frame")
	}
	a.rememberLevel(run)
	a.depths.Set(depthSelection{Count: 1, Ticks: [4]int{1}})
	a.levelBox.Set(levelMap{X: 5, Y: 5, W: 40, H: 70})
	tt.Frame()
	for i := range 24 {
		a.levelCounts[i].Set("8")
	}
	a.levelCounts[0].Set("0")
	a.levelCounts[24].Set("18")
	tt.Frame()
	if btn, ok := tt.AccessByRole(ui.RoleButton, "仅应用等高线"); !ok || !btn.Disabled {
		t.Fatal("invalid count accepted")
	}
	field, ok := tt.AccessByRole(ui.RoleTextField, "第 5 行第 5 列可见线数")
	if !ok || field.Bounds.Empty() {
		t.Fatal("missing last count field")
	}
	tt.ClickAt(field.Bounds.Center())
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("17")
	tt.Frame()
	click("仅应用等高线")
	want := run
	for i := range want.Counts {
		want.Counts[i] = 8
	}
	want.Counts[0], want.Counts[24] = 0, 17
	if a.level.Peek() != want || !a.arcFitting.Peek() {
		t.Fatalf("wrong output frame or counts: %+v", a.level.Peek())
	}
	checkMap := func(m levelMap) {
		t.Helper()
		c, err := loadCalibration()
		if err != nil || c.Level != m || a.level.Peek() != m {
			t.Fatalf("unexpected active or saved calibration: %+v %+v %v", a.level.Peek(), c, err)
		}
	}
	a.levelCounts[12].Set("9")
	tt.Frame()
	click("仅应用等高线")
	checkMap(want)
	click("取消")
	checkMap(want)
	click("仅应用等高线")
	click("确认只替换底图")
	want.Counts[12] = 9
	checkMap(want)
	down := a.penDownZ.Peek()
	for _, size := range [][2]float32{{1120, 720}, {1420, 900}} {
		tt.Resize(size[0], size[1])
		bottom := func() { tt.Scroll(ui.Point{X: 20, Y: 300}, 0, 1200) }
		bottom()
		a.penHeightsConfirmed.Set(true)
		click("清除校准数据")
		bottom()
		checkMap(want)
		if !tt.HasText("将永久清除调平底图和接触高度") || tt.HasText("清除校准数据") {
			t.Fatal("clear must switch to an explicit warning and confirmation")
		}
		btn, ok := tt.AccessByRole(ui.RoleButton, "确认清除画纸校准")
		p := btn.Bounds.Center()
		if !ok || btn.Disabled || btn.Bounds.Empty() || !image.Pt(int(p.X), int(p.Y)).In(tt.Image().Bounds()) {
			t.Fatalf("clear confirmation inaccessible at %v", size)
		}
		click("取消")
		checkMap(want)
		if !a.penHeightsConfirmed.Peek() {
			t.Fatal("cancel cleared height confirmation")
		}
	}
	tt.Resize(1420, 1100)
	a.busy.Set(true)
	tt.Frame()
	if btn, ok := tt.AccessByRole(ui.RoleButton, "清除校准数据"); !ok || !btn.Disabled {
		t.Fatal("clear available during device task")
	}
	a.busy.Set(false)
	a.waitingForPen.Set(true)
	tt.Frame()
	if tab, ok := tt.AccessByRole(ui.RoleTab, "画纸管理"); !ok || !tab.Disabled {
		t.Fatal("calibration tab available while waiting for pen")
	}
	for _, label := range []string{"换纸调高", "验证笔压", "绘制图样", "清除校准数据"} {
		if btn, ok := tt.AccessByRole(ui.RoleButton, label); !ok || !btn.Disabled {
			t.Fatalf("%s available while waiting for pen", label)
		}
	}
	a.clearCalibration()
	checkMap(want)
	a.waitingForPen.Set(false)
	tt.Frame()
	click("清除校准数据")
	click("图像处理")
	click("画纸管理")
	if _, ok := tt.AccessByRole(ui.RoleButton, "确认清除画纸校准"); ok {
		t.Fatal("pending clear survived leaving calibration")
	}
	checkMap(want)
	legacy, err := json.Marshal(savedCalibration{Level: want, Depths: a.appliedDepths.Peek()})
	if err != nil {
		t.Fatal(err)
	}
	path, err := userAppFilePath("settings.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, legacy); err != nil {
		t.Fatal(err)
	}
	a.penHeightsConfirmed.Set(true)
	click("清除校准数据")
	click("确认清除画纸校准")
	if a.levelActive() || a.centerContactZ.Peek() >= 0 || a.penDownZ.Peek() != down || a.penHeightsConfirmed.Peek() || !a.arcFitting.Peek() {
		t.Fatal("clear did not restore unlevelled output")
	}
	for range 2 {
		c, err := loadCalibration()
		if err != nil || !c.Cleared || c.Level != (levelMap{}) || c.Depths != (depthSelection{}) || c.CenterContactZ != nil {
			t.Fatalf("legacy settings resurrected cleared calibration: %+v %v", c, err)
		}
	}
}

func TestContactPanel(t *testing.T) {
	for _, size := range [][2]float32{{1120, 720}, {1420, 900}} {
		t.Run(strconv.Itoa(int(size[0])), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("APPDATA", dir)
			t.Setenv("XDG_CONFIG_HOME", dir)
			base := 1.2
			m := contactTestMap()
			if err := saveCalibration(savedCalibration{Level: m, DepthKind: brush, CenterContactZ: &base, Depths: depthSelection{Count: 2, Ticks: [4]int{20, 5}}}); err != nil {
				t.Fatal(err)
			}
			var a *appState
			tt := ui.NewTester(func() {
				a = newAppState(ui.Current())
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
					settingsPanel(a)
					previewPanel(a)
				})
				watchPreviewCalculation(a)
				watchPreviewRepaint(a)
			}, size[0], size[1])
			defer tt.Close()
			defer a.closeLife()
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
			}
			typeValue := func(label, value string) {
				t.Helper()
				field, ok := tt.AccessByRole(ui.RoleTextField, label)
				if !ok || field.Bounds.Empty() {
					t.Fatalf("missing input %s", label)
				}
				tt.ClickAt(field.Bounds.Center())
				tt.Key(ui.Ctrl, ui.KeyA)
				tt.Type(value)
				tt.Frame()
			}
			click("画纸管理")
			for _, mode := range []string{"绘制图样", "验证笔压", "换纸调高"} {
				click(mode)
				for _, label := range []string{"连接 Bambu Lab A1", "归零并移至中心", "画纸已固定且画笔已安装", "抬笔偏移 mm", "Z− 靠近纸面", "落笔和抬笔高度已确认", "上传 SD 卡并绘制"} {
					if tt.HasText(label) {
						t.Fatalf("%s duplicates device control %s", mode, label)
					}
				}
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, "下降一级并试画正方形"); ok {
				t.Fatal("motor controls must stay in the device panel")
			}
			if !tt.HasText(adjustContactTitle) || a.editorStatus.Get() != adjustContactTitle || a.plotUnavailableReason() != "单点试画请使用换纸调高面板" || len(a.preview.Get().Paths) != 0 || a.scanSnapshot() != (levelMap{}) || tt.HasText("上传 SD 卡并绘制") {
				t.Fatal("adjustment exposed drawing controls or output", tt.Texts())
			}
			tt.Scroll(ui.Point{X: 160, Y: 400}, 0, 2000)
			typeValue("中心接触 Z mm", "0.15")
			if btn, ok := tt.AccessByRole(ui.RoleButton, "应用中心接触 Z"); !ok || !btn.Disabled || !tt.HasText("调平后落笔 Z 超出") {
				t.Fatal("unsafe draft accepted", tt.Texts())
			}
			typeValue("中心接触 Z mm", "1.350")
			if a.centerContactZ.Get() != base {
				t.Fatal("input applied before confirmation")
			}
			a.calibrationLoadError.Set("无法读取等高线底图")
			tt.Frame()
			if btn, ok := tt.AccessByRole(ui.RoleButton, "应用中心接触 Z"); !ok || !btn.Disabled || !tt.HasText("无法读取等高线底图") {
				t.Fatal("offered a manual height that cannot be saved")
			}
			a.calibrationLoadError.Set("")
			tt.Frame()
			click("应用中心接触 Z")
			if a.centerContactZ.Get() != 1.35 || a.penDownZ.Get() != 1.25 || a.busy.Get() || a.homed.Get() {
				t.Fatal("offline application failed", a.errorText.Get())
			}
			tt.Scroll(ui.Point{X: 160, Y: 400}, 0, -2000)
			typeValue("试画起点 X mm", "12.345")
			typeValue("试画起点 Y mm", "36.512")
			if a.probePoint() != (point{12.345, 36.512}) || !tt.HasText("部分高度使用外推值") {
				t.Fatal("numeric point", a.probePoint())
			}
			frame := a.levelBox.Get()
			bed := a.previewBed(a.canvas.Bounds(), 256)
			at := func(p point) ui.Point {
				xy := previewPoint(p, bed.x, bed.y, bed.scale, bed.size)
				return ui.Point{X: xy[0], Y: xy[1]}
			}
			start := point{176, 128}
			tt.ClickAt(at(start))
			tt.Frame()
			if a.probePoint() != start || a.levelBox.Get() != frame || a.scanX.Get() != .5 || a.scanY.Get() != .5 || a.machineX.Get() != 0 || a.machineY.Get() != 0 {
				t.Fatal("selection moved frame or machine", a.probePoint())
			}
			img := tt.Image()
			if !tt.HasText("单点试画 · 5 × 5 mm 正方形") {
				t.Fatal("missing probe dimensions")
			}
			for _, q := range []point{start, {178.5, 128}, {181, 130.5}, {178.5, 133}, {176, 130.5}} {
				p := at(q)
				c := img.RGBAAt(int(p.X), int(p.Y))
				if int(c.R)-int(c.G) < 45 || int(c.G)-int(c.B) < 35 {
					t.Fatalf("missing orange at %v: %v", q, c)
				}
			}
			tt.ClickAt(at(point{3, 100}))
			if a.probePoint() != start || !strings.Contains(a.status.Get(), "超出绘制区") {
				t.Fatal("out-of-range click")
			}
			a.sdActive.Set(true)
			tt.Frame()
			tt.ClickAt(at(point{80, 80}))
			if btn, ok := tt.AccessByRole(ui.RoleButton, "应用中心接触 Z"); !ok || !btn.Disabled || a.probePoint() != start {
				t.Fatal("editing while locked")
			}
			a.sdActive.Set(false)
			tt.Frame()
			tt.Scroll(ui.Point{X: 160, Y: 400}, 0, 2000)
			typeValue("中心接触 Z mm", "1.500")
			tt.Scroll(ui.Point{X: 160, Y: 400}, 0, -2000)
			click("录入与选档")
			if a.contactDraft.Get() != 1.35 {
				t.Fatal("retained draft on exit")
			}
			tt.Scroll(ui.Point{X: 160, Y: 400}, 0, 2000)
			click("清除校准数据")
			tt.Scroll(ui.Point{X: 160, Y: 400}, 0, 2000)
			if !tt.HasText("确认清除画纸校准") || a.level.Get() != m {
				t.Fatal("missing clear confirmation")
			}
			click("取消")
			if a.level.Get() != m || tt.HasText("确认清除画纸校准") {
				t.Fatal("clear cancellation")
			}
		})
	}
}

func TestLevelFrameDrag(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.editorTab.Set(1)
	settle()
	bed := a.previewBed(a.canvas.Bounds(), 256)
	at := func(x, y float64) ui.Point {
		xy := previewPoint(point{x, y}, bed.x, bed.y, bed.scale, bed.size)
		return ui.Point{X: xy[0], Y: xy[1]}
	}
	m := a.levelFrame()
	tt.Drag(at(m.X+m.W, m.Y+m.H), at(m.X+10, m.Y+120))
	settle()
	box := a.levelFrame()
	if box.W != 40 || math.Abs(box.H-120) > 1 {
		t.Fatalf("aspect ratio locked: %+v", box)
	}
	tt.Drag(at(box.X+20, box.Y+60), at(120, 160))
	settle()
	box = a.levelFrame()
	if math.Abs(box.X-100) > 1 || math.Abs(box.Y-100) > 1 {
		t.Fatalf("move failed: %+v", box)
	}
	tt.Drag(at(box.X, box.Y), at(box.X+35, box.Y+110))
	settle()
	if a.levelFrame().H != 70 || a.levelFrame().W != 40 {
		t.Fatalf("minimum size: %+v", a.levelFrame())
	}
}

func TestPenLevelFrameRestore(t *testing.T) {
	// A saved legacy pattern at the upper edge must keep its original samples.
	m := levelMap{X: 5, Y: 181, W: 246, H: 70, BaseZ: 1}
	for i := range m.Counts {
		m.Counts[i] = 5 + i%5
	}
	base := m.contact(point{plotHomeX, plotHomeY})
	saved := savedCalibration{Level: m, DepthKind: gel, Depths: depthSelection{Count: 1}, CenterContactZ: &base}
	a, tt, _ := contactTester(t, &saved, func(string) error { t.Error("pen switch sent motion"); return nil })
	for _, kind := range []penKind{brush, gel} {
		a.switchPen(kind)
		tt.Frame()
		got, box := a.level.Peek(), a.levelFrame()
		if got != m || a.lastLevel.Peek() != m || got.sample(0) != (point{8, 244.6}) || got.correction(point{60, 70}) != m.correction(point{60, 70}) {
			t.Fatalf("%s changed saved samples: %+v", kind, got)
		}
		if !box.valid() || box.Wide != (kind == brush) || box.Y+box.H != 251 || kind == brush && box.H != 140 || kind == gel && box.H != 70 {
			t.Fatalf("%s draft not fitted to bed: %+v", kind, box)
		}
	}
}

func TestPenWideFrameDrag(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.switchPen(brush)
	a.editorTab.Set(1)
	settle()
	bed := a.previewBed(a.canvas.Bounds(), 256)
	at := func(x, y float64) ui.Point {
		xy := previewPoint(point{x, y}, bed.x, bed.y, bed.scale, bed.size)
		return ui.Point{X: xy[0], Y: xy[1]}
	}
	m := a.levelFrame()
	tt.Drag(at(m.X+m.W, m.Y+m.H), at(m.X+10, m.Y+50))
	settle()
	box := a.levelFrame()
	if !box.Wide || !box.valid() || box.W != 40 || box.H != 140 {
		t.Fatalf("brush minimum: %+v", box)
	}
	tt.Drag(at(box.X+20, box.Y+70), at(240, 240))
	settle()
	box = a.levelFrame()
	if !box.valid() || box.Y != 111 || box.X != 211 {
		t.Fatalf("brush moved outside bed: %+v", box)
	}
}

func TestContactBaseOutput(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.switchPen(brush)
	settle()
	m := contactTestMap()
	d := depthSelection{Count: 2, Ticks: [4]int{20, 5}}
	a.rememberLevel(m)
	for i, n := range m.Counts {
		a.levelCounts[i].Set(strconv.Itoa(n))
	}
	a.depths.Set(d)
	tt.Frame()
	a.applyCalibration()
	settle()
	if math.Abs(a.centerContactZ.Peek()-1.2) > 1e-12 || math.Abs(a.penDownZ.Peek()-1.1) > 1e-12 {
		t.Fatalf("initial contact %g, down %g", a.centerContactZ.Peek(), a.penDownZ.Peek())
	}

	a.pressureGray[1].Set(101)
	a.adaptivePressure.Set(true)
	a.imageX.Set(40)
	a.imageY.Set(61)
	a.imageScale.Set(80)
	a.calibrationZ.Set(.85)
	series := contactSeries{Count: 5, Z: [5]float64{1.1, 1.2, 1.3, 1.15, 1.25}}
	a.contacts.Set(series)
	a.levelCounts[2].Set("10")
	draft := depthSelection{Count: 1, Ticks: [4]int{15}}
	a.depths.Set(draft)
	a.machineX.Set(176)
	a.machineY.Set(128)
	settle()
	before, _ := a.scanRange()
	a.penHeightsConfirmed.Set(true)
	a.contactZ.Set(1.4)
	a.applyContactBase(1.35)
	settle()
	if a.centerContactZ.Peek() != 1.35 || a.contactDraft.Peek() != 1.35 || math.Abs(a.penDownZ.Peek()-1.25) > 1e-12 ||
		math.Abs(a.extraZ[0].Peek()-1.325) > 1e-12 || a.penUpZ.Peek() != 1.979 || math.Abs(a.trialZ()-1.3) > 1e-12 {
		t.Fatalf("wrong heights: %+v, trial %g", a.settingsSnapshot(), a.trialZ())
	}
	if a.contactZ.Peek() >= 0 || a.penHeightsConfirmed.Peek() {
		t.Fatal("paper change retained pending trial or height confirmation")
	}
	if after, _ := a.scanRange(); after != before || a.calibrationZ.Peek() != .85 || a.contacts.Peek() != series ||
		a.level.Peek() != m || a.lastLevel.Peek() != m || a.levelCounts[2].Peek() != "10" ||
		a.appliedDepths.Peek() != d || a.depths.Peek() != draft || a.pressureGray[1].Peek() != 101 ||
		!a.adaptivePressure.Peek() || a.imageX.Peek() != 40 || a.imageY.Peek() != 61 || a.imageScale.Peek() != 80 {
		t.Fatal("paper change altered scan data, draft, pressure or layout")
	}

	checkOutput := func(want ...string) {
		t.Helper()
		job, err := a.currentJob()
		if err != nil || job.Level == nil || *job.Level != m {
			t.Fatalf("leveled job: %v, map %+v", err, job.Level)
		}
		var out strings.Builder
		if err := writeGCode(&out, job); err != nil {
			t.Fatal(err)
		}
		for _, cmd := range want {
			if !strings.Contains(out.String(), cmd) {
				t.Fatalf("missing %q", cmd)
			}
		}
	}
	cfg := a.plotConfig()
	line := []point{{176, 128}, {176, 129}}
	a.preview.Set(plotPreview{Config: cfg, Paths: [][]point{line, line}, PathZ: []float64{cfg.PenDownZ, cfg.pressureZ(1)}})
	checkOutput("G1 Z1.300 ", "G1 Z1.375 ", "G1 X176.000 Y129.000 Z1.375 ")

	// Place the first and second circles' rightmost points at X=176 and 191.
	a.scanX.Set((166.0 - 5) / (246 - 25))
	a.calibrationMode.Set(verifyPressure)
	a.editorTab.Set(1)
	settle()
	checkOutput("G1 Z1.300 ", "G1 Z1.391 ")
	a.calibrationMode.Set(drawLadder)
	settle()
	if a.trialZ() != before.BaseZ {
		t.Fatalf("raw ladder reused adjusted contact: %g", a.trialZ())
	}
	a.calibrationMode.Set(readLadder)
	a.levelCounts[2].Set("9")
	tt.Frame()
	a.applyCalibration()
	settle()
	if a.centerContactZ.Peek() != 1.35 || a.pressureCount.Peek() != 1 || math.Abs(a.penDownZ.Peek()-1.275) > 1e-12 {
		t.Fatalf("same-map depth change lost paper height: %+v", a.settingsSnapshot())
	}
	const lower = 1.137375
	a.applyContactBase(lower)
	settle()
	saved, err := loadCalibration()
	if err != nil || saved.CenterContactZ == nil || *saved.CenterContactZ != lower || saved.Level != m || saved.Depths != draft ||
		math.Abs(a.penDownZ.Peek()-(lower-.075)) > 1e-12 || math.Abs(a.trialZ()-(lower-.025)) > 1e-12 {
		t.Fatalf("lowered single pressure lost precision: %+v %v, trial %g", saved, err, a.trialZ())
	}
}

func TestContactBaseRejected(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.applyContactBase(2)
	if a.levelActive() || a.centerContactZ.Peek() != 2 || a.trialZ() != 2 {
		t.Fatal("standalone contact must work without a map")
	}
	a.switchPen(brush)
	settle()
	m := contactTestMap()
	a.rememberLevel(m)
	for i, n := range m.Counts {
		a.levelCounts[i].Set(strconv.Itoa(n))
	}
	d := depthSelection{Count: 4, Ticks: [4]int{20, 15, 10, 5}}
	a.depths.Set(d)
	tt.Frame()
	a.applyCalibration()
	settle()
	a.applyContactBase(1.35)
	settle()
	before := a.settingsSnapshot()
	if before.Pressure.Count != 4 || math.Abs(before.Pressure.ExtraZ[1]-1.3) > 1e-12 || math.Abs(before.Pressure.ExtraZ[2]-1.325) > 1e-12 {
		t.Fatalf("four-level pressure not applied: %+v", before.Pressure)
	}
	a.penHeightsConfirmed.Set(true)
	a.contactZ.Set(1.4)
	checkUnchanged := func() {
		t.Helper()
		c, err := loadCalibration()
		if err != nil || c.CenterContactZ == nil || *c.CenterContactZ != 1.35 || c.Level != m || c.Depths != d ||
			a.settingsSnapshot() != before || a.centerContactZ.Peek() != 1.35 || a.contactDraft.Peek() != 1.35 ||
			a.level.Peek() != m || a.appliedDepths.Peek() != d || !a.penHeightsConfirmed.Peek() || a.contactZ.Peek() != 1.4 {
			t.Fatalf("rejected change committed partial state: %+v %v, settings %+v", c, err, a.settingsSnapshot())
		}
	}
	for _, z := range []float64{math.NaN(), math.Inf(1), -1, 91, .22, 89.91} {
		a.applyContactBase(z)
		tt.Frame()
		checkUnchanged()
	}
	a.depths.Set(depthSelection{Count: 1})
	a.busy.Set(true)
	a.applyContactBase(2)
	a.applyCalibration()
	a.clearCalibration()
	checkUnchanged()
}

func TestLevelPressureRegistration(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.switchPen(brush)
	a.zResolution.Set(.025)
	settle()
	m := levelMap{X: 5, Y: 5, W: 206, H: 200}
	for i := range m.Counts {
		m.Counts[i] = 4 + 2*(i%5)
	}
	a.level.Set(m)
	a.editorTab.Set(1)
	settle()
	cal, err := a.currentJob()
	if err != nil || cal.Level != nil || len(cal.Paths) != 425 {
		t.Fatalf("calibration reused old map: %v", err)
	}
	a.levelBox.Set(m)
	a.calibrationZ.Set(1)
	settle()
	run := a.scanSnapshot()
	a.calibrationZ.Set(2)
	a.rememberLevel(run)
	for i, n := range m.Counts {
		a.levelCounts[i].Set(strconv.Itoa(n))
	}
	d := depthSelection{Count: 2, Ticks: [4]int{21, 0}}
	a.depths.Set(d)
	tt.Frame()
	a.applyCalibration()
	tt.Frame()
	run.Counts = m.Counts
	saved, err := loadCalibration()
	if err != nil || saved.Level != run || a.level.Peek() != run || saved.Depths != d || saved.CenterContactZ == nil || *saved.CenterContactZ != run.contact(point{plotHomeX, plotHomeY}) {
		t.Fatalf("lost calibration: %+v %v", saved, err)
	}
	settings := a.settingsSnapshot()
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := writeAppSettingsFile(file, settings); err != nil {
		t.Fatal(err)
	}
	got, err := readAppSettingsFile(file)
	if err != nil || got.Pressure != settings.Pressure || got.PenDownZ != settings.PenDownZ || got.LiftOffset != settings.LiftOffset {
		t.Fatalf("lost pressure settings: %+v %v", got, err)
	}
	a.calibrationMode.Set(verifyPressure)
	settle()
	a.machineX.Set(108)
	a.machineY.Set(128)
	if math.Abs(a.trialZ()-1.070) > 1e-9 {
		t.Fatalf("wrong local trial height: %.3f", a.trialZ())
	}
	verify, err := a.currentJob()
	if err != nil || verify.Level == nil || len(verify.Paths) == 0 || a.scanSnapshot().W != 0 {
		t.Fatalf("verification: %v", err)
	}
	var out strings.Builder
	if err := writeGCode(&out, verify); err != nil || !strings.Contains(out.String(), "G1 X") {
		t.Fatalf("verification output: %v", err)
	}
	a.editorTab.Set(0)
	tt.Frame()
	cfg := defaultPlotConfig()
	cfg.Pressure = got.Pressure
	cfg.PenDownZ = got.PenDownZ
	line := []point{{108, 128}, {109, 128}}
	job := plotJob{Config: cfg, Paths: [][]point{line, line}, PathZ: []float64{cfg.PenDownZ, cfg.pressureZ(1)}}
	a.levelJob(&job)
	out.Reset()
	if err := writeGCode(&out, job); err != nil {
		t.Fatal(err)
	}
	for _, z := range []string{"G1 Z1.070 ", "G1 Z1.175 "} {
		if !strings.Contains(out.String(), z) {
			t.Fatalf("missing %s in %s", z, out.String())
		}
	}
	cfg.Pressure.Count = 1
	job = plotJob{Config: cfg, Paths: [][]point{line}}
	a.levelJob(&job)
	out.Reset()
	if err := writeGCode(&out, job); err != nil || !strings.Contains(out.String(), "G1 Z1.070 ") {
		t.Fatalf("single pressure: %v %s", err, out.String())
	}
}
