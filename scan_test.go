package main

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPressureScanOrderAndLabels(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ = 1
	for _, descending := range []bool{false, true} {
		v, err := pressureScan(cfg, 10, descending, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Paths) != len(v.PathZ) {
			t.Fatal("missing per-stroke pressure")
		}
		box, err := outlineRectangle(v.Paths)
		if err != nil || box[0] != (point{106, 5}) || box[2] != (point{251, 21}) {
			t.Fatalf("wrong outline: %v, %v", box, err)
		}
		step, labelZ := .05, 1.0
		if descending {
			step, labelZ = -.05, .55
		}
		circle := -1
		var digits, hatches [10]int
		for j, line := range v.Paths {
			if len(line) > 10 {
				circle++
				if line[0] != line[len(line)-1] {
					t.Fatal("open circle")
				}
			}
			if circle < 0 || circle >= 10 {
				t.Fatalf("unexpected circle %d", circle)
			}
			cx := 111 + 15*float64(circle)
			z := 1 + step*float64(circle)
			label := line[0].y <= 9
			if label {
				digits[circle]++
				z = labelZ
			} else if len(line) == 2 {
				hatches[circle]++
				dx, dy := line[1].x-line[0].x, line[1].y-line[0].y
				if math.Abs(dx-dy) > 1e-8 || math.Abs(dx) < 1e-8 {
					t.Fatalf("not a 45 degree chord: %v", line)
				}
			}
			for _, p := range line {
				if label {
					if math.Abs(p.x-cx) > 3 || p.y < 5 || p.y > 9 {
						t.Fatalf("misplaced digit %v", p)
					}
				} else if math.Abs(math.Hypot(p.x-cx, p.y-16)-5) > 1e-8 {
					t.Fatalf("circle or hatch endpoint outside rim: %v", p)
				}
			}
			if math.Abs(v.PathZ[j]-z) > 1e-8 {
				t.Fatalf("path %d Z=%v, want %v", j, v.PathZ[j], z)
			}
		}
		for i := range digits {
			if digits[i] != 1+(i+1)/10 || hatches[i] < 2 {
				t.Fatalf("circle %d: %d digits, %d hatches", i+1, digits[i], hatches[i])
			}
		}
	}
}

func TestScanTabsAndApply(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var a *appState
	tt := ui.NewTester(func() { a = newAppState(ui.Current()); settingsPanel(a) }, 400, 1100)
	defer tt.Close()
	defer a.closeLife()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("笔压调试")
	if !tt.HasText("从当前落笔高度逐渐减压 · 每圆 Z 升高 0.05 mm") {
		t.Fatal("missing release direction")
	}
	click("逐渐加压")
	if !tt.HasText("从当前落笔高度逐渐加压 · 每圆 Z 降低 0.05 mm") {
		t.Fatal("missing pressure direction")
	}
	a.penDownZ.Set(2)
	a.rememberScan(a.scanSnapshot())
	a.penDownZ.Set(1)
	tt.Frame()
	for _, label := range []string{"3 号", "8 号", "1 号", "5 号"} {
		click(label)
	}
	if b, ok := tt.AccessByRole(ui.RoleCheckBox, "2 号"); !ok || !b.Disabled {
		t.Fatal("fifth selection enabled")
	}
	click("应用")
	p := a.pressureSettings()
	if a.scanning.Peek() || p.Count != 4 || p.Gray != [4]int{0, 64, 128, 192} || a.penDownZ.Peek() != 1.65 || p.ExtraZ != [3]float64{1.8, 1.9, 2} {
		t.Fatalf("wrong scan profile: %v %v", a.penDownZ.Peek(), p)
	}
	for n := 1; n <= 3; n++ {
		click("笔压调试")
		a.rememberScan(scanRun{1, 5, false})
		tt.Frame()
		for _, label := range []string{"2 号", "3 号", "5 号"}[:n] {
			click(label)
		}
		click("应用")
		p = a.pressureSettings()
		if p.Count != n || a.penDownZ.Peek() != 1.05 || p.Gray[0] != 0 || n == 2 && p.Gray[1] != 128 || n == 3 && (p.Gray[1] != 85 || p.Gray[2] != 170) {
			t.Fatalf("%d levels: %+v", n, p)
		}
	}
}

func TestPressureScanLimits(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ = .15
	if _, err := pressureScan(cfg, 4, true, 0, 1); err != nil {
		t.Fatalf("last circle at Z zero: %v", err)
	}
	if _, err := pressureScan(cfg, 5, true, 0, 1); err == nil {
		t.Fatal("accepted negative Z")
	}
	cfg.PenUpZ = .75
	if _, err := pressureScan(cfg, 4, false, 0, 1); err == nil {
		t.Fatal("accepted insufficient pen clearance")
	}
	cfg.PenUpZ = 4
	if _, err := pressureScan(cfg, 16, false, 1, 1); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 17} {
		if _, err := pressureScan(cfg, n, false, 0, 0); err == nil {
			t.Fatalf("accepted %d circles", n)
		}
	}
	cfg.PaperHeight = 25
	if _, err := pressureScan(cfg, 1, false, 0, 0); err == nil {
		t.Fatal("accepted paper too short for labels")
	}
}
