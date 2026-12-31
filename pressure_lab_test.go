package main

import (
	"math"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPressureLabPreviewAtEdges(t *testing.T) {
	calibrationStorePaths(t)
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		a.editorTab.Set(1)
		a.calibrationMode.Set(pressureLab)
		a.labStep.Set(.075)
		a.labLines.Set(10)
		a.labSpacing.Set(3.5)
		a.level.Set(contactTestMap()) // No center contact: ordinary output remains blocked.
		tt.Frame()
		a.liftOffset.Set(.1)
		formalLift := a.penUpZ.Peek()
		cfg := a.plotConfig()
		bounds, _ := plotBounds(cfg)
		for _, p := range []point{{5, 5}, {5, 251}, {251, 5}, {251, 251}, {128, 128}} {
			a.positionRow(p)
			a.labContact.Set(-1)
			tt.Frame()
			layout, err := a.labPreview(cfg)
			if err != nil || len(layout.Paths) != 10 || a.pressureProblem() == "" {
				t.Fatalf("missing unconfirmed layout or safety gate at %v: %v", p, err)
			}
			if _, err := newPlotJob(layout, true); err == nil {
				t.Fatal("unprobed layout could reach machine")
			}
			a.labContact.Set(2)
			if msg := a.pressureProblem(); msg != "" {
				t.Fatal(msg)
			}
			preview, err := a.labPreview(cfg)
			if err != nil {
				t.Fatal(err)
			}
			job, err := newPlotJob(preview, true)
			if err != nil {
				t.Fatal(err)
			}
			a.levelJob(&job)
			if job.Level != nil || job.Config.PenUpZ != 2.1 || a.penUpZ.Peek() != formalLift || len(job.PathZ) != 10 {
				t.Fatal("scrap test inherited leveling or altered drawing lift")
			}
			box, _ := probeRectangle(p, bounds)
			for i, path := range job.Paths {
				if !pointInRect(bounds, path[0]) || !pointInRect(bounds, path[1]) || path[0].y != path[1].y ||
					path[1].x >= min(p.x, box[2].x) && path[0].x <= max(p.x, box[2].x) {
					t.Fatalf("sample at %v overlaps probe or leaves bed: %v", p, path)
				}
				if path[0] != layout.Paths[i][0] || path[1] != layout.Paths[i][1] || job.Paths[0][0].y-path[0].y != 3.5*float64(i) ||
					math.Abs(job.PathZ[i]-(2-.075*float64(i))) > 1e-10 || (path[1].x-path[0].x > 16) != ((i+1)%5 == 0) {
					t.Fatalf("line %d disagrees with layout: %v, Z %.3f", i+1, path, job.PathZ[i])
				}
			}
		}
		a.labContact.Set(.65)
		if _, err := a.labPreview(cfg); err == nil || a.labProblem() == "" {
			t.Fatal("strip would bottom out")
		}
		a.labContact.Set(2)
		cfg.PaperWidth, cfg.PaperHeight = 26, 50
		a.positionRow(point{5, 5})
		if _, err := a.labPreview(cfg); err == nil {
			t.Fatal("did not reject a sample strip wider than the sheet")
		}
		cfg = a.plotConfig()
		cfg.PaperHeight = 40
		if _, err := a.labPreview(cfg); err == nil {
			t.Fatal("did not reject a sample strip taller than the sheet")
		}
	})
}

func TestPressureLabResetDoesNotConfirmArtworkSheet(t *testing.T) {
	a, tt, click := contactTester(t, nil, func(string) error { return nil })
	click("画笔管理")
	click("试画与扫描")
	click("确认已归零（不移动）")
	click("画纸已固定且画笔已安装")
	a.machineZ.Set(1.525)
	tt.Frame()
	click("下降一级并试画正方形")
	click("确认试画接触 Z")
	click("重新测量接触 Z")
	click("返回笔库")
	if !a.homed.Peek() || a.surfaceReady.Peek() || a.labContact.Peek() >= 0 {
		t.Fatal("scrap-paper readiness leaked into drawing after reset")
	}
}

func TestPressureLabWithoutSurface(t *testing.T) {
	calibrationStorePaths(t)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		pressureLabControls(a)
	}, 420, 1050)
	defer tt.Close()
	defer a.closeLife()
	tt.Frame()
	a.editorTab.Set(1)
	a.calibrationMode.Set(pressureLab)
	a.labStep.Set(.1)
	tt.Frame()
	a.labContact.Set(4.5)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("第 2 条样线")
	a.samples.widths[0].Set(".3")
	click("第 7 条样线")
	a.samples.widths[1].Set("1.2")
	click("添加挡位")
	click("第 5 条样线")
	if a.samples.values[1].Peek() != "5" || a.samples.widths[2].Peek() != "1.2" {
		t.Fatal("clicking with a blank row should insert by pressure and keep measured widths")
	}
	a.samples.widths[1].Set(".7")
	click("第 1 条样线")
	if b, ok := tt.AccessNamed("第 6 条样线"); !ok || !b.Disabled {
		t.Fatal("fifth brush level was available")
	}
	click("第 1 条样线")
	click("保存并应用笔压")
	d := depthSelection{Count: 3, Ticks: [4]int{120, 80, 20}}
	w := [4]float64{1.2, .7, .3}
	if a.levelActive() || a.centerContactZ.Peek() >= 0 || a.labContact.Peek() != 4.5 || a.contactDepths() != d ||
		a.pressureSettings().Widths != w || !tt.Checked("第 7 条样线") || a.labDraftChanged() {
		t.Fatalf("wrong pressure result: %+v; %v", a.settingsSnapshot(), tt.Texts())
	}
	if err := saveAppSettings(a.settingsSnapshot()); err != nil {
		t.Fatal(err)
	}
	withStoredCalibration(t, func(b *appState, tester *ui.Tester) {
		if b.centerContactZ.Peek() >= 0 || b.labContact.Peek() >= 0 || b.pressureProblem() == "" || b.contactDepths() != d || b.plotConfig().Pressure.Widths != w || b.labStep.Peek() != .1 {
			t.Fatalf("scrap height leaked or saved pen lost: %+v", b.settingsSnapshot())
		}
		b.applyContactBase(1.5)
		tester.Frame()
		cfg := b.plotConfig()
		if b.levelActive() || b.pressureProblem() != "" || cfg.Pressure.Widths != w || cfg.Pressure.Count != 3 ||
			math.Abs(cfg.PenDownZ-.9) > 1e-10 || math.Abs(cfg.pressureZ(1)-1.1) > 1e-10 || math.Abs(cfg.pressureZ(2)-1.4) > 1e-10 {
			t.Fatalf("drawing Z did not follow the new paper: %+v %s", cfg, b.pressureProblem())
		}
	})
}

func TestVerifyIndependentPressureOnFlatPaper(t *testing.T) {
	base := 1.65
	d := sheetWorkspace(t, &savedCalibration{CenterContactZ: &base, DepthKind: brush, Depths: depthSelection{Count: 2, Ticks: [4]int{24, 6}}})
	d.confirmHome()
	d.surfaceReady.Set(true)
	d.switchPen(brush)
	d.tt.Frame()
	d.clickSheet(t, "画纸管理")
	d.clickSheet(t, "验证笔压")
	d.settleSheet(t)
	if d.levelActive() || !d.tt.HasText("验证笔压 · 2 档 · 平面") {
		t.Fatal("flat verification falsely suggests a surface")
	}
	job, err := d.currentJob()
	if err != nil || job.Level != nil || len(job.PathZ) == 0 {
		t.Fatal("missing flat verification", err)
	}
	seen := [2]bool{}
	for _, z := range job.PathZ {
		switch {
		case math.Abs(z-1.53) < 1e-9:
			seen[0] = true
		case math.Abs(z-1.62) < 1e-9:
			seen[1] = true
		default:
			t.Fatal("unselected pressure", z)
		}
	}
	if !seen[0] || !seen[1] {
		t.Fatal("missing pressure samples", seen)
	}
	if b, ok := d.tt.AccessByRole(ui.RoleButton, "清除校准数据"); !ok || b.Disabled {
		t.Fatal("cannot manage pressure without a surface")
	}
}

func TestSurfaceOnlyDoesNotInventPressure(t *testing.T) {
	calibrationStorePaths(t)
	m := contactTestMap()
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		a.rememberLevel(m)
		for i, field := range a.levelCounts {
			field.Set(strconv.Itoa(m.Counts[i]))
		}
		a.depths.Set(depthSelection{Count: 1, Ticks: [4]int{25}})
		tt.Frame()
		a.applySurface()
	})
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		if a.level.Peek() != m || !a.initialPressure.Peek() || a.contactDepths() != (depthSelection{Count: 1}) ||
			a.penDownZ.Peek() != m.contact(point{plotHomeX, plotHomeY}) || a.pressureProblem() != "" {
			t.Fatalf("surface treated unconfirmed ladder as pressure: %+v", a.storedCalibration)
		}
	})
}

func TestPressureLabKeepsSurfaceAndContact(t *testing.T) {
	calibrationStorePaths(t)
	m, base := contactTestMap(), 1.5
	brushDepth := depthSelection{Count: 2, Ticks: [4]int{110, 15}}
	if err := saveCalibration(savedCalibration{Level: m, DepthKind: brush, Depths: brushDepth, CenterContactZ: &base}); err != nil {
		t.Fatal(err)
	}
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		a.editorTab.Set(1)
		a.calibrationMode.Set(pressureLab)
		a.labStep.Set(.1)
		tt.Frame()
		a.liftOffset.Set(.35)
		a.labContact.Set(2.25)
		a.toggleLabLine(8)
		a.applyLabPressure()
		tt.Frame()
		gelDepth := depthSelection{Count: 1, Ticks: [4]int{140}}
		if a.level.Peek() != m || a.centerContactZ.Peek() != base || a.penUpZ.Peek() != 1.979 || a.contactDepths() != gelDepth || math.Abs(a.penDownZ.Peek()-.8) > 1e-10 {
			t.Fatal("strip changed the original surface or used the scrap contact for drawing", a.errorText.Peek())
		}
		m.Lines, m.StepTicks, m.SpanTicks, m.BaseZ = 5, 1, 4, 1
		a.rememberLevel(m)
		if a.surfaceProblem() == "" {
			t.Fatal("incomplete surface accepted")
		}
		for i, field := range a.levelCounts {
			m.Counts[i] = 1 + i%5
			field.Set(strconv.Itoa(m.Counts[i]))
		}
		tt.Frame()
		if msg := a.surfaceProblem(); msg != "" {
			t.Fatal(msg)
		}
		a.applySurface()
		tt.Frame()
		c, err := loadCalibration()
		if err != nil || c.Level != m || c.CenterContactZ == nil || *c.CenterContactZ != base || c.Depths != gelDepth ||
			a.inks.Peek().profiles["#FF0000"].Depths != brushDepth || a.contactDepths() != gelDepth || a.penHeightsConfirmed.Peek() {
			t.Fatalf("narrow surface overwrote independent depths or contact: %+v %v", c, err)
		}
	})
}
