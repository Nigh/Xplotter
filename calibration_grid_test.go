package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestCalibrationGridKeyboardSelection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.rememberLevel(a.levelBox.Peek())
		ui.Column().Style(panelStyle).Children(func() { calibrationGrid(a) })
	}, 330, 480)
	t.Cleanup(func() {
		tt.Close()
		a.closeLife()
	})
	tt.Frame()
	check := func(label string, index int) {
		t.Helper()
		if !tt.Focused(label) || a.sampleIndex.Peek() != index {
			t.Fatalf("%s: focused=%v, sample=%d, want %d", label, tt.Focused(label), a.sampleIndex.Peek(), index)
		}
	}
	if err := tt.Click("第 1 行第 5 列可见线数"); err != nil {
		t.Fatal(err)
	}
	check("第 1 行第 5 列可见线数", 4)
	tt.Type("10")
	tt.Key(0, ui.KeyEnter)
	check("第 2 行第 1 列可见线数", 5)
	tt.Type("8")
	tt.Key(0, ui.KeyTab)
	check("第 2 行第 2 列可见线数", 6)
	if a.levelCounts[4].Peek() != "10" || a.levelCounts[5].Peek() != "8" || !tt.HasText("最大高差 0.050 mm") {
		t.Fatalf("wrong counts or height spread after advancing: %v", tt.Texts())
	}
	tt.Type("18")
	if !tt.HasText("第 2 行第 2 列请输入 0–17 的整数") {
		t.Fatalf("missing invalid count location: %v", tt.Texts())
	}

	m := a.levelBox.Peek()
	m.StepTicks = 1
	m.Lines, m.SpanTicks = 5, 4
	a.rememberLevel(m)
	a.levelCounts[0].Set("5")
	a.levelCounts[1].Set("6")
	tt.Frame()
	if !tt.HasText("逐行填写 0–5") || !tt.HasText("0 或 5 条已达量程边界") || !tt.HasText("第 1 行第 2 列请输入 0–5 的整数") {
		t.Fatalf("wrong five-line limits: %v", tt.Texts())
	}

	m.Lines, m.SpanTicks = 20, 25
	a.rememberLevel(m)
	a.levelCounts[0].Set("20")
	a.levelCounts[1].Set("3")
	tt.Frame()
	if !tt.HasText("逐行填写 0–20") || !tt.HasText("0 或 20 条已达量程边界") || !tt.HasText("最大高差 0.110 mm") {
		t.Fatalf("wrong twenty-line limits or height spread: %v", tt.Texts())
	}
}
