package main

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func sheetWorkspace(t *testing.T, saved *savedCalibration) *colorDevice {
	t.Helper()
	calibrationStorePaths(t)
	if saved != nil {
		if err := saveCalibration(*saved); err != nil {
			t.Fatal(err)
		}
	}
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.printer = newPrinterClient(nil)
		a.printer.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
		a.printer.connected = func() bool { return true }
		editorWorkspace(a)
		watchPreviewCalculation(a)
		watchPreviewRepaint(a)
	}, 1120, 720)
	t.Cleanup(tt.Close)
	t.Cleanup(a.closeLife)
	a.applyPrinterSnapshot(a.printer.snapshot)
	tt.Frame()
	return captureDevice(a, tt)
}

func (d *colorDevice) settleSheet(t *testing.T) {
	t.Helper()
	waitPreviewFrame(t, d.tt, func() bool { return !d.previewBusy.Peek() })
	if reason := d.previewError.Peek() + d.editorError.Peek() + d.errorText.Peek(); reason != "" {
		t.Fatal(reason)
	}
}

func (d *colorDevice) clickSheet(t *testing.T, label string) {
	t.Helper()
	if err := d.tt.Click(label); err != nil {
		t.Fatal(label, err)
	}
	d.drain(t)
}

// Use a nearby reported position to keep travel short, then exercise the
// actual positioning + square packets. No live hardware or transport.
func (d *colorDevice) square(t *testing.T, p point, z float64, surface levelMap) {
	t.Helper()
	d.tt.Frame()
	if d.probePoint() != p || d.contactReady() != "" || d.canConfirmProbe() {
		t.Fatalf("before positioning: %v want %v, %s", d.probePoint(), p, d.contactReady())
	}
	d.machineX.Set(p.x + 1)
	d.machineY.Set(p.y)
	d.machineZ.Set(2.1)
	d.packets.Reset()
	d.moveContact(false)
	d.drain(t)
	if d.contactProblem() != "" || !strings.Contains(d.packets.String(), fmt.Sprintf("G0 X%.3f Y%.3f F3000", p.x, p.y)) {
		t.Fatalf("position %v: %s / %s / %s", p, d.packets.String(), d.errorText.Peek(), d.contactProblem())
	}
	d.machineZ.Set(z + 1.025)
	d.packets.Reset()
	d.jog("Z", -1)
	d.drain(t)
	if strings.Join(strings.Fields(d.packets.String()), " ") != fmt.Sprintf("G90 G1 Z%.3f F120 M400", z+.025) {
		t.Fatal("1 mm approach during pen setup", d.packets.String(), d.errorText.Peek())
	}
	d.packets.Reset()
	d.moveContact(true)
	d.drain(t)
	up := liftAbove(z-surface.correction(p)+surface.peakCorrection(), d.liftOffset.Peek())
	checkProbePacket(t, d.packets.String(), surface, p, z, up)
	if math.Abs(d.contactZ.Peek()-z) > 1e-9 || d.penHeightsConfirmed.Peek() || d.machineZ.Peek() != up || !d.resumeDisabled() {
		t.Fatalf("square result before operator confirmation: %.3f, %s", d.contactZ.Peek(), d.status.Peek())
	}
}

func TestDailyTrialImmediatelyAfterPositioning(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.tt.Resize(1420, 1300)
	d.confirmHome()
	d.surfaceReady.Set(true)
	d.finishImport(0, "blocks.png", colorArtwork(), nil)
	d.imageX.Set(38)
	d.imageY.Set(98)
	d.imageScale.Set(180)
	d.settleSheet(t)
	d.clickSheet(t, "换纸调高")
	d.settleSheet(t)
	p := d.probePoint()
	d.machineX.Set(p.x + 1)
	d.machineY.Set(p.y)
	d.drawFeed.Set(4800)
	d.tt.Frame()
	d.clickSheet(t, "抬笔并定位到试画起点")
	const trial = "下降一级并试画正方形"
	if b, ok := d.tt.AccessByRole(ui.RoleButton, trial); !ok || b.Disabled {
		t.Fatal("artwork trial requires a jog", d.contactProblem())
	}
	d.packets.Reset()
	d.clickSheet(t, trial)
	checkProbePacket(t, d.packets.String(), levelMap{}, p, 89.975, 90.475)
	if d.contactZ.Peek() != 89.975 || !d.canConfirmProbe() {
		t.Fatal("trial was not available for confirmation", d.errorText.Peek())
	}
}

func TestDailyReplacementPreservesNewEdits(t *testing.T) {
	d, tt := deviceTestState(t)
	d.confirmHome()
	d.addRectangle()
	tt.Frame()
	d.printedLayout = d.currentLayout()
	d.rectWidth.Set(37)
	d.finishSheet()
	if d.nextSheetReady() {
		t.Fatal("drawing completed against a different layout")
	}
	d.printedLayout = d.currentLayout()
	d.finishSheet()
	if !d.nextSheetReady() {
		t.Fatal("unchanged sheet not ready")
	}
	path := filepath.Join(t.TempDir(), "next.svg")
	if err := os.WriteFile(path, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="40" height="40"><path d="M0 0 L40 40"/></svg>`), 0600); err != nil {
		t.Fatal(err)
	}
	d.loadImageFiles([]string{path, path}, true)
	d.addRectangle()
	waitPreviewFrame(t, tt, func() bool {
		return strings.Contains(d.editorStatus.Peek(), "取消替换") || d.imageName.Peek() == "next.svg"
	})
	if d.nextSheetReady() || len(d.layers) != 2 || !isRectangle(d.image.Peek()) || d.layers[0].w != 37 {
		t.Fatal("pending replacement overwrote newer edits or appended a partial batch", d.imageName.Peek())
	}
}

func TestDailySinglePenNextSheet(t *testing.T) {
	m, base := contactTestMap(), 1.25
	d := sheetWorkspace(t, &savedCalibration{Level: m, CenterContactZ: &base, DepthKind: gel, Depths: depthSelection{Count: 1, Ticks: [4]int{10}}})
	if d.homed.Peek() || d.penHeightsConfirmed.Peek() || !d.tt.HasText("取下画笔") {
		t.Fatal("restart lost the pen-removal step or restored a physical confirmation")
	}
	d.homePrinter()
	if d.busy.Peek() || d.packets.Len() != 0 {
		t.Fatal("homed before bed check")
	}
	d.clearBed.Set(true)
	d.homePrinter()
	d.drain(t)
	if !strings.Contains(d.packets.String(), "G28\nG90\nG0 Z90 F1200\nM400\nG0 X128 Y128 F3000\nM400") || !d.awaitingHome.Peek() || d.homed.Peek() {
		t.Fatal("missing center return or physical confirmation", d.packets.String())
	}
	d.confirmHome()
	d.surfaceReady.Set(true)
	d.drawFeed.Set(4800)
	d.liftOffset.Set(.65)
	original := newSVGPreviewImage(svgArtwork{Width: 100, Height: 40, Paths: [][]point{{{0, 0}, {100, 40}, {0, 40}}}})
	d.finishImport(0, "first.svg", original, nil)
	d.imageScale.Set(120)
	d.imageX.Set(55)
	d.imageY.Set(60)
	d.settleSheet(t)
	d.clickSheet(t, "换纸调高")
	d.settleSheet(t)
	if !d.adjustingContact() || d.rowCount() != 1 || d.rowProblem(d.rowOrigin()) != "" {
		t.Fatal("no exterior square", d.status.Peek())
	}
	inside := point{100, 70}
	d.packets.Reset()
	d.positionRow(inside)
	d.tt.Frame()
	if d.outsideArtwork(inside) || d.packets.Len() != 0 || d.busy.Peek() {
		t.Fatal("selecting an interior square moved the machine or lost the image")
	}
	d.square(t, inside, 1.35, m)
	d.clickSheet(t, "确认接触与笔高，返回绘制")
	d.settleSheet(t)
	want := 1.35 - m.correction(inside)
	up := liftAbove(want+m.peakCorrection(), .65)
	if d.scanning.Peek() || math.Abs(d.penDownZ.Peek()-(want-.05)) > 1e-9 || d.penUpZ.Peek() != up || d.drawingUnavailableReason() != "" {
		t.Fatalf("first sheet blocked: %s / %s / %.3f", d.drawingUnavailableReason(), d.status.Peek(), d.penDownZ.Peek())
	}
	d.clickSheet(t, "上传 SD 卡并绘制")
	d.settleSheet(t)
	d.drain(t)
	d.finishSD()
	if len(d.uploads) != 1 || !strings.Contains(d.uploads[0], fmt.Sprintf("G0 Z%.3f F1200", up)) || !d.nextSheetReady() || !d.tt.HasText("导入下一张") || d.machineZ.Peek() != plotHomeZ {
		t.Fatalf("no paper-change step: %s / %s", d.status.Peek(), d.errorText.Peek())
	}
	// Only a successful replacement may consume the finished sheet.
	dir := t.TempDir()
	d.loadImageFiles([]string{filepath.Join(dir, "absent.svg")}, true)
	waitPreviewFrame(t, d.tt, func() bool { return d.editorError.Peek() != "" })
	if d.image.Peek() != original || !d.nextSheetReady() {
		t.Fatal("failed import consumed the sheet")
	}
	path := filepath.Join(dir, "next.svg")
	if err := os.WriteFile(path, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 80 40"><path d="M5 20 L75 20"/></svg>`), 0600); err != nil {
		t.Fatal(err)
	}
	d.loadImageFiles([]string{path}, d.nextSheetReady())
	waitPreviewFrame(t, d.tt, func() bool { return d.imageName.Peek() == "next.svg" })
	d.imageScale.Set(100)
	d.pressureWidth[0].Set(.48)
	d.drawFeed.Set(2700)
	d.settleSheet(t)
	if len(d.layers) != 1 || d.nextSheetReady() || !d.penHeightsConfirmed.Peek() || d.centerContactZ.Peek() != want || d.drawingUnavailableReason() != "" {
		t.Fatalf("same-pen height lost after next import: %s", d.drawingUnavailableReason())
	}
	d.packets.Reset()
	d.startDirect()
	d.settleSheet(t)
	d.drain(t)
	if !d.awaitingHome.Peek() || !strings.Contains(d.packets.String(), "F2700") || strings.Contains(d.packets.String(), "G28") {
		t.Fatal("second image not drawn directly", d.status.Peek(), d.errorText.Peek())
	}
	d.confirmHome()
	if !d.nextSheetReady() || !d.penHeightsConfirmed.Peek() {
		t.Fatal("direct home verification forced another calibration")
	}
	d.switchPen(brush)
	d.tt.Frame()
	if d.penHeightsConfirmed.Peek() || d.drawingUnavailableReason() == "" {
		t.Fatal("pen swap reused confirmation")
	}
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		if a.homed.Peek() || a.sheetDone.Peek() || a.penHeightsConfirmed.Peek() || a.level.Peek() != m || a.centerContactZ.Peek() != want {
			t.Fatal("restart confused the saved map with physical readiness")
		}
	})
}

func configureFourPens(t *testing.T, a *appState, first, rest depthSelection) {
	t.Helper()
	for i, c := range []penColor{{"黑", "#000000"}, {"红", "#FF0000"}, {"蓝", "#0000FF"}, {"绿", "#008000"}} {
		action, d := "保存修改", rest
		if i == 0 {
			d = first
		}
		if i == 3 {
			action = "新增"
		} else {
			a.inkTarget.Set(c.Hex)
		}
		if err := a.savePen(action, c, penProfile{Depths: d}); err != nil {
			t.Fatal(err)
		}
	}
	a.multiColor.Set(true)
}

func TestFourPenSheet(t *testing.T) {
	d := newColorDevice(t)
	m, base := contactTestMap(), 1.25
	gelDepth := depthSelection{Count: 1, Ticks: [4]int{6}}
	brushDepth := depthSelection{Count: 3, Ticks: [4]int{20, 10, 0}}
	configureFourPens(t, d.appState, gelDepth, brushDepth)
	d.storedCalibration = savedCalibration{Level: m, CenterContactZ: &base, DepthKind: gel, Depths: gelDepth, OtherDepths: brushDepth}
	d.appliedDepths.Set(gelDepth)
	d.centerContactZ.Set(base)
	d.level.Set(m)
	d.penDownZ.Set(base - .03)
	d.drawFeed.Set(4800)
	d.tt.Frame()
	d.liftOffset.Set(.6)
	cfg := d.plotConfig()
	if cfg.Pressure.Count != 3 {
		t.Fatal("mixed artwork ignored brush pressures")
	}
	v := plotPreview{Config: cfg, PenIndices: []int{0, 1, 2, 3}}
	for i, level := range []int{2, 0, 1, 2} {
		x := float64(100 + i*15)
		v.Paths = append(v.Paths, []point{{x, 120}, {x + 1, 120}})
		v.PathZ = append(v.PathZ, cfg.pressureZ(level))
	}
	d.preview.Set(v)
	d.reviewContact()
	d.probeGap.Set(3)
	d.positionRow(point{61, 45})
	d.tt.Frame()
	if d.rowCount() != 4 || d.probeSlot.Peek() != -1 || d.contactReady() == "" {
		t.Fatal("missing explicit first-pen selection")
	}
	d.probeSlot.Set(0)
	for i, depth := range []float64{.03, .10, .05, 0} {
		if i > 0 {
			if !d.waitingForPen.Peek() || d.homed.Peek() {
				t.Fatal("missing physical swap barrier")
			}
			d.penChangeConfirmed.Set(true)
			d.beginPenProbe()
			d.tt.Frame()
			d.continuePenChange()
			d.jog("X", 10)
			if d.busy.Peek() || d.starts != i || !d.resumeDisabled() {
				t.Fatal("bypassed the new pen's square")
			}
		}
		pos := point{61 + float64(i*8), 45}
		// Compare against the exact 3-decimal contact command, including
		// halfway cases after adding the surface correction.
		z := float64(1300+i*50) / 1000
		d.square(t, pos, z, m)
		d.confirmProbe()
		d.tt.Frame()
		if d.starts != i || d.busy.Peek() || d.measured.Peek() == nil || d.centerContactZ.Peek() != base {
			t.Fatal("confirmation sent motion or replaced the common datum")
		}
		if i == 0 {
			d.uploadAndStart()
		} else {
			d.continuePenChange()
		}
		d.drain(t)
		if d.starts != i+1 || len(d.uploads) != i+1 {
			t.Fatalf("pen %d: %s / %s", i, d.status.Peek(), d.errorText.Peek())
		}
		code := d.uploads[i]
		x := float64(100 + i*15)
		want := z - m.correction(pos) - depth + m.correction(point{x, 120})
		if !strings.Contains(code, fmt.Sprintf("G0 X%.3f Y120.000 F3000\nG1 Z%.3f F1200", x, want)) || strings.Count(code, "G1 X") != 1 || !strings.HasSuffix(code, "G0 X128.000 Y128.000 F3000\nG0 Z90.000 F1200\nM400\n") {
			t.Fatalf("pen %d: wrong region, pressure, or return:\n%s", i, code)
		}
		d.finishSD()
	}
	if d.colorRun != nil || d.waitingForPen.Peek() || !d.homed.Peek() || !d.nextSheetReady() || d.penHeightsConfirmed.Peek() || d.measured.Peek() != nil {
		t.Fatal("last pass did not leave a safe sheet-change state")
	}
}

// Begin with a brush instead of the default gel. Used-pen order determines
// box numbers. Print order must not move those boxes or lose unused colors.
func TestChooseMountedBrushFirst(t *testing.T) {
	base := 1.4
	m := contactTestMap()
	d := sheetWorkspace(t, &savedCalibration{Level: m, CenterContactZ: &base, DepthKind: gel, Depths: depthSelection{Count: 1, Ticks: [4]int{8}}, OtherDepths: depthSelection{Count: 2, Ticks: [4]int{35, 8}}})
	d.confirmHome()
	d.surfaceReady.Set(true)
	img := colorArtwork().(*image.RGBA)
	draw.Draw(img, image.Rect(66, 6, 114, 54), image.NewUniform(color.RGBA{B: 255, A: 255}), image.Point{}, draw.Src)
	d.finishImport(0, "blocks.png", img, nil)
	d.imageX.Set(38)
	d.imageY.Set(98)
	d.imageScale.Set(180)
	d.settleSheet(t)
	d.clickSheet(t, "轮廓与排线分笔")
	d.tt.Advance(250 * time.Millisecond)
	configureFourPens(t, d.appState, d.appliedDepths.Peek(), d.storedCalibration.OtherDepths)
	d.settleSheet(t)
	setHatchRules(t, d.appState,
		hatchRule{hslRange{350, 10, 50, 100, 0, 100}, "#FF0000", 1},
		hatchRule{hslRange{230, 250, 50, 100, 0, 100}, "#0000FF", 3},
		hatchRule{hslRange{110, 130, 50, 100, 0, 100}, "#008000", 2})
	d.settleSheet(t)
	d.inkTool.Set("查看分配")
	d.showContours.Set(false)
	d.showHatches.Set(false)
	d.showLengths.Set(true)
	d.showSurface.Set(true)
	d.showDevice.Set(false)
	d.tt.Frame()
	d.clickSheet(t, "换纸调高")
	d.settleSheet(t)
	d.tt.Advance(300 * time.Millisecond)
	if d.rowCount() != 4 || !d.showDevice.Peek() || d.inkTool.Peek() != inkTools[0] || d.contactReady() == "" || d.lengths.Get() != nil || d.surface.Get().bitmap != nil {
		t.Fatal("missing physical pen selection or diagnostics obscure the row")
	}
	d.clickSheet(t, "放大方框")
	d.clickSheet(t, "装入 黑 #000000")
	origin := d.rowOrigin()
	d.tt.Frame()
	bed := d.previewBed(d.canvas.Bounds(), 256)
	third := previewPoint(point{origin.x + 18 + 2.5, origin.y + 2.5}, bed.x, bed.y, bed.scale, bed.size)
	d.tt.ClickAt(ui.Point{X: third[0], Y: third[1]})
	d.tt.Frame()
	if !d.tt.Checked("装入 蓝 #0000FF") || d.rowOrigin() != origin {
		t.Fatalf("clicking a box moved the row or selected the wrong pen: %v", d.rowOrigin())
	}
	if d.probePoint() != (point{origin.x + 18, origin.y}) || d.rowProblem(origin) != "" || origin.y <= m.sample(24).y || origin.y+probeSideMM >= 98 || d.packets.Len() != 0 {
		t.Fatalf("expected row inside the sampled area and no positioning yet: %v / %v", origin, d.probePoint())
	}
	d.resetPreviewZoom()
	d.tt.Frame()
	bed = d.previewBed(d.canvas.Bounds(), 256)
	at := func(q point) ui.Point {
		xy := previewPoint(q, bed.x, bed.y, bed.scale, bed.size)
		return ui.Point{X: xy[0], Y: xy[1]}
	}
	// Drag from a different pen's box, keeping the mounted one selected.
	d.tt.Drag(at(point{origin.x + 11, origin.y + 2}), at(point{111, 122}))
	if d.rowOrigin() != (point{100, 120}) || d.probePoint() != (point{118, 120}) || d.packets.Len() != 0 {
		t.Fatal("dragging a row switched pen, lost grab offset or sent motion", d.rowOrigin(), d.probePoint())
	}
	d.tt.Drag(at(point{129, 122}), at(point{280, 122}))
	if d.rowOrigin() != (point{219, 120}) || d.rowProblem(d.rowOrigin()) != "" {
		t.Fatal("drag did not constrain the whole row", d.rowOrigin())
	}
	d.positionRow(point{230, 150})
	d.tt.Frame()
	d.moveContact(false)
	if d.contactReady() == "" || d.busy.Peek() {
		t.Fatal("overhanging row sent to machine")
	}
	origin = point{100, 120}
	d.positionRow(origin)
	d.tt.Frame()
	if d.outsideArtwork(origin) || d.contactReady() != "" || d.packets.Len() != 0 {
		t.Fatal("interior row unavailable", d.contactReady())
	}
	d.acceptSquare(t)
	d.settleSheet(t)
	if d.scanning.Peek() || !strings.HasPrefix(d.drawingOrder(), "首支笔：蓝") || !d.showLengths.Peek() || !d.showSurface.Peek() || d.showContours.Peek() || d.showHatches.Peek() {
		t.Fatal("first pen or editor settings changed", d.drawingOrder())
	}
	d.tt.Advance(300 * time.Millisecond)
	button, ok := d.tt.AccessByRole(ui.RoleButton, "上传 SD 卡并绘制当前笔")
	panel := d.deviceScroll.Bounds()
	if !ok || button.Disabled || button.Bounds.Empty() || button.Bounds.Y < panel.Y || button.Bounds.Y+button.Bounds.H > panel.Y+panel.H {
		t.Fatalf("first batch action clipped: %v in %v", button.Bounds, panel)
	}
	d.clickSheet(t, "上传 SD 卡并绘制当前笔")
	if d.starts != 1 || d.colorRun == nil || d.colorRun.pen(0).color.Hex != "#0000FF" || !strings.Contains(d.uploads[0], "M400") {
		t.Fatalf("wrong mounted pen or missing batch: %s %s", d.status.Peek(), d.errorText.Peek())
	}
	d.finishSD()
	for i, slot := range []int{0, 1, 3} {
		d.tt.Frame()
		d.clickSheet(t, "已停稳、已换指定画笔，画纸未移动")
		d.clickSheet(t, fmt.Sprintf("选用当前笔，标定第 %d 框", slot+1))
		bed = d.previewBed(d.canvas.Bounds(), 256)
		d.tt.Drag(at(point{102, 122}), at(point{112, 112}))
		if d.probePoint() != (point{origin.x + float64(slot*9), origin.y}) || !d.resumeDisabled() || d.starts != i+1 {
			t.Fatal("swap lost the original box or bypassed the probe", d.probePoint(), d.starts)
		}
		d.acceptSquare(t)
		if i == 0 {
			if d.tt.HasText("下降一级并试画正方形") {
				t.Fatal("confirmed pen still exposes motion controls")
			}
			d.clickSheet(t, "重新试画本笔")
			if !d.resumeDisabled() || d.probePoint() != origin || d.starts != 1 || d.contactZ.Peek() >= 0 {
				t.Fatal("retry kept an unverified height or changed the run")
			}
			d.acceptSquare(t)
		}
		d.clickSheet(t, "绘制当前笔")
		if d.starts != i+2 {
			t.Fatal("wrong number of batches", d.starts, d.errorText.Peek())
		}
		d.finishSD()
	}
	d.settleSheet(t)
	if d.waitingForPen.Peek() || d.measured.Peek() != nil || d.penHeightsConfirmed.Peek() || !d.nextSheetReady() {
		t.Fatal("last pen was carried over as the new sheet's first pen")
	}
}

func TestScrapPaperDrawingAndSampleSelection(t *testing.T) {
	m, base := contactTestMap(), 1.3
	d := sheetWorkspace(t, &savedCalibration{Level: m, CenterContactZ: &base, DepthKind: gel, Depths: depthSelection{Count: 1}})
	d.confirmHome()
	d.showDevice.Set(false)
	d.tt.Frame()
	formalOrigin := d.rowOrigin()
	d.clickSheet(t, "画笔管理")
	d.clickSheet(t, "试画与扫描")
	if b, ok := d.tt.AccessByRole(ui.RoleButton, "抬笔并定位到试画起点"); !ok || !b.Disabled {
		t.Fatal("positioning allowed before installing pen")
	}
	d.clickSheet(t, "画纸已固定且画笔已安装")
	d.drawFeed.Set(4800)
	d.labStep.Set(.035)
	d.labSpacing.Set(2.25)
	d.labLines.Set(7)
	d.positionRow(point{170, 100})
	d.tt.Frame()
	if d.drawingUnavailableReason() == "" {
		t.Fatal("unmeasured strip could be sent")
	}
	d.machineX.Set(171)
	d.machineY.Set(100)
	d.machineZ.Set(4)
	d.clickSheet(t, "抬笔并定位到试画起点")
	if !strings.Contains(d.packets.String(), "G0 X170.000 Y100.000 F3000") {
		t.Fatal("missing positioning packet", d.packets.String())
	}
	// Simulate the end of the long approach, then jog and draw via the menu.
	d.machineZ.Set(1.625)
	d.clickSheet(t, "查看 Z 点动")
	d.clickSheet(t, "Z− 靠近纸面")
	if d.machineZ.Peek() != 1.525 || !strings.Contains(d.packets.String(), "G1 Z1.525 F120") {
		t.Fatal("wrong Z jog", d.packets.String())
	}
	d.packets.Reset()
	d.clickSheet(t, "下降一级并试画正方形")
	checkProbePacket(t, d.packets.String(), levelMap{}, point{170, 100}, 1.5, 2)
	d.clickSheet(t, "确认试画接触 Z")
	d.settleSheet(t)
	if d.labContact.Peek() != 1.5 || d.drawingUnavailableReason() == "" {
		t.Fatal("wrong scrap contact or skipped height check")
	}
	d.clickSheet(t, "落笔和抬笔高度已确认")
	d.clickSheet(t, "上传 SD 卡并画样线")
	if d.starts != 1 || !strings.Contains(d.uploads[0], "G0 Z2.000 F1200") || strings.Count(d.uploads[0], "G1 X") != 7 {
		t.Fatalf("missing lab task: %s / %s", d.drawingUnavailableReason(), d.errorText.Peek())
	}
	for i, line := range d.preview.Peek().Paths {
		if !strings.Contains(d.uploads[0], fmt.Sprintf("G0 X177.000 Y%.3f F3000\nG1 Z%.3f F1200", 109.25-2.25*float64(i), 1.5-.035*float64(i))) {
			t.Fatalf("incorrect paper line %d: %v\n%s", i, line, d.uploads[0])
		}
	}
	d.finishSD()
	d.tt.Advance(300 * time.Millisecond)
	if d.sheetDone.Peek() || !d.labPrinted.Peek() || d.drawingUnavailableReason() == "" || d.tt.HasText("上传 SD 卡并画样线") {
		t.Fatal("sample task consumed the artwork or exposed a duplicate print")
	}
	if d.showDevice.Peek() || d.tt.HasText("连接 Bambu Lab A1") {
		t.Fatal("pen calibration reopened printer controls")
	}
	for i := range 7 {
		if !d.tt.HasText(fmt.Sprintf("第 %d 条", i+1)) || !d.tt.HasText(fmt.Sprintf("%.3f", float64(i)*.035)) {
			t.Fatalf("missing line %d or its offset", i+1)
		}
	}
	for _, label := range []string{"下压步长 mm", "样线间距 mm", "样线条数"} {
		if field, ok := d.tt.AccessByRole(ui.RoleTextField, label); !ok || !field.Disabled {
			t.Fatalf("printed paper no longer matches editable %s", label)
		}
	}
	// Resizing, toggling panels or switching display scale must not pan a
	// focused strip out of view or change which paper line receives a click.
	d.tt.Resize(1420, 900)
	d.tt.SetScale(1.25)
	d.tt.Frame()
	bed := d.previewBed(d.canvas.Bounds(), 256)
	for _, i := range []int{1, 5} {
		p := d.preview.Peek().Paths[i][0]
		xy := previewPoint(point{p.x + 8, p.y}, bed.x, bed.y, bed.scale, bed.size)
		bounds := d.canvas.Bounds()
		if xy[0] < bounds.X || xy[1] < bounds.Y || xy[0] >= bounds.X+bounds.W || xy[1] >= bounds.Y+bounds.H {
			t.Fatalf("sample %d offscreen after resize at %v in %v", i, xy, bounds)
		}
		d.tt.ClickAt(ui.Point{X: xy[0], Y: xy[1]})
		d.tt.Frame()
	}
	if d.samples.values[0].Peek() != "2" || d.samples.values[1].Peek() != "6" {
		t.Fatal("grades are not lightest first")
	}
	d.samples.widths[0].Set(".35")
	d.samples.widths[1].Set(".81")
	d.applyLabPressure()
	d.tt.Frame()
	if d.centerContactZ.Peek() != base || d.level.Peek() != m || d.appliedDepths.Peek() != (depthSelection{Count: 2, Ticks: [4]int{35, 7}}) || d.pressureSettings().Widths != [4]float64{.81, .35} {
		t.Fatalf("strip altered formal contact or ignored selected lines: %v %s", d.sampleDepths(), d.errorText.Peek())
	}
	if !d.tt.HasText("笔压已保存") {
		t.Fatal("no paper-change instruction after saving")
	}
	d.clickSheet(t, "返回画布")
	d.tt.Frame()
	if !d.homed.Peek() || d.surfaceReady.Peek() || d.labContact.Peek() >= 0 || d.penHeightsConfirmed.Peek() || d.labPrinted.Peek() || d.rowOrigin() != formalOrigin {
		t.Fatal("scrap measurement escaped its page")
	}
}

func TestScrapPaperFirstPositionOpensDevice(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.showDevice.Set(false)
	d.tt.Frame()
	d.clickSheet(t, "画笔管理")
	d.clickSheet(t, "试画与扫描")
	d.clickSheet(t, "核对位置")
	d.tt.Advance(300 * time.Millisecond)
	button, ok := d.tt.AccessByRole(ui.RoleButton, "确认已归零（不移动）")
	panel := d.deviceScroll.Bounds()
	if !ok || button.Disabled || button.Bounds.Empty() || button.Bounds.Y < panel.Y || button.Bounds.Y+button.Bounds.H > panel.Y+panel.H {
		t.Fatalf("initial position confirmation not in view: %v in %v", button.Bounds, panel)
	}
	if d.homed.Peek() || d.packets.Len() != 0 {
		t.Fatal("navigation confirmed position or moved the printer")
	}
}

func TestScrapPaperDirectReturnAndMinimumLift(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.confirmHome()
	d.showDevice.Set(false)
	d.tt.Frame()
	d.clickSheet(t, "画笔管理")
	d.clickSheet(t, "试画与扫描")
	d.clickSheet(t, "画纸已固定且画笔已安装")
	d.labLines.Set(2)
	d.labContact.Set(1.5)
	d.liftOffset.Set(.1)
	d.settleSheet(t)
	d.clickSheet(t, "去画样线")
	d.tt.Advance(300 * time.Millisecond)
	d.clickSheet(t, "落笔和抬笔高度已确认")
	d.clickSheet(t, "直接绘制（实验）")
	if !d.labPrinted.Peek() || !d.awaitingHome.Peek() || d.homed.Peek() || !strings.Contains(d.packets.String(), "G0 Z1.600 F1200") {
		t.Fatalf("wrong direct scan lift or completion: %s / %s", d.packets.String(), d.errorText.Peek())
	}
	d.clickSheet(t, "核对位置")
	d.tt.Advance(300 * time.Millisecond)
	d.printer.snapshot.StateAt = time.Now().Add(-time.Minute)
	pushes := d.pushes
	d.packets.Reset()
	d.clickSheet(t, "确认已回中（不移动）")
	if d.pushes == pushes || d.packets.Len() != 0 {
		t.Fatal("stale position confirmation must refresh status without moving")
	}
	if !d.homed.Peek() || d.showDevice.Peek() || !d.tt.HasText("0.025") {
		t.Fatal("direct return lost sample offsets or required printer panel")
	}
	d.clickSheet(t, "对照选档")
	d.tt.Advance(300 * time.Millisecond)
	d.clickSheet(t, "换一处重新试线")
	if d.labPrinted.Peek() || d.labContact.Peek() >= 0 || !d.tt.HasText("Z− 靠近纸面") || d.showDevice.Peek() {
		t.Fatal("retry did not restore pen-menu positioning")
	}
}

func TestSwitchPenAtContact(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.confirmHome()
	d.surfaceReady.Set(true)
	d.finishImport(0, "blocks.png", colorArtwork(), nil)
	d.imageX.Set(38)
	d.imageY.Set(98)
	d.imageScale.Set(180)
	d.settleSheet(t)
	d.clickSheet(t, "换纸调高")
	d.settleSheet(t)
	origin := d.rowOrigin()
	d.switchPen(brush)
	d.tt.Frame()
	if !d.adjustingContact() || d.rowOrigin() != origin || d.rowActive() || d.penKind.Peek() != brush || d.probePens.Peek()[0].kind != brush || d.packets.Len() != 0 {
		t.Fatal("switching at the probe lost the position, mode or tip")
	}
}

func TestContactDragSquare(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.finishImport(0, "square.png", image.NewGray(image.Rect(0, 0, 30, 30)), nil)
	d.settleSheet(t)
	art := d.activeLayer()
	d.reviewContact()
	d.settleSheet(t)
	at := func(x, y float64) ui.Point {
		b := d.previewBed(d.canvas.Bounds(), 256)
		q := previewPoint(point{x, y}, b.x, b.y, b.scale, b.size)
		return ui.Point{X: q[0], Y: q[1]}
	}
	d.tt.ClickAt(at(100, 100))
	d.contactZ.Set(1.2)
	d.tt.PressButton(at(104, 101), 0, 1)
	if d.rowOrigin() != (point{100, 100}) || d.contactZ.Peek() != 1.2 {
		t.Fatal("grabbing a corner moved the origin before dragging")
	}
	d.tt.MoveTo(at(144, 131))
	img := d.tt.Image()
	start := at(140, 130)
	if c := img.RGBAAt(int(start.X), int(start.Y)); c.R < 165 || c.G > 130 || c.B > 60 {
		t.Fatalf("orange marker did not follow the drag before release: %v", c)
	}
	if d.rowOrigin() != (point{140, 130}) || d.contactZ.Peek() >= 0 {
		t.Fatal("drag did not update the square live or kept the old contact", d.rowOrigin())
	}
	d.tt.ReleaseButton(at(144, 131), 0)
	d.tt.PressButton(at(142, 132), 0, 1)
	d.tt.MoveTo(at(162, 152))
	d.tt.CancelPress()
	if d.rowOrigin() != (point{140, 130}) {
		t.Fatal("cancelling drag did not restore start", d.rowOrigin())
	}
	d.tt.Drag(at(142, 132), at(280, -10))
	if d.rowOrigin() != (point{246, 5}) || d.rowProblem(d.rowOrigin()) != "" {
		t.Fatal("drag escaped drawing area", d.rowOrigin())
	}
	d.tt.ClickAt(at(250, 250))
	d.tt.Drag(at(247, 247), at(117, 117))
	if d.rowOrigin() != (point{115, 115}) {
		t.Fatal("dragged inward-facing box jumped at the edge", d.rowOrigin())
	}
	d.focusProbe()
	d.tt.Frame()
	d.tt.Drag(at(118, 117), at(120, 120))
	if d.rowOrigin() != (point{117, 118}) {
		t.Fatal("zoomed drag changed grip", d.rowOrigin())
	}
	d.sdActive.Set(true)
	d.tt.Drag(at(119, 120), at(123, 121))
	d.sdActive.Set(false)
	if d.rowOrigin() != (point{117, 118}) || d.activeLayer() != art {
		t.Fatal("locked drag moved square or edited artwork")
	}
	d.openPressureLab()
	d.settleSheet(t)
	d.tt.Drag(at(130, 129), at(100, 109))
	if d.rowOrigin() != (point{98, 108}) || d.probeX.Peek() != 117 || d.probeY.Peek() != 118 {
		t.Fatal("scrap square drag changed artwork probe or did not track pointer", d.rowOrigin())
	}
	d.labContact.Set(1.5)
	d.tt.Frame()
	d.tt.Drag(at(100, 109), at(110, 115))
	if d.rowOrigin() != (point{98, 108}) || d.labContact.Peek() != 1.5 || d.packets.Len() != 0 {
		t.Fatal("confirmed sample position changed or selection sent motion")
	}
}

func TestReserveOutsideSquareForFullBleed(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.finishImport(0, "square.png", image.NewGray(image.Rect(0, 0, 30, 30)), nil)
	d.settleSheet(t)
	d.reviewContact()
	d.settleSheet(t)
	if d.rowProblem(d.rowOrigin()) != "" || d.imageScale.Peek() != 246 || !d.tt.HasText("缩放画面留底边") {
		t.Fatal("full page should allow an interior trial without resizing")
	}
	d.reserveProbeStrip()
	d.settleSheet(t)
	if d.imageScale.Peek() != 239 || d.imageY.Peek() != 12 || d.packets.Len() != 0 {
		t.Fatalf("unexpected reserved area: %+v", d.activeLayer())
	}
	d.reviewContact()
	d.settleSheet(t)
	if d.rowProblem(d.rowOrigin()) != "" {
		t.Fatal("reserved area unusable", d.rowOrigin())
	}
	d.positionRow(point{100, 100})
	d.backToDrawing()
	d.settleSheet(t)
	d.reviewContact()
	d.settleSheet(t)
	if d.rowOrigin() != (point{100, 100}) || d.packets.Len() != 0 {
		t.Fatal("re-entering moved interior trial", d.rowOrigin())
	}
}
