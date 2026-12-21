package main

import (
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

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
	cfg.PenUpZ = .89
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
	tt := ui.NewTester(func() { a = newAppState(ui.Current()); settingsPanel(a) }, 356, 1100)
	defer tt.Close()
	defer a.closeLife()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("笔压校准")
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
	if btn, ok := tt.AccessByRole(ui.RoleButton, "应用调平与笔压"); !ok || !btn.Disabled {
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
	click("应用调平与笔压")
	want := run
	for i := range want.Counts {
		want.Counts[i] = 8
	}
	want.Counts[0], want.Counts[24] = 0, 17
	if a.level.Peek() != want || a.arcFitting.Peek() {
		t.Fatalf("wrong output frame or counts: %+v", a.level.Peek())
	}
	a.penHeightsConfirmed.Set(true)
	click("清除校准数据")
	if a.settingsSnapshot().Level != (levelMap{}) || a.penHeightsConfirmed.Peek() || !a.arcFitting.Peek() {
		t.Fatal("clear did not restore unlevelled output")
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

func TestLevelPressureRegistration(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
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
	m = run
	settings := a.settingsSnapshot()
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := writeAppSettingsFile(file, settings); err != nil {
		t.Fatal(err)
	}
	got, err := readAppSettingsFile(file)
	if err != nil || got.Level != m || got.Depths != d {
		t.Fatalf("lost calibration: %+v %v", got, err)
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
	if err := writeGCode(&out, verify, false); err != nil || !strings.Contains(out.String(), "G1 X") {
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
	if err := writeGCode(&out, job, false); err != nil {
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
	if err := writeGCode(&out, job, false); err != nil || !strings.Contains(out.String(), "G1 Z1.070 ") {
		t.Fatalf("single pressure: %v %s", err, out.String())
	}
}
