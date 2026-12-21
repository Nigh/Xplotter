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
	a.rememberLevel(a.levelBox.Peek())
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
