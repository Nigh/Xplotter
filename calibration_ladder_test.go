package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestCalibrationLadder(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		calibrationLadder(a)
	}, 500, 550)
	defer tt.Close()
	defer a.closeLife()
	a.switchPen(brush)
	tt.Frame()
	// Historical 17-line sheets keep the original spacing and one-tick edits.
	a.rememberLevel(levelMap{X: 28, Y: 28, W: 200, H: 200})
	a.levelCounts[12].Set("10")
	a.levelCounts[0].Set("12")
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	disabled := func(label string) {
		t.Helper()
		if b, ok := tt.AccessNamed(label); !ok || !b.Disabled {
			t.Fatalf("%q should be disabled: %+v", label, b)
		}
	}
	wantDepths := func(ticks ...int) {
		t.Helper()
		want := depthSelection{Count: len(ticks)}
		copy(want.Ticks[:], ticks)
		if got := a.depths.Peek(); got != want {
			t.Fatalf("depths = %+v, want %+v", got, want)
		}
	}
	disabled("第 11 条线")
	click("第 8 条线")
	click("第 10 条线")
	wantDepths(10, 0)
	disabled("第 2 档减压")
	a.sampleIndex.Set(0)
	tt.Frame()
	if !tt.Checked("第 10 条线") || !tt.Checked("第 12 条线") || tt.Checked("第 8 条线") {
		t.Fatal("changing samples did not preserve relative depth highlights")
	}
	click("第 10 条线")
	wantDepths(0)
	click("第 2 条线")
	click("第 9 条线")
	click("第 6 条线")
	wantDepths(50, 30, 15, 0)
	disabled("第 1 条线")
	click("移除第 2 档")
	click("第 3 档加压")
	wantDepths(50, 15, 1)
	if tt.Checked("第 12 条线") {
		t.Fatal("fine adjustment still indicates the printed zero line")
	}
	click("第 12 条线")
	wantDepths(50, 15, 1, 0)
	disabled("第 3 档减压")
	disabled("第 4 档加压")
	click("第 2 条线")
	a.levelCounts[0].Set("17")
	tt.Frame()
	click("第 1 条线")
	wantDepths(80, 15, 1, 0)
	disabled("第 1 档加压")
	click("第 1 档减压")
	wantDepths(79, 15, 1, 0)
	if !tt.HasText("0.395 mm") {
		t.Fatal("adjusted depth not shown in mm")
	}
	a.sampleIndex.Set(1)
	tt.Frame()
	disabled("第 1 条线")
	if tt.Checked("第 17 条线") {
		t.Fatal("blank sample shows a selected zero-depth line")
	}
	a.sampleIndex.Set(0)
	a.busy.Set(true)
	tt.Frame()
	disabled("第 17 条线")
	disabled("第 1 档减压")
	disabled("移除第 1 档")
}

func TestCalibrationLadderSwitchPrintedScale(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		calibrationLadder(a)
	}, 500, 700)
	defer tt.Close()
	defer a.closeLife()
	m := a.levelBox.Peek()
	m.StepTicks = 1
	m.Lines, m.SpanTicks = 20, 25
	a.rememberLevel(m)
	a.levelCounts[12].Set("3")
	tt.Frame()
	if _, ok := tt.AccessNamed("第 20 条线"); !ok || !tt.HasText("量程 0–0.125 mm") {
		t.Fatalf("missing twenty-line scale: %v", tt.Texts())
	}
	if err := tt.Click("第 2 条线"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// The rounded offsets of lines 2 and 3 are 1 and 3 ticks, not a uniform gap.
	if a.depths.Peek().Ticks[0] != 2 || !tt.HasText("0.010 mm") {
		t.Fatalf("wrong depth for rounded gap: %+v", a.depths.Peek())
	}
	if err := tt.Click("第 2 条线"); err != nil {
		t.Fatal(err)
	}
	m.Lines, m.SpanTicks = 5, 4
	a.rememberLevel(m)
	a.levelCounts[12].Set("5")
	tt.Frame()
	if _, ok := tt.AccessNamed("第 6 条线"); ok || !tt.HasText("量程 0–0.020 mm") {
		t.Fatalf("stale scale after switching: %v", tt.Texts())
	}
	if err := tt.Click("第 1 条线"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if b, ok := tt.AccessNamed("第 1 档加压"); !ok || !b.Disabled || a.depths.Peek().Ticks[0] != 4 {
		t.Fatalf("wrong five-line maximum: %+v, depths %+v", b, a.depths.Peek())
	}
	if err := tt.Click("第 1 档减压"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.Checked("第 2 条线") || a.depths.Peek().Ticks[0] != 3 {
		t.Fatalf("fine step does not match five-line scale: %+v", a.depths.Peek())
	}
}

func TestPenLadderSelection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		calibrationLadder(a)
	}, 560, 700)
	defer tt.Close()
	defer a.closeLife()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	disabled := func(label string) {
		t.Helper()
		if b, ok := tt.AccessNamed(label); !ok || !b.Disabled {
			t.Fatalf("%q should be disabled: %+v", label, b)
		}
	}
	if a.penKind.Peek() != gel {
		t.Fatalf("new profile is %s", a.penKind.Peek())
	}
	m := a.levelFrame()
	m.BaseZ = 1
	a.rememberLevel(m)
	for _, n := range a.levelCounts {
		n.Set("10")
	}
	tt.Frame()
	click("第 8 条线")
	click("第 5 条线")
	if d := a.depths.Peek(); d != (depthSelection{Count: 1, Ticks: [4]int{25}}) || !tt.Checked("第 5 条线") || tt.Checked("第 8 条线") || a.calibrationProblem() != "" {
		t.Fatalf("second gel selection did not replace first: %+v", d)
	}
	click("第 5 条线")
	a.applyCalibration()
	if a.depths.Peek().Count != 0 || a.calibrationProblem() == "" || a.levelActive() {
		t.Fatal("canceled selection applied")
	}
	click("第 8 条线")
	a.applyCalibration()
	tt.Frame()
	a.switchPen(brush)
	tt.Frame()
	m, msg := a.scanRange()
	if msg != "" || !m.Wide || m.StepTicks != 20 {
		t.Fatalf("brush pattern: %+v %s", m, msg)
	}
	a.rememberLevel(m)
	a.levelCounts[12].Set("5")
	a.zResolution.Set(.025) // Changing the next scan cannot change this printed sheet.
	tt.Frame()
	click("第 5 条线")
	click("第 3 条线")
	click("第 2 条线")
	click("第 1 条线")
	if d := a.depths.Peek(); d != (depthSelection{Count: 4, Ticks: [4]int{80, 60, 40, 0}}) {
		t.Fatalf("brush levels: %+v", d)
	}
	disabled("第 4 条线")
	disabled("第 1 档加压")
	disabled("第 2 档减压")
	click("第 3 条线")
	click("第 3 档加压")
	if d := a.depths.Peek(); d != (depthSelection{Count: 3, Ticks: [4]int{80, 60, 20}}) {
		t.Fatalf("brush adjustment ignored printed resolution: %+v", d)
	}
	// Older saved depths need not be multiples of this pattern's step.
	a.depths.Set(depthSelection{Count: 3, Ticks: [4]int{51, 40, 29}})
	tt.Frame()
	disabled("第 2 档减压")
	disabled("第 2 档加压")
}
