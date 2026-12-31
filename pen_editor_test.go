package main

import (
	"math"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPenLineOffsetsAndWidths(t *testing.T) {
	d := sheetWorkspace(t, nil)
	f := d.samples
	strip := pressureStrip{Step: .025, Lines: 12, Spacing: 2}
	f.count.Set(4)
	for i, n := range []string{"1", "4", "9", "11"} {
		f.values[i].Set(n)
	}
	p, err := f.profile(strip)
	if err != nil || p.Depths.Ticks != [4]int{50, 40, 15, 0} || p.Widths != [4]float64{} {
		t.Fatalf("expected global width and offsets from line 1: %+v %v", p, err)
	}
	for _, bad := range []string{"", "0", "4", "11", "12", "13", "1.5"} {
		f.values[2].Set(bad)
		if _, err := f.profile(strip); err == nil {
			t.Fatalf("accepted line %q", bad)
		}
	}
	f.values[2].Set("9")
	for _, i := range []int{0, 1, 3} {
		f.widths[i].Set(".4")
		if _, err := f.profile(strip); err == nil {
			t.Fatalf("missing endpoint accepted: %d", i)
		}
		f.widths[i].Set("")
	}
	f.widths[0].Set(".2")
	f.widths[3].Set("1.2")
	p, err = f.profile(strip)
	if err != nil || math.Abs(p.Widths[1]-1) > 1e-12 || math.Abs(p.Widths[2]-.5) > 1e-12 {
		t.Fatalf("uneven interpolation: %+v %v", p, err)
	}
	f.widths[1].Set(".85")
	p, err = f.profile(strip)
	if err != nil || math.Abs(p.Widths[1]-1.1) > 1e-12 {
		t.Fatalf("middle anchor ignored: %+v %v", p, err)
	}
	for _, bad := range []string{"0", "-.1", "5.1", "NaN"} {
		f.widths[2].Set(bad)
		if _, err := f.profile(strip); err == nil {
			t.Fatalf("accepted width %q", bad)
		}
	}
}

func TestPenLibrarySurvivesClearingPaper(t *testing.T) {
	base := 1.5
	want := depthSelection{Count: 3, Ticks: [4]int{50, 20, 0}}
	d := sheetWorkspace(t, &savedCalibration{Level: contactTestMap(), CenterContactZ: &base, DepthKind: brush, Depths: want})
	d.clearCalibration()
	d.tt.Frame()
	withStoredCalibration(t, func(a *appState, _ *ui.Tester) {
		if a.levelActive() || a.centerContactZ.Peek() >= 0 || a.contactDepths() != want || a.pressureProblem() == "" {
			t.Fatal("clearing paper lost legacy pen or authorized output without a contact")
		}
	})
}

func TestPenDefaultKeepsGrayAnchorsAcrossRestart(t *testing.T) {
	calibrationStorePaths(t)
	base := 1.5
	if err := saveCalibration(savedCalibration{CenterContactZ: &base, DepthKind: gel, Depths: depthSelection{Count: 1}}); err != nil {
		t.Fatal(err)
	}
	p := penProfile{Depths: depthSelection{Count: 3, Ticks: [4]int{40, 25, 0}}}
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		if err := a.savePen("保存修改", initialColors[0], p); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		a.pressureGray[1].Set(107)
		if err := saveAppSettings(a.settingsSnapshot()); err != nil {
			t.Fatal(err)
		}
	})
	withStoredCalibration(t, func(a *appState, _ *ui.Tester) {
		cfg := a.plotConfig()
		if cfg.Pressure.Count != 3 || cfg.Pressure.Gray[1] != 107 || cfg.pressureZ(1) != 1.375 {
			t.Fatalf("stale paper record replaced default pen settings: %+v", cfg.Pressure)
		}
	})
}

func TestPenManualLadderFirstPaper(t *testing.T) {
	for _, surface := range []bool{false, true} {
		t.Run(strconv.FormatBool(surface), func(t *testing.T) {
			calibrationStorePaths(t)
			s := defaultAppSettings()
			s.PenKind = brush
			s.penSettings, s.OtherPen = s.OtherPen, s.penSettings
			s.PenDownZ, s.Pressure.Count = 1.25, 3
			s.Pressure.ExtraZ = [3]float64{1.35, 1.5}
			if err := saveAppSettings(s); err != nil {
				t.Fatal(err)
			}
			want := depthSelection{Count: 3, Ticks: [4]int{50, 30, 0}}
			check := func(a *appState) {
				t.Helper()
				if a.appliedDepths.Peek() != want || a.pressureLevels() != 3 || math.Abs(a.penDownZ.Peek()+.25-a.centerContactZ.Peek()) > 1e-9 {
					t.Fatalf("first paper lost manual ladder: %+v", a.settingsSnapshot())
				}
			}
			withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
				if surface {
					m := contactTestMap()
					a.rememberLevel(m)
					for i, count := range m.Counts {
						a.levelCounts[i].Set(strconv.Itoa(count))
					}
					tt.Frame()
					a.applySurface()
				} else {
					a.applyContactBase(2)
				}
				tt.Frame()
				check(a)
			})
			withStoredCalibration(t, func(a *appState, _ *ui.Tester) { check(a) })
		})
	}
}

func TestPenNewFromScannedLines(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.tt.Resize(1420, 1350)
	d.clickSheet(t, "画笔管理")
	d.clickSheet(t, "新增画笔")
	d.penName.Set("细线")
	d.penHex.Set("#008000")
	d.clickSheet(t, "试画与扫描")
	d.labContact.Set(1.25)
	d.labStep.Set(.035)
	d.labLines.Set(8)
	d.tt.Frame()
	for i, n := range []string{"1", "5", "8"} {
		d.clickSheet(t, "添加挡位")
		field, ok := d.tt.AccessByRole(ui.RoleTextField, "第 "+strconv.Itoa(i+1)+" 挡线号")
		if !ok || field.Bounds.Empty() {
			t.Fatal("missing line field", i)
		}
		d.tt.ClickAt(field.Bounds.Center())
		d.tt.Type(n)
		d.tt.Frame()
	}
	d.samples.widths[0].Set(".2")
	d.samples.widths[2].Set(".9")
	d.clickSheet(t, "保存并应用笔压")
	p := d.inks.Peek().profiles["#008000"]
	if p.Depths != (depthSelection{Count: 3, Ticks: [4]int{49, 28, 0}}) || math.Abs(p.Widths[1]-.6) > 1e-9 || d.pressureLevels() != 1 || d.centerContactZ.Peek() >= 0 {
		t.Fatalf("new pen scan changed default or lost paper measurements: %+v %s", p, d.labSelectionProblem())
	}
	d.clickSheet(t, "返回笔库")
	if d.inkTarget.Peek() != "#008000" || d.manual.count.Peek() != 3 || d.manual.values[1].Peek() != "0.140" || d.labContact.Peek() >= 0 || d.packets.Len() != 0 {
		t.Fatal("wrong pen or machine state on return")
	}
}

func TestPenManagerManualCloneAndRestart(t *testing.T) {
	d := sheetWorkspace(t, nil)
	tt := d.tt
	tt.Resize(1420, 1080)
	click := func(label string) { t.Helper(); d.clickSheet(t, label) }
	fill := func(label, value string) {
		t.Helper()
		field, ok := tt.AccessByRole(ui.RoleTextField, label)
		if !ok || field.Bounds.Empty() {
			t.Fatal("missing field", label)
		}
		tt.ClickAt(field.Bounds.Center())
		tt.Key(ui.Ctrl, ui.KeyA)
		tt.Type(value)
		tt.Frame()
	}
	click("画笔管理")
	click("新增画笔")
	fill("画笔名称", "墨绿")
	click("颜色 #008000")
	fill("第 1 挡下压量", "0.101")
	if b, ok := tt.AccessByRole(ui.RoleButton, "保存画笔"); !ok || !b.Disabled {
		t.Fatal("off-grid pressure accepted")
	}
	fill("第 1 挡下压量", ".025")
	fill("第 1 挡线宽", ".25")
	click("添加挡位")
	fill("第 2 挡下压量", "0.100")
	fill("第 2 挡线宽", ".7")
	click("保存画笔")
	want := penProfile{Depths: depthSelection{Count: 2, Ticks: [4]int{20, 5}}, Widths: [4]float64{.7, .25}}
	if d.inks.Peek().profiles["#008000"] != want || d.pressureLevels() != 1 {
		t.Fatal("saving changed default or lost profile", tt.Texts())
	}
	click("克隆")
	fill("画笔名称", "紫罗兰")
	fill("画笔色码", "#AABBCC")
	click("保存画笔")
	click("设为默认")
	if d.inks.Peek().pen(0).Name != "紫罗兰" || d.contactDepths() != want.Depths || d.penHeightsConfirmed.Peek() {
		t.Fatal("clone lost profile or reused height", tt.Texts())
	}
	fill("第 2 挡线宽", "1.2")
	click("保存画笔")
	d.applyContactBase(1.5)
	if d.packets.Len() != 0 {
		t.Fatal("editing sent motion")
	}
	withStoredCalibration(t, func(a *appState, test *ui.Tester) {
		cfg := a.plotConfig()
		if a.inks.Peek().profiles["#008000"] != want || cfg.Pressure.Widths[0] != 1.2 || cfg.Pressure.Count != 2 || cfg.PenDownZ != 1.4 || cfg.pressureZ(1) != 1.475 {
			t.Fatalf("persisted pen/clone mismatch: %+v", cfg.Pressure)
		}
	})
}
