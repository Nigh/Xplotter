package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"image"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Exercise the same two watchers and posted callbacks as the desktop editor.
func previewEditor(t testing.TB) (*appState, *ui.Tester, *geometryStats, func()) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	stats := new(geometryStats)
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.life = context.WithValue(a.life, geometryStatsKey{}, stats)
		a.penWidth.Set(.6)
		a.hatchAngle.Set(0)
		a.penDownZ.Set(1)
		a.canvas = ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) { drawPlotPreview(a, p, r) }).OnPointer(a.handleCanvasPointer)
		watchPreviewCalculation(a)
		watchPreviewRepaint(a)
	}, 640, 640)
	t.Cleanup(tt.Close)
	t.Cleanup(a.closeLife)
	return a, tt, stats, func() {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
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
}

func previewGradient(w, h int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			i := img.PixOffset(x, y)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(x*255/w), byte(y*255/h), byte((w-x)*255/w), 255
		}
	}
	return img
}

func BenchmarkPreviewRefresh(b *testing.B) {
	a, _, stats, settle := previewEditor(b)
	img := previewGradient(1024, 768)
	b.ResetTimer()
	for i := range b.N {
		a.finishImport(0, "gradient.png", img, nil)
		settle()
		if len(a.preview.Peek().Paths) == 0 || stats.trace != i+1 {
			b.Fatalf("refresh %d: %+v", i, *stats)
		}
		if i+1 < b.N {
			a.deleteLayer()
			settle()
		}
	}
	b.ReportMetric(float64(stats.trace)/float64(b.N), "traces/op")
}

func BenchmarkLayerTranslation(b *testing.B) {
	a, _, stats, settle := previewEditor(b)
	for i := range 2 {
		a.finishImport(0, "gradient.png", previewGradient(256, 256), nil)
		a.imageX.Set(float64(20 + i*120))
		a.imageY.Set(40)
		a.imageScale.Set(80)
	}
	settle()
	*stats = geometryStats{}
	b.ResetTimer()
	for i := range b.N {
		a.imageX.Set(141 - float64(i%2))
		settle()
	}
	if *stats != (geometryStats{}) {
		b.Fatalf("warm translation rebuilt geometry: %+v", *stats)
	}
}

func TestWriteFileAtomicReplacesExistingContent(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.gcode")
	if err := os.WriteFile(existing, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(existing, []byte("replacement")); err != nil {
		t.Fatalf("atomic overwrite failed: %v", err)
	}
	got, err := os.ReadFile(existing)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "replacement" {
		t.Fatalf("existing file = %q, want replacement", got)
	}
	created := filepath.Join(dir, "new.gcode")
	if err := writeFileAtomic(created, []byte("plot")); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(created)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "plot" {
		t.Fatalf("new file = %q", got)
	}
}

func TestNativeViewKeepsMotionDisabledWithoutPrinter(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("APPDATA", configDir)
	t.Setenv("XDG_CONFIG_HOME", configDir)
	tt := ui.NewTester(view, 1420, 900)
	t.Cleanup(tt.Close)
	if !tt.HasText("XPLOTTER") || !tt.HasText("图像前处理") {
		t.Fatalf("native plotter view missing key controls: %v", tt.Texts())
	}
	tt.Resize(1120, 720)
	tt.SetScale(1.25)
	if _, ok := tt.AccessByRole(ui.RoleButton, "导出 G-code"); ok {
		t.Fatal("unexpected file export action")
	}
	if !tt.HasText("XPLOTTER") || !tt.HasText("画笔管理") || !tt.HasText("画纸管理") || !tt.HasText("抬笔偏移 mm") || !tt.HasText("添加矩形") || tt.HasText("绘制边框（先画边框，再画内容）") {
		t.Fatalf("native view lost controls after resize and scale: %v", tt.Texts())
	}
	clip, ok := tt.AccessByRole(ui.RoleCheckBox, "允许裁切")
	if !ok || !clip.Disabled || clip.Bounds.Empty() {
		t.Fatalf("inactive clipping control must keep its space: %+v", clip)
	}
	importButton, ok := tt.AccessByRole(ui.RoleButton, "导入图片")
	if !ok || importButton.Disabled {
		t.Fatalf("image import must stay available offline: %+v", importButton)
	}
	for _, required := range []string{"亮度", "对比度", "Gamma（中间调）", "保边降噪", "最小落笔长度 mm", "最密排线间距 mm", "最疏排线间距 mm", "排线端点收缩倍数", "纯白留白阈值", "圆弧拟合（减少 G-code 线段）", "圆弧拟合误差 mm", "未就绪：请先连接打印机"} {
		if !tt.HasText(required) {
			t.Errorf("missing expected control/explanation %q", required)
		}
	}
	for _, unwanted := range []string{"回执不是运动完成反馈", "指令位置，非实测", "局域网中间人", "读取 MQTT / FTPS 证书指纹", "纸张定位"} {
		if tt.HasText(unwanted) {
			t.Errorf("unwanted defensive or removed text remains: %q", unwanted)
		}
	}
	if connect, ok := tt.AccessByRole(ui.RoleButton, "连接"); !ok || connect.Disabled {
		t.Fatalf("direct connection must stay enabled: %+v", connect)
	}
	for _, name := range []string{"抬笔走边框对位", "直接绘制（实验）", "上传 SD 卡并绘制", "归零并移至中心", "确认已归零（不移动）", "Z− 靠近纸面", "将当前 Z 设为落笔高度"} {
		button, ok := tt.AccessByRole(ui.RoleButton, name)
		if !ok || !button.Disabled {
			t.Errorf("%q button available without connection or calibration: %+v", name, button)
		}
	}
	if writes := tt.OwnedWrites(); len(writes) > 0 {
		t.Errorf("reactive computations wrote signals: %v", writes)
	}
}

func TestWorkspaceSectionNavigation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	tt := ui.NewTester(view, 1120, 720)
	defer tt.Close()
	for _, step := range [][2]string{
		{"绘制参数", "全局绘制参数"}, {"路径设置", "圆弧拟合误差 mm"}, {"路径优化", ""},
		{"图层与定位", "适配纸张"}, {"路径设置", "圆弧拟合误差 mm"}, {"图层与定位", "适配纸张"},
		{"归零校准", "归零并移至中心"}, {"绘制任务", "上传 SD 卡并绘制"}, {"设备连接", "连接"},
	} {
		if err := tt.Click(step[0]); err != nil {
			t.Fatal(err)
		}
		tt.Advance(250 * time.Millisecond)
		if step[1] == "" {
			if tt.HasText("圆弧拟合误差 mm") {
				t.Fatal("path section did not collapse")
			}
			continue
		}
		nav, _ := tt.AccessNamed(step[0])
		target, ok := tt.AccessNamed(step[1])
		if !ok || target.Bounds.Empty() || target.Bounds.Y < nav.Bounds.Y+nav.Bounds.H || target.Bounds.Y+target.Bounds.H > 670 {
			t.Errorf("%s: %s outside sidebar: %+v", step[0], step[1], target.Bounds)
		}
	}
}

func TestHatchInsetMultiplierSliderRangeAndInput(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("APPDATA", configDir)
	t.Setenv("XDG_CONFIG_HOME", configDir)

	var state *appState
	tt := ui.NewTester(func() {
		state = newAppState(ui.Current())
		settingsPanel(state)
	}, 420, 1800)
	t.Cleanup(func() {
		tt.Close()
		if state != nil {
			state.closeLife()
		}
	})
	tt.Frame()

	slider, ok := tt.AccessByRole(ui.RoleSlider, "排线端点收缩倍数")
	if !ok {
		t.Fatal("hatch inset multiplier slider missing")
	}
	if slider.Min != minHatchInsetMultiplier || slider.Max != maxHatchInsetMultiplier ||
		slider.Step != 0.05 || slider.Now != defaultHatchInsetMultiplier || slider.Bounds.Empty() {
		t.Fatalf("slider = %+v", slider)
	}

	tt.ClickAt(ui.Point{
		X: slider.Bounds.X + slider.Bounds.W*.75,
		Y: slider.Bounds.Y + slider.Bounds.H/2,
	})
	tt.Frame()
	if got := state.hatchInsetMultiplier.Peek(); got <= defaultHatchInsetMultiplier || got > maxHatchInsetMultiplier {
		t.Fatalf("slider input set multiplier to %v", got)
	}
}

func TestHatchSpacingControl(t *testing.T) {
	var dense, sparse *ui.Signal[float64]
	tt := ui.NewTester(func() {
		dense, sparse = ui.NewSignal(.8), ui.NewSignal(3.2)
		hatchSpacingControl(dense, sparse)
	}, 334, 120)
	t.Cleanup(tt.Close)
	track, ok := tt.Find("排线间距")
	if !ok || track.Empty() {
		t.Fatal("missing spacing track")
	}
	at := func(mm float32) ui.Point {
		return ui.Point{X: track.X + 9 + (track.W-18)*(mm-.2)/15.8, Y: track.Center().Y}
	}
	check := func(lo, hi float64) {
		t.Helper()
		if dense.Peek() != lo || sparse.Peek() != hi {
			t.Fatalf("spacing %g..%g, want %g..%g", dense.Peek(), sparse.Peek(), lo, hi)
		}
	}
	tt.Drag(at(.8), at(6))
	check(3.2, 3.2)
	tt.Drag(at(3.2), at(.75))
	check(.75, 3.2)
	tt.Drag(at(3.2), at(.2))
	check(.75, .75)
	tt.Drag(at(.75), at(16))
	check(.75, 16)
	tt.Drag(at(.75), at(7))
	check(4, 16)
	for _, tc := range []struct {
		label, entry string
		lo, hi       float64
	}{
		{"最疏排线间距 mm", "1.5", 4, 4},
		{"最疏排线间距 mm", "12", 4, 12},
		{"最密排线间距 mm", "1.03", 1.05, 12},
		{"最疏排线间距 mm", "2.5", 1.05, 2.5},
		{"最密排线间距 mm", "3", 2.5, 2.5},
	} {
		field, ok := tt.AccessByRole(ui.RoleTextField, tc.label)
		if !ok || field.Bounds.Empty() {
			t.Fatalf("missing input %q", tc.label)
		}
		tt.ClickAt(field.Bounds.Center())
		tt.Key(ui.Ctrl, ui.KeyA)
		for _, key := range tc.entry {
			tt.Type(string(key))
		}
		check(tc.lo, tc.hi)
	}
}

func TestSketchControlsDoNotDependOnOptionalAnimeHatching(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("APPDATA", configDir)
	t.Setenv("XDG_CONFIG_HOME", configDir)
	var state *appState
	tt := ui.NewTester(func() {
		state = newAppState(ui.Current())
		state.mode.Set("动漫 · XDoG 单线线稿")
		settingsPanel(state)
	}, 420, 900)
	t.Cleanup(func() {
		tt.Close()
		state.closeLife()
	})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleSlider, "主排线角度"); ok {
		t.Fatal("hatch controls shown for plain line art")
	}
	if _, ok := tt.Find("排线间距"); ok {
		t.Fatal("spacing control shown for plain line art")
	}
	state.mode.Set("现实 · 素描交叉排线")
	tt.Frame()
	for _, label := range []string{"最密排线间距 mm", "最疏排线间距 mm"} {
		if field, ok := tt.AccessByRole(ui.RoleTextField, label); !ok || field.Disabled {
			t.Errorf("missing sketch spacing input: %s", label)
		}
	}
	for _, label := range []string{"轮廓阈值（灵敏度）", "主排线角度", "纯白留白阈值"} {
		if slider, ok := tt.AccessByRole(ui.RoleSlider, label); !ok || slider.Disabled {
			t.Errorf("missing sketch adjustment: %s", label)
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleCheckBox, "深暗部追加交叉排线"); ok {
		t.Fatal("sketch offers an ineffective extra crosshatch toggle")
	}
	state.mode.Set("动漫 · 梯度切向排线")
	tt.Frame()
	if _, ok := tt.Find("区域排线方向"); ok {
		t.Fatal("flow exposes conflicting island direction")
	}
	if _, ok := tt.AccessByRole(ui.RoleCheckBox, "深暗部追加交叉排线"); !ok || !state.hatchingEnabled() {
		t.Fatal("missing flow hatch controls")
	}
}

func TestLiftOffsetControl(t *testing.T) {
	a, tt := deviceTestState(t)
	a.confirmHome()
	a.surfaceReady.Set(true)
	tt.Frame()
	for _, label := range []string{"试抬笔", "试落笔"} {
		if button, ok := tt.AccessByRole(ui.RoleButton, label); !ok || !button.Disabled {
			t.Fatalf("%s can descend from home without a measured height", label)
		}
	}
	a.applyContactBase(1.75)
	tt.Frame()
	field, ok := tt.AccessByRole(ui.RoleTextField, "抬笔偏移 mm")
	if !ok || field.Min != .1 || field.Disabled || a.penUpZ.Get() != 2.25 {
		t.Fatal("missing default lift or minimum", field, a.penUpZ.Get())
	}
	a.penHeightsConfirmed.Set(true)
	tt.ClickAt(field.Bounds.Center())
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("0.1")
	tt.Frame()
	if a.penUpZ.Get() != 1.85 || a.penHeightsConfirmed.Get() || a.machineZ.Get() != plotHomeZ {
		t.Fatal("offset edit must update travel, clear confirmation and not move", a.penUpZ.Get())
	}
}

func TestDrawingAcceptsAbsolutePenCalibration(t *testing.T) {
	state, _ := deviceTestState(t)
	state.homed.Set(true)
	state.surfaceReady.Set(true)
	state.penDownZ.Set(90)
	state.liftOffset.Set(.1)
	state.penHeightsConfirmed.Set(true)
	if state.drawingConfiguredReason() != "" || state.penUpZ.Get() != 90.1 {
		t.Fatal("valid contact-relative lift blocked drawing")
	}
	for _, offset := range []float64{-1, 0, .099, math.NaN()} {
		state.liftOffset.Set(offset)
		if got := state.drawingConfiguredReason(); got == "" {
			t.Fatalf("unsafe lift offset %.3f allowed", offset)
		}
	}
}

func TestConfirmHomeWithoutAwaitingHomeCommand(t *testing.T) {
	state, _ := deviceTestState(t)
	state.confirmHome()
	if !state.homed.Peek() || state.awaitingHome.Peek() ||
		state.machineX.Peek() != 128 || state.machineY.Peek() != 128 || state.machineZ.Peek() != 90 {
		t.Fatalf("manual home confirmation state: homed=%v awaiting=%v XYZ=(%v,%v,%v)",
			state.homed.Peek(), state.awaitingHome.Peek(), state.machineX.Peek(), state.machineY.Peek(), state.machineZ.Peek())
	}

	state.homed.Set(false)
	state.machineX.Set(0)
	state.busy.Set(true)
	state.confirmHome()
	if state.homed.Peek() || state.machineX.Peek() != 0 {
		t.Fatal("manual confirmation moved machine state while operation busy")
	}
}

func TestManualHomeConfirmationAvailableAfterRestart(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("APPDATA", configDir)
	t.Setenv("XDG_CONFIG_HOME", configDir)
	var state *appState
	tt := ui.NewTester(func() {
		state = newAppState(ui.Current())
		state.printer = newPrinterClient(nil)
		state.printer.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
		state.applyPrinterSnapshot(state.printer.snapshot)
		devicePanel(state)
	}, 500, 1400)
	t.Cleanup(func() {
		tt.Close()
		if state != nil {
			state.closeLife()
		}
	})
	tt.Frame()

	for _, label := range []string{"落笔和抬笔高度已确认", "逐块画完再换区", "先绘制轮廓"} {
		if _, ok := tt.AccessByRole(ui.RoleCheckBox, label); !ok {
			t.Errorf("device drawing checkbox %q missing", label)
		}
	}
	trial, trialOK := tt.AccessByRole(ui.RoleButton, "试落笔")
	confirmation, confirmOK := tt.AccessByRole(ui.RoleCheckBox, "落笔和抬笔高度已确认")
	title, titleOK := tt.AccessByRole(ui.RoleText, "开始绘制")
	outlineFirst, outlineOK := tt.AccessByRole(ui.RoleCheckBox, "先绘制轮廓")
	if !trialOK || !confirmOK || confirmation.Bounds.Y <= trial.Bounds.Y || !titleOK || !outlineOK || outlineFirst.Bounds.Y <= confirmation.Bounds.Y || title.Bounds.Y <= outlineFirst.Bounds.Y {
		t.Fatal("expected pen test, confirmation, drawing order and start in sequence")
	}
	button, ok := tt.AccessByRole(ui.RoleButton, "确认已归零（不移动）")
	if !ok || button.Disabled {
		t.Fatalf("manual home confirmation unavailable: %+v", button)
	}
	state.confirmHome()
	if !state.homed.Peek() || state.machineX.Peek() != 128 || state.machineZ.Peek() != 90 {
		t.Fatalf("manual home confirmation did not restore known center: %+v", state)
	}
}

func TestMotionSettingsShowSpeedLimitsAndHelp(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("APPDATA", configDir)
	t.Setenv("XDG_CONFIG_HOME", configDir)
	var state *appState
	tt := ui.NewTester(func() {
		state = newAppState(ui.Current())
		state.printer = newPrinterClient(nil)
		devicePanel(state)
	}, 420, 2000)
	t.Cleanup(func() {
		tt.Close()
		if state != nil {
			state.closeLife()
		}
	})
	tt.Frame()

	draw, drawOK := tt.AccessByRole(ui.RoleTextField, "绘制速度 mm/min")
	travel, travelOK := tt.AccessByRole(ui.RoleTextField, "空移速度 mm/min")
	help, helpOK := tt.AccessByRole(ui.RoleText, "绘制速度控制落笔路径；空移速度控制抬笔移动。速度过高可能导致笔尖跳动或线条偏移。")
	if !drawOK || draw.Max != maxDrawFeed || !travelOK || travel.Max != maxTravelFeed ||
		!helpOK || help.Bounds.H <= 0 {
		t.Fatalf("speed controls/help missing or clipped: draw=%+v travel=%+v help=%+v", draw, travel, help)
	}
}

func TestSDUploadStatus(t *testing.T) {
	state := &appState{
		deviceFlow:    deviceFlow{stopRequested: ui.NewSignal(false), uncertain: ui.NewSignal(false), sdObserved: ui.NewSignal(true)},
		outlineActive: ui.NewSignal(false), busy: ui.NewSignal(true), sdActive: ui.NewSignal(false),
		status: ui.NewSignal("正在上传到 SD 卡…"), deviceState: ui.NewSignal("RUNNING"),
	}
	tt := ui.NewTester(func() { ui.Text(state.drawingStatus) }, 360, 100)
	t.Cleanup(tt.Close)
	if !tt.HasText("正在上传到 SD 卡…") {
		t.Fatal(tt.Texts())
	}
	state.sdActive.Set(true)
	state.busy.Set(false)
	tt.Frame()
	if !tt.HasText("SD 卡任务：RUNNING") {
		t.Fatal(tt.Texts())
	}
}

func TestSDButtonTracksCalibration(t *testing.T) {
	state, tt := deviceTestState(t)
	button, ok := tt.AccessByRole(ui.RoleButton, "上传 SD 卡并绘制")
	if !ok || !button.Disabled {
		t.Fatalf("draw button enabled before calibration: %+v", button)
	}

	state.printer.snapshot.StateAt = time.Now().Add(-time.Minute)
	state.homed.Set(true)
	state.surfaceReady.Set(true)
	tt.Frame()
	state.penHeightsConfirmed.Set(true)
	tt.Frame()
	if button, ok := tt.AccessByRole(ui.RoleButton, "上传 SD 卡并绘制"); !ok || !button.Disabled {
		t.Fatalf("draw button enabled without paths: %+v", button)
	}
	state.preview.Set(deviceTestPreview())
	tt.Frame()
	button, ok = tt.AccessByRole(ui.RoleButton, "上传 SD 卡并绘制")
	if !ok || button.Disabled {
		t.Fatalf("draw button stayed disabled after calibration: %+v", button)
	}

	state.sdActive.Set(true)
	tt.Frame()
	button, ok = tt.AccessByRole(ui.RoleButton, "上传 SD 卡并绘制")
	if !ok || !button.Disabled {
		t.Fatalf("draw button stayed enabled during motion: %+v", button)
	}
}

func TestDrawingBlockerAllowsFreshStateCheck(t *testing.T) {
	state, tt := deviceTestState(t)
	state.printer.snapshot = printerSnapshot{Connected: true, State: "RUNNING", StateAt: time.Now().Add(-time.Hour)}
	state.deviceState.Set("RUNNING")
	state.homed.Set(true)
	state.surfaceReady.Set(true)
	state.preview.Set(deviceTestPreview())
	tt.Frame()
	state.penHeightsConfirmed.Set(true)
	if reason := state.drawingUnavailableReason(); reason != "" {
		t.Fatalf("stale printer state blocked a fresh motion check: %q", reason)
	}
	clipped := deviceTestPreview()
	clipped.OutSegments = 1
	state.preview.Set(clipped)
	if reason := state.drawingUnavailableReason(); reason != "存在越界路径，请先勾选允许裁切" {
		t.Fatalf("clipped preview blocker = %q", reason)
	}
	state.clipApproved.Set(true)
	if reason := state.drawingUnavailableReason(); reason != "" {
		t.Fatalf("confirmed clipped preview remained blocked: %q", reason)
	}
}

func TestAppendDashedLineBreaksAtGaps(t *testing.T) {
	points := appendDashedLine(nil, [2]float32{0, 0}, [2]float32{12, 0})
	if len(points) != 6 || points[0] != [2]float32{0, 0} || points[1] != [2]float32{4, 0} || points[3] != [2]float32{8, 0} || points[4] != [2]float32{12, 0} {
		t.Fatalf("dashed line points = %v", points)
	}
	for _, i := range []int{2, 5} {
		if !math.IsNaN(float64(points[i][0])) || !math.IsNaN(float64(points[i][1])) {
			t.Errorf("separator %d = %v, want NaN", i, points[i])
		}
	}
}

func TestArcFittingHoverWhenLevelled(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		settingsPanel(a)
	}, 640, 2600)
	defer tt.Close()
	defer a.closeLife()
	a.level.Set(levelMap{X: 28, Y: 28, W: 200, H: 200, BaseZ: 1})
	tt.Frame()
	const label = "圆弧拟合（减少 G-code 线段）"
	box, ok := tt.AccessByRole(ui.RoleCheckBox, label)
	if !ok || box.Disabled {
		t.Fatal("arc fitting unavailable while leveling")
	}
	tt.MoveTo(box.Bounds.Center())
	tt.Advance(time.Second)
	if !tt.HasText("调平时按弧长分段，每段不超过 30 mm，沿弧线性调整 Z。") {
		t.Fatal("missing leveling explanation on hover")
	}
	tt.ClickAt(box.Bounds.Center())
	tt.Frame()
	slider, ok := tt.AccessByRole(ui.RoleSlider, "圆弧拟合误差 mm")
	if !ok || !slider.Disabled {
		t.Fatal("tolerance available without fitting")
	}
	tt.MoveTo(slider.Bounds.Center())
	tt.Advance(time.Second)
	if !tt.HasText("请先开启圆弧拟合，再调整拟合误差。") {
		t.Fatal("missing tolerance explanation on hover")
	}
}

func TestCurrentJobUsesArcFittingToggle(t *testing.T) {
	preview := plotPreview{
		Paths:    [][]point{{{10, 10}, {20, 10}}},
		ArcPaths: [][]fittedArc{{}},
		Config:   defaultPlotConfig(),
	}
	state := &appState{
		preview:      ui.NewSignalFunc(preview, func(plotPreview, plotPreview) bool { return false }),
		clipApproved: ui.NewSignal(false),
		arcFitting:   ui.NewSignal(false),
		penDownZ:     ui.NewSignal(0.0),
		penUpZ:       ui.NewMemo(func() float64 { return 4 }),
		machineX:     ui.NewSignal(128.0),
		machineY:     ui.NewSignal(128.0),
		machineZ:     ui.NewSignal(90.0),
		drawFeed:     ui.NewSignal(1200.0),
		travelFeed:   ui.NewSignal(3000.0),
	}
	job, err := state.currentJob()
	if err != nil {
		t.Fatal(err)
	}
	if job.ArcFitting || len(job.ArcPaths) != 1 {
		t.Fatalf("disabled job lost cached arc path: enabled=%v cached=%d", job.ArcFitting, len(job.ArcPaths))
	}
	state.arcFitting.Set(true)
	job, err = state.currentJob()
	if err != nil {
		t.Fatal(err)
	}
	if !job.ArcFitting || len(job.ArcPaths) != 1 {
		t.Fatalf("enabled job lost cached arc path: enabled=%v cached=%d", job.ArcFitting, len(job.ArcPaths))
	}
}

func TestPreviewStatusReflectsArcFittingToggle(t *testing.T) {
	preview := plotPreview{
		Paths:          [][]point{{{10, 10}, {20, 20}}},
		SegmentsBefore: 100,
		SegmentsAfter:  40,
		OutSegments:    3,
	}
	if got, want := previewReadyStatus(preview, true), "预览就绪 · 1 条笔迹 · 当前 40 段（拟合前 100，减少 60） · 越界 3 段"; got != want {
		t.Fatalf("enabled status = %q, want %q", got, want)
	}
	if got, want := previewReadyStatus(preview, false), "预览就绪 · 1 条笔迹 · 当前 100 段（拟合后 40，可减少 60） · 越界 3 段"; got != want {
		t.Fatalf("disabled status = %q, want %q", got, want)
	}
}

func TestDrawPlotPreviewRendersPolyline(t *testing.T) {
	state := &appState{
		image:  ui.NewSignalFunc[image.Image](image.NewRGBA(image.Rect(0, 0, 20, 10)), func(a, b image.Image) bool { return a == b }),
		imageX: ui.NewSignal(80.0), imageY: ui.NewSignal(80.0), imageScale: ui.NewSignal(40.0),
		outlineFirst: ui.NewSignal(false),
		arcTolerance: ui.NewSignal(defaultArcToleranceMM), arcFitting: ui.NewSignal(false),
		penWidth: ui.NewSignal(.35), minStroke: ui.NewSignal(0.5), penDownZ: ui.NewSignal(0.0), penUpZ: ui.NewMemo(func() float64 { return 4 }),
		drawFeed: ui.NewSignal(1200.0), travelFeed: ui.NewSignal(3000.0), homed: ui.NewSignal(false),
		rotateSteps: ui.NewSignal(0), previewZoom: ui.NewSignal(1.0),
		preview: ui.NewSignalFunc(plotPreview{
			Paths: [][]point{{{100, 100}, {150, 100}}}, ContourPaths: [][]point{{{100, 100}, {150, 100}}},
		}, func(plotPreview, plotPreview) bool { return false }),
	}
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) {
			drawPlotPreview(state, p, r)
		})
	}, 256, 256)
	t.Cleanup(tt.Close)

	tt.Frame()
	img := tt.Image()
	bed := layoutPreviewBed(ui.Rect{W: 256, H: 256}, 256)
	// The 0.35 mm stroke is narrower than a pixel at this zoom.
	// Check ink on the polyline, not dark borders elsewhere on the bed.
	for x := 125.; x < 145; x++ {
		at := previewPoint(point{x, 100}, bed.x, bed.y, bed.scale, bed.size)
		if !previewHasInk(img, int(at[0]), int(at[1])) {
			t.Fatalf("missing stroke at %.1f mm", x)
		}
	}
}

func previewHasInk(img *image.RGBA, x, y int) bool {
	coverage := 0
	for dy := -1; dy <= 1; dy++ {
		coverage += 255 - int(img.RGBAAt(x, y+dy).R)
	}
	return coverage > 30
}

func TestDrawPlotPreviewFollowsArcFittingToggle(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.ArcTolerance = 0.5
	makeArc := func(center point) []point {
		path := make([]point, 8)
		for i := range path {
			angle := math.Pi / 2 * float64(i) / float64(len(path)-1)
			path[i] = point{center.x + 70*math.Cos(angle), center.y + 70*math.Sin(angle)}
		}
		return path
	}
	preview, err := preparePlotGrouped(context.Background(), [][]point{makeArc(point{128, 128}), makeArc(point{70, 70})}, 1, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.ContourArcPaths) != 1 || len(preview.ContourArcPaths[0]) == 0 ||
		len(preview.HatchArcPaths) != 1 || len(preview.HatchArcPaths[0]) == 0 {
		t.Fatal("preview did not cache contour and hatch arcs")
	}

	state := &appState{
		image:  ui.NewSignalFunc[image.Image](nil, func(a, b image.Image) bool { return a == b }),
		imageX: ui.NewSignal(0.0), imageY: ui.NewSignal(0.0), imageScale: ui.NewSignal(1.0),
		arcTolerance: ui.NewSignal(defaultArcToleranceMM), arcFitting: ui.NewSignal(false),
		penWidth: ui.NewSignal(.35), minStroke: ui.NewSignal(.5),
		penDownZ: ui.NewSignal(0.0), penUpZ: ui.NewMemo(func() float64 { return 4 }),
		drawFeed: ui.NewSignal(1200.0), travelFeed: ui.NewSignal(3000.0),
		homed: ui.NewSignal(false), outlineFirst: ui.NewSignal(false),
		showUnderlay: ui.NewSignal(false), showContours: ui.NewSignal(true), showHatches: ui.NewSignal(true),
		showTravel: ui.NewSignal(false), finalPreview: ui.NewSignal(true), previewZoom: ui.NewSignal(1.0),
		preview: ui.NewSignalFunc(preview, func(plotPreview, plotPreview) bool { return false }),
	}
	tt := ui.NewTester(func() {
		state.canvas = ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).
			Ref(&state.canvas).
			Draw(func(p *ui.Painter, r ui.Rect) { drawPlotPreview(state, p, r) })
		watchPreviewRepaint(state)
	}, 1024, 1024)
	t.Cleanup(tt.Close)
	tt.Frame()

	bed := layoutPreviewBed(ui.Rect{W: 1024, H: 1024}, cfg.BedSize)
	pixelForArc := func(center point) (int, int) {
		curvePoint := point{center.x + 70*math.Cos(math.Pi/28), center.y + 70*math.Sin(math.Pi/28)}
		canvasPoint := previewCanvasPoint(curvePoint, cfg, 0, 0, 1, bed)
		return int(math.Round(float64(canvasPoint[0]))), int(math.Round(float64(canvasPoint[1])))
	}
	contourX, contourY := pixelForArc(point{128, 128})
	hatchX, hatchY := pixelForArc(point{70, 70})
	isDark := func(img image.Image, x, y int) bool {
		r, g, b, _ := img.At(x, y).RGBA()
		return r < 50000 && g < 55000 && b < 60000
	}
	check := func(img image.Image, expected bool) {
		t.Helper()
		if isDark(img, contourX, contourY) != expected || isDark(img, hatchX, hatchY) != expected {
			t.Fatalf("contour/hatch arc pixels do not match enabled=%v", expected)
		}
	}
	check(tt.Image(), false)
	state.arcFitting.Set(true)
	tt.Frame()
	check(tt.Image(), true)
	state.arcFitting.Set(false)
	tt.Frame()
	check(tt.Image(), false)
}

func TestFinalPreviewHidesTravelAndClippedPaths(t *testing.T) {
	state := &appState{
		image:  ui.NewSignalFunc[image.Image](image.NewRGBA(image.Rect(0, 0, 20, 10)), func(a, b image.Image) bool { return a == b }),
		imageX: ui.NewSignal(80.0), imageY: ui.NewSignal(80.0), imageScale: ui.NewSignal(40.0),
		outlineFirst: ui.NewSignal(false),
		arcTolerance: ui.NewSignal(defaultArcToleranceMM),
		penWidth:     ui.NewSignal(.35), minStroke: ui.NewSignal(.5), penDownZ: ui.NewSignal(0.0), penUpZ: ui.NewMemo(func() float64 { return 4 }),
		drawFeed: ui.NewSignal(1200.0), travelFeed: ui.NewSignal(3000.0), homed: ui.NewSignal(false),
		rotateSteps: ui.NewSignal(0), showUnderlay: ui.NewSignal(true),
		showContours: ui.NewSignal(true), showHatches: ui.NewSignal(false),
		showTravel: ui.NewSignal(true), finalPreview: ui.NewSignal(true), previewZoom: ui.NewSignal(1.0),
		preview: ui.NewSignalFunc(plotPreview{}, func(plotPreview, plotPreview) bool { return false }),
	}
	state.preview.Set(plotPreview{
		Paths:               [][]point{{{80, 100}, {100, 100}}, {{160, 100}, {180, 100}}},
		ContourPaths:        [][]point{{{80, 100}, {100, 100}}},
		HatchPaths:          [][]point{{{160, 100}, {180, 100}}},
		OutOfBoundsContours: [][]point{{{80, 160}, {180, 160}}},
		Config:              state.plotConfig(),
	})
	render := func() *ui.Tester {
		return ui.NewTester(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) {
				drawPlotPreview(state, p, r)
			})
		}, 256, 256)
	}
	tt := render()
	t.Cleanup(func() {
		if tt != nil {
			tt.Close()
		}
	})
	tt.Frame()

	img := tt.Image()
	redPixels := 0
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			r, g, b, _ := img.At(x, y).RGBA()
			if r > 30000 && r > g*2 && r > b*2 {
				redPixels++
			}
		}
	}
	if redPixels != 0 {
		t.Fatalf("final preview shows %d clipped red pixels", redPixels)
	}
	bed := layoutPreviewBed(ui.Rect{W: 256, H: 256}, 256)
	lineY := int(bed.y + (bed.size-100)*bed.scale)
	contourX, hatchX := int(bed.x+90*bed.scale), int(bed.x+170*bed.scale)
	isPaper := func(x, y int) bool {
		r, g, b, _ := img.At(x, y).RGBA()
		return r > 60000 && g > 60000 && b > 60000
	}
	if !previewHasInk(img, contourX, lineY) || !isPaper(hatchX, lineY) {
		t.Fatal("contour-only preview did not hide hatch paths")
	}
	if !isPaper(int(bed.x+130*bed.scale), lineY) {
		t.Fatal("final preview shows travel path")
	}

	tt.Close()
	state.showContours.Set(false)
	state.showHatches.Set(true)
	tt = render()
	tt.Frame()
	img = tt.Image()
	if !isPaper(contourX, lineY) || !previewHasInk(img, hatchX, lineY) {
		t.Fatal("hatch-only preview did not hide contour paths")
	}
}

func TestPreviewZoomClipsToCanvasBounds(t *testing.T) {
	state := &appState{
		image:  ui.NewSignalFunc[image.Image](nil, func(a, b image.Image) bool { return a == b }),
		imageX: ui.NewSignal(0.0), imageY: ui.NewSignal(0.0), imageScale: ui.NewSignal(100.0),
		outlineFirst: ui.NewSignal(false), arcTolerance: ui.NewSignal(defaultArcToleranceMM),
		penWidth: ui.NewSignal(.35), minStroke: ui.NewSignal(.5),
		penDownZ: ui.NewSignal(0.0), penUpZ: ui.NewMemo(func() float64 { return 4 }), drawFeed: ui.NewSignal(1200.0), travelFeed: ui.NewSignal(3000.0),
		homed: ui.NewSignal(false), rotateSteps: ui.NewSignal(0), previewZoom: ui.NewSignal(8.0),
		preview:      ui.NewSignalFunc(plotPreview{}, func(plotPreview, plotPreview) bool { return false }),
		showUnderlay: ui.NewSignal(true), showContours: ui.NewSignal(true), showHatches: ui.NewSignal(true),
		showTravel: ui.NewSignal(true), finalPreview: ui.NewSignal(false),
	}
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, s.Hex("#00aa00"), 0)
			drawPlotPreview(state, p, ui.Rect{X: r.X, Y: r.Y, W: r.W / 2, H: r.H})
		})
	}, 256, 256)
	t.Cleanup(tt.Close)
	tt.Frame()

	r, g, b, _ := tt.Image().At(200, 128).RGBA()
	if r > 1000 || g < 40000 || b > 1000 {
		t.Fatalf("adjacent panel pixel changed to (%d,%d,%d)", r, g, b)
	}
}

func TestCanvasDragMovesAndScalesImage(t *testing.T) {
	bed := previewBedLayout{scale: 1, size: 256}
	move := imageDragState{
		mode: imageDragMove, start: ui.Point{X: 50, Y: 50},
		x: 10, y: 20, scale: 100, previewX: 10, previewY: 20, previewScale: 100,
	}
	moved := updateImageDrag(move, ui.Point{X: 60, Y: 55}, bed, 1, .5)
	if moved.previewX != 20 || moved.previewY != 15 || moved.previewScale != 100 {
		t.Fatalf("move transform = %+v", moved)
	}

	resize := imageDragState{mode: imageDragScale, x: 10, y: 20, scale: 100}
	resized := updateImageDrag(resize, ui.Point{X: 120, Y: 241}, bed, 1, .5)
	if resized.previewScale != 110 || resized.previewX != 10 || resized.previewY != 15 {
		t.Fatalf("proportional resize = %+v", resized)
	}
}

func TestCanvasCtrlWheelZoomsAtPointer(t *testing.T) {
	state := &appState{previewZoom: ui.NewSignal(1.0)}
	tt := ui.NewTester(func() {
		state.canvas = ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Ref(&state.canvas).OnScroll(state.handleCanvasScroll)
	}, 256, 256)
	t.Cleanup(tt.Close)

	p := ui.Point{X: 128, Y: 128}
	tt.MoveTo(p)
	bounds := state.canvas.Bounds()
	before := state.previewBed(bounds, 256)
	anchorX, anchorY := float64(bounds.X+p.X), float64(bounds.Y+p.Y)
	worldX := (anchorX - float64(before.x)) / float64(before.scale)
	worldY := (anchorY - float64(before.y)) / float64(before.scale)

	tt.HoldModifiers(ui.Ctrl)
	tt.Scroll(p, 0, -120)
	if state.previewZoom.Peek() <= 1 {
		t.Fatalf("Ctrl+wheel zoom = %v, want > 1", state.previewZoom.Peek())
	}
	after := state.previewBed(bounds, 256)
	if got := (anchorX - float64(after.x)) / float64(after.scale); math.Abs(got-worldX) > 1e-5 {
		t.Fatalf("zoom moved anchored X from %v to %v", worldX, got)
	}
	if got := (anchorY - float64(after.y)) / float64(after.scale); math.Abs(got-worldY) > 1e-5 {
		t.Fatalf("zoom moved anchored Y from %v to %v", worldY, got)
	}

	tt.HoldModifiers(0)
	zoom := state.previewZoom.Peek()
	tt.Scroll(p, 0, -120)
	if state.previewZoom.Peek() != zoom {
		t.Fatalf("wheel without Ctrl changed zoom to %v", state.previewZoom.Peek())
	}
	state.resetPreviewZoom()
	if state.previewZoom.Peek() != 1 || state.previewPanX != 0 || state.previewPanY != 0 {
		t.Fatalf("reset view = zoom %v, pan (%v,%v)", state.previewZoom.Peek(), state.previewPanX, state.previewPanY)
	}
}

func TestPreviewPanAndZoomLeaveImagePlacementUnchanged(t *testing.T) {
	var state *appState
	tt := ui.NewTester(func() {
		state = newAppState(ui.Current())
		state.image.Set(image.NewGray(image.Rect(0, 0, 10, 10)))
		state.imageX.Set(78)
		state.imageY.Set(78)
		previewPanel(state)
	}, 420, 600)
	t.Cleanup(func() {
		tt.Close()
		state.closeLife()
	})
	tt.Frame()
	click := func(label string) {
		t.Helper()
		button, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok || button.Disabled {
			t.Fatalf("preview button %q unavailable", label)
		}
		b := button.Bounds
		tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
		tt.Frame()
	}
	click("放大")
	if state.previewZoom.Peek() <= 1 {
		t.Fatal("zoom button did not enlarge the preview")
	}
	b := state.canvas.Bounds()
	before := state.previewBed(b, 256)
	center := ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2}
	end := ui.Point{X: center.X + 20, Y: center.Y - 10}
	tt.Press(center, ui.Ctrl)
	tt.MoveTo(end)
	tt.Release(end)
	after := state.previewBed(b, 256)
	if after.x != before.x+20 || after.y != before.y-10 {
		t.Fatalf("pan = %v, %v", after.x-before.x, after.y-before.y)
	}
	if state.imageX.Peek() != 78 || state.imageY.Peek() != 78 || state.imageScale.Peek() != 100 {
		t.Fatal("preview navigation changed the physical image placement")
	}
	click("适配")
	if state.previewZoom.Peek() != 1 || state.previewPanX != 0 || state.previewPanY != 0 {
		t.Fatal("fit button did not reset zoom and pan")
	}
}

func TestOutlineKeepsPreviewPlacement(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.homed.Set(true)
		a.placementXY.Set(point{140, 130})
		a.machineX.Set(140)
		a.machineY.Set(130)
		a.image.Set(image.NewGray(image.Rect(0, 0, 100, 100)))
		a.imageX.Set(78)
		a.imageY.Set(78)
		previewPanel(a)
	}, 600, 600)
	defer tt.Close()
	defer a.closeLife()
	tt.Frame()
	cfg := a.plotConfig()
	preview, err := preparePlot(context.Background(), [][]point{{{10, 10}, {90, 90}}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.preview.Set(preview)
	a.busy.Set(true)
	a.canvas.Repaint()
	tt.Frame()
	before := append([]byte(nil), tt.Image().Pix...)
	for _, pos := range []point{{100, 90}, {180, 90}, {180, 170}} {
		a.outlineActive.Set(true)
		a.machineX.Set(pos.x)
		a.machineY.Set(pos.y)
		a.canvas.Repaint()
		tt.Frame()
		if a.plotConfig().placementOffset() != (point{12, 2}) || !bytes.Equal(before, tt.Image().Pix) {
			t.Fatal("outline moved preview")
		}
	}
	a.outlineActive.Set(false)
	a.busy.Set(false)
	tt.Frame()
	bed := a.previewBed(a.canvas.Bounds(), 256)
	center := previewPoint(point{180, 170}, bed.x, bed.y, bed.scale, bed.size)
	r, g, b, _ := tt.Image().At(int(center[0]), int(center[1])).RGBA()
	if r <= g || g <= b || bytes.Equal(before, tt.Image().Pix) {
		t.Fatal("missing head marker at stopped bed position")
	}
	a.busy.Set(true)
	tt.Frame()
	if !bytes.Equal(before, tt.Image().Pix) {
		t.Fatal("marker remained during motion")
	}
	a.busy.Set(false)
	tt.Frame()
	a.homed.Set(false)
	tt.Frame()
	r, g, b, _ = tt.Image().At(int(center[0]), int(center[1])).RGBA()
	if r > g && g > b && b < 10000 {
		t.Fatal("marker remained after position invalidation")
	}
	a.homed.Set(true)
	job, err := a.currentJob()
	if err != nil || job.Config.CurrentX != 180 || job.Config.CurrentY != 170 || a.plotConfig().placementOffset() != (point{12, 2}) {
		t.Fatalf("stopped outline lost placement or motion start: %+v, %v", job.Config, err)
	}
}

func TestPreviewRegistrationDuringScale(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.CenterAtCurrentXY = true
	cfg.CurrentX, cfg.CurrentY = 160, 140
	cfg.ImageX, cfg.ImageY, cfg.ImageScale = 50, 50, 100
	// Image origin is (82,62) on the bed. Scaling must not scale the XY offset.
	if got := transformPreviewPoint(point{92, 82}, cfg, 82, 62, 50); !samePoint(got, point{87, 72}) {
		t.Fatalf("scaled image and path disagree: %v", got)
	}
}

func TestManualStopConfirmationPanel(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.printer = newPrinterClient(nil)
		a.printer.snapshot.Connected = true
		a.printer.handleReport([]byte(`{"print":{"gcode_state":"FAILED","fail_reason":"","print_error":0,"hms":[]}}`))
		a.connected.Set(true)
		a.deviceState.Set("FAILED")
		a.needsStopConfirmation.Set(a.printer.Snapshot().manualStop)
		devicePanel(a)
	}, 360, 800)
	defer tt.Close()
	defer a.closeLife()
	tt.Frame()
	button, ok := tt.AccessByRole(ui.RoleButton, "确认已手动停止（不移动）")
	if !ok || button.Disabled || button.Bounds.Empty() {
		t.Fatal("missing confirmation")
	}
	b := button.Bounds
	tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
	tt.Frame()
	if !a.printer.Snapshot().idle() || a.printer.motion || a.needsStopConfirmation.Peek() {
		t.Fatal("confirmation must not start motion")
	}
}

func TestPreviewVisibilityControlsRender(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var state *appState
	tt := ui.NewTester(func() {
		state = newAppState(ui.Current())
		previewPanel(state)
	}, 900, 600)
	t.Cleanup(func() {
		tt.Close()
		state.closeLife()
	})
	tt.Frame()
	for _, label := range []string{"底图对照", "分类底图", "轮廓", "排线", "空驶", "落笔长度", "纸面等高线", "最终效果预览"} {
		if _, ok := tt.AccessByRole(ui.RoleCheckBox, label); !ok {
			t.Errorf("preview checkbox %q missing", label)
		}
	}
}

func TestNativeViewLayerWorkspace(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.printer = newPrinterClient(nil)
		editorWorkspace(a)
		watchPreviewRepaint(a)
		watchPreviewCalculation(a)
	}, 1420, 900)
	defer tt.Close()
	defer a.closeLife()
	name := "超长中文文件名测试花卉彩色线稿绘图仪画布分层检查第一版修订版本最终稿.png"
	for i, label := range []string{"天空.png", "树影.png", name} {
		a.finishImport(0, label, previewGradient(96, 80), nil)
		a.imageScale.Set(72)
		a.imageX.Set(25 + float64(i)*60)
		a.imageY.Set(50 + float64(i)*50)
	}
	waitPreviewFrame(t, tt, func() bool { return !a.previewBusy.Peek() })
	bounds := func(label string) ui.Rect {
		t.Helper()
		n, ok := tt.AccessNamed(label)
		if !ok || n.Bounds.Empty() {
			t.Fatalf("missing %s: %+v", label, n)
		}
		return n.Bounds
	}
	for _, size := range [][2]float32{{1420, 900}, {1120, 720}} {
		tt.Resize(size[0], size[1])
		tt.SetScale(1.25)
		for _, dark := range []bool{false, true} {
			tt.SetDark(dark)
			for _, device := range []bool{true, false} {
				a.showDevice.Set(device)
				tt.Frame()
				tt.Scroll(ui.Point{X: 60, Y: 400}, 0, -2500)
				file, ok := tt.AccessByRole(ui.RoleButton, name)
				if !ok || file.Bounds.Empty() || file.Bounds.W > 240 || file.Bounds.H > 36 {
					t.Fatal("file row", file)
				}
				if file.Bounds.X+file.Bounds.W > bounds("隐藏").X || bounds("选择图层 "+name).Center().X >= file.Bounds.X {
					t.Fatal("overlapping layer controls")
				}
				if err := tt.Focus("删除选中"); err != nil || !tt.Focused("删除选中") {
					t.Fatal("focus", err)
				}
				before := a.canvas.Bounds()
				if before.W < 280 || before.H < 180 {
					t.Fatal("canvas clipped", before)
				}
				for _, label := range []string{"底图对照", "分类底图", "轮廓", "排线", "空驶", "落笔长度", "纸面等高线", "最终效果预览"} {
					r := bounds(label)
					if r.X < before.X-1 || r.X+r.W > before.X+before.W+1 || r.Y+r.H > before.Y {
						t.Fatal("toolbar overflow", label, r, before)
					}
				}
				// Place the preprocessing section in view regardless of primary-layer controls.
				pin, ok := tt.Find("锁定彩色预览")
				if !ok {
					t.Fatal("missing preprocessing section")
				}
				tt.Scroll(ui.Point{X: 60, Y: 400}, 0, pin.Y-240)
				prev := bounds("锁定彩色预览")
				for _, label := range []string{"亮度", "对比度", "Gamma（中间调）", "保边降噪", "细节锐化"} {
					slider, ok := tt.AccessByRole(ui.RoleSlider, label)
					if !ok || slider.Bounds.Empty() || slider.Bounds.Y < prev.Y+prev.H {
						t.Fatal("slider layout", label, slider.Bounds, prev)
					}
					prev = slider.Bounds
				}
				if err := tt.Click("锁定彩色预览"); err != nil {
					t.Fatal(err)
				}
				if before != a.canvas.Bounds() || !a.colorPreviewActive() {
					t.Fatal("canvas moved", before, a.canvas.Bounds())
				}
				if err := tt.Click("返回路径"); err != nil {
					t.Fatal(err)
				}
				tt.Scroll(ui.Point{X: 60, Y: 400}, 0, 3000)
				if last, ok := tt.AccessByRole(ui.RoleSlider, "圆弧拟合误差 mm"); !ok || last.Bounds.Empty() {
					t.Fatal("settings end unreachable")
				}
				a.directActive.Set(true)
				a.editorError.Set("导入失败")
				tt.Frame()
				bounds("停止")
				bounds("展开错误")
				bounds("导入失败")
				a.directActive.Set(false)
				a.editorError.Set("")
				tt.Frame()
			}
		}
	}
}

func TestSupportedDropFormatsAndRotateCentering(t *testing.T) {
	for _, p := range []string{"a.svg", "a.png", "b.JPG", "c.jpeg", "d.gif", "e.webp", "f.bmp"} {
		if !isSupportedImagePath(p) {
			t.Errorf("%q should be supported", p)
		}
	}
	if isSupportedImagePath("doc.txt") {
		t.Error("txt should not be supported")
	}

	state := &appState{
		image:       ui.NewSignalFunc[image.Image](image.NewRGBA(image.Rect(0, 0, 200, 100)), func(a, b image.Image) bool { return a == b }),
		rotateSteps: ui.NewSignal(0),
		imageX:      ui.NewSignal(50.0),
		imageY:      ui.NewSignal(50.0),
		imageScale:  ui.NewSignal(100.0),
	}
	state.rotateBy(1)
	if state.rotateSteps.Peek() != 1 {
		t.Fatalf("rotateSteps = %d, want 1", state.rotateSteps.Peek())
	}
	dw, dh := state.rotatedImageSize()
	if dw != 100 || dh != 200 {
		t.Fatalf("rotated size = %dx%d, want 100x200", dw, dh)
	}
	// Center before rotation: (50 + 100/2, 50 + 50/2) = (100, 75)
	// After 90 deg rotation (ratios 0.5 x 1.0, scale 100 -> 50 x 100): X=75, Y=25
	if math.Abs(state.imageX.Peek()-75) > 1e-6 || math.Abs(state.imageY.Peek()-25) > 1e-6 {
		t.Fatalf("rotated placement = (%v, %v), want (75, 25)", state.imageX.Peek(), state.imageY.Peek())
	}
}

func TestDirectTLSUsesEncryptionWithoutCertificateVerification(t *testing.T) {
	cfg := unverifiedTLS()
	if cfg.MinVersion != tls.VersionTLS12 || !cfg.InsecureSkipVerify || cfg.VerifyConnection != nil {
		t.Fatalf("direct TLS configuration = %+v", cfg)
	}
}
