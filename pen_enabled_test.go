package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPenEnabledRestartAndDrawing(t *testing.T) {
	settings, _ := calibrationStorePaths(t)
	path := filepath.Join(filepath.Dir(settings), "colors.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeSettingsData(path, initialColors); err != nil {
		t.Fatal(err)
	}
	black, red, blue := initialColors[0], initialColors[1], initialColors[2]
	profile := penProfile{Depths: depthSelection{Count: 2, Ticks: [4]int{40, 10}}, Widths: [4]float64{.7, .2}}
	rules := []hatchRule{
		{hslRange{350, 10, 0, 100, 0, 100}, red.Hex, 3},
		{hslRange{200, 270, 0, 100, 0, 100}, blue.Hex, 1},
		{hslRange{10, 40, 0, 100, 0, 100}, black.Hex, 1},
		{hslRange{40, 60, 0, 100, 0, 100}, red.Hex, 1},
	}
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		single := a.singleInk.Peek()
		if single.pen(0) != black || a.multiColor.Peek() {
			t.Fatal("legacy library must start with only its first pen enabled")
		}
		a.inkTarget.Set(red.Hex)
		if err := a.savePen("保存修改", red, profile); err != nil {
			t.Fatal(err)
		}
		if err := a.setPenEnabled(red.Hex, true); err != nil {
			t.Fatal(err)
		}
		next := *a.inks.Peek()
		for _, rule := range rules {
			if err := next.setRule(-1, rule); err != nil {
				t.Fatal(err)
			}
		}
		next.contourHex, next.contourLevel = blue.Hex, 1
		next.contours = []inkOverride{{hex: blue.Hex, level: 1}, {hex: red.Hex, level: 2}}
		if !a.saveAssignments(&next) {
			t.Fatal(a.inkError.Peek())
		}
		d := a.drawingInks.Peek()
		if !a.multiColor.Peek() || a.singleInk.Peek() != single || !slices.Equal(d.colors, []penColor{black, red}) ||
			!slices.Equal(d.rules, []hatchRule{rules[0], rules[2], rules[3]}) || d.contourHex != "" || d.contourLevel != 0 ||
			!slices.Equal(d.contours, next.contours[1:]) || d.palette.match(tracePixel{b: 255}) != 0 || next.ruleNumber(2) != 3 {
			t.Fatalf("disabled pen affected drawing or reset default: %+v", d)
		}
		changed := next
		rules[0].levels = 2
		if err := changed.setRule(0, rules[0]); err != nil {
			t.Fatal(err)
		}
		if !a.saveAssignments(&changed) || a.drawingInks.Peek().palette != d.palette || d.rules[0].levels != 3 {
			t.Fatal("level change invalidated trace or mutated old drawing", a.inkError.Peek())
		}
		if err := a.setPenEnabled(black.Hex, false); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		d = a.drawingInks.Peek()
		if a.multiColor.Peek() || d.pen(0) != red || d.palette != nil || len(d.rules)+len(d.contours) != 0 || d.contourHex != "" || a.appliedDepths.Peek() != profile.Depths {
			t.Fatal("single pen did not take over pressure or bypass assignments")
		}
		if err := a.setPenEnabled(blue.Hex, true); err != nil {
			t.Fatal(err)
		}
		if d = a.drawingInks.Peek(); d.contourHex != blue.Hex || !slices.Equal(d.contours, next.contours) || !slices.Equal(d.colors, []penColor{red, blue}) {
			t.Fatal("re-enabling lost contour assignments or reordered pens")
		}
	})
	withStoredCalibration(t, func(a *appState, _ *ui.Tester) {
		m := a.inks.Peek()
		if !slices.Equal(m.colors, initialColors) || !slices.Equal(m.rules, rules) || m.contourHex != "" || len(m.contours) != 0 ||
			!slices.Equal(a.drawingInks.Peek().colors, []penColor{red, blue}) || a.appliedDepths.Peek() != profile.Depths {
			t.Fatalf("restart changed pen settings or persisted canvas assignments: %+v, %s", m, a.inkError.Peek())
		}
		a.inkTarget.Set(blue.Hex)
		if err := a.savePen("设为默认", penColor{}, penProfile{}); err != nil {
			t.Fatal(err)
		}
		got, err := loadPenColors()
		if err != nil || !slices.Equal(got.colors, []penColor{blue, black, red}) || !slices.Equal(got.rules, rules) || !slices.Equal(got.drawing().colors, []penColor{blue, red}) {
			t.Fatal("changing default changed rule numbers or enabled pens", err)
		}
		a.clearInks()
		if got, err := loadPenColors(); err != nil || len(got.rules) != 0 || got.enabledCount() != 2 || got.profiles[red.Hex] != profile {
			t.Fatal("explicit clear failed to persist or erased pen preferences", err)
		}
	})
}

func TestPenEnabledConflicts(t *testing.T) {
	a, tt := deviceTestState(t)
	tt.Frame()
	black, red, blue := initialColors[0], initialColors[1], initialColors[2]
	next := *a.inks.Peek()
	for _, c := range []penColor{black, red} {
		if err := next.setRule(-1, hatchRule{fullHSL(), c.Hex, 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := next.checkRule(-1, next.rules[1]); err == nil || !strings.Contains(err.Error(), "重叠") {
		t.Fatal("disabled pen accepted overlapping ranges of its own", err)
	}
	if !a.saveAssignments(&next) {
		t.Fatal(a.inkError.Peek())
	}
	if err := a.setPenEnabled(blue.Hex, true); err != nil {
		t.Fatal(err)
	}
	before, single := a.inks.Peek(), a.singleInk.Peek()
	a.inkTarget.Set(red.Hex)
	for _, err := range []error{
		before.checkRule(-1, hatchRule{fullHSL(), blue.Hex, 1}),
		a.setPenEnabled(red.Hex, true),
		a.savePen("设为默认", penColor{}, penProfile{}),
	} {
		if err == nil || !strings.Contains(err.Error(), "重叠") || !strings.Contains(err.Error(), black.label()) || !strings.Contains(err.Error(), "范围") ||
			!strings.Contains(err.Error(), red.label()) && !strings.Contains(err.Error(), blue.label()) {
			t.Fatal("missing conflicting pens or range", err)
		}
	}
	got, err := loadPenColors()
	if err != nil || got.enabled(red.Hex) || got.pen(0) != black || !slices.Equal(got.rules, before.rules) || a.inks.Peek() != before || a.singleInk.Peek() != single {
		t.Fatal("conflict changed stored or published settings", err)
	}
	if err := a.setPenEnabled(blue.Hex, false); err != nil {
		t.Fatal(err)
	}
	if err := a.setPenEnabled(black.Hex, false); err == nil || !a.inks.Peek().enabled(black.Hex) {
		t.Fatal("disabled last pen")
	}
	if err := a.savePen("设为默认", penColor{}, penProfile{}); err != nil || a.multiColor.Peek() || a.singleInk.Peek().pen(0) != red {
		t.Fatal("switching single default should not conflict with previous pen", err)
	}
}

func TestPenEnabledFailedSaveKeepsDraft(t *testing.T) {
	a, tt := deviceTestState(t)
	tt.Frame()
	path, err := userAppFilePath("colors.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "blocked"), 0700); err != nil {
		t.Fatal(err)
	}
	before, single := a.inks.Peek(), a.singleInk.Peek()
	rule := hatchRule{fullHSL(), initialColors[1].Hex, 1}
	draft := newHSLEditor(-1, rule)
	a.hslEdit.Set(draft)
	next := *before
	if err := next.setRule(-1, rule); err != nil {
		t.Fatal(err)
	}
	if a.saveAssignments(&next) || a.inkError.Peek() == "" || a.hslEdit.Peek() != draft || a.inks.Peek() != before {
		t.Fatal("failed save lost draft or published a rule")
	}
	if err := a.setPenEnabled(initialColors[1].Hex, true); err == nil || a.multiColor.Peek() || a.singleInk.Peek() != single || a.inks.Peek() != before {
		t.Fatal("failed enable changed effective pens")
	}
	a.publishInks(&next)
	// A new palette closes the preceding editor. Open the saved rule for
	// editing before simulating a failure to clear that palette.
	draft = newHSLEditor(0, rule)
	a.hslEdit.Set(draft)
	a.clearInks()
	if a.inks.Peek() != &next || a.hslEdit.Peek() != draft || len(next.rules) != 1 {
		t.Fatal("failed clear removed assignments or draft")
	}
}

func TestPenEnabledDamagedLibrary(t *testing.T) {
	a, _ := deviceTestState(t)
	path, err := userAppFilePath("colors.json")
	if err != nil {
		t.Fatal(err)
	}
	p := penProfile{Depths: depthSelection{Count: 1}}
	for _, damage := range []func([]savedPen){
		func(pens []savedPen) { pens[0].Enabled = false },
		func(pens []savedPen) { pens[1].Enabled = true },
		func(pens []savedPen) { pens[1].Rules[0].Number = 1 },
		func(pens []savedPen) { pens[1].Rules[0].Levels = 2 },
		func(pens []savedPen) { pens[1].Rules[0].Bounds.LMax = 101 },
	} {
		pens := []savedPen{
			{initialColors[0], p, true, []savedRule{{1, fullHSL(), 1}}},
			{initialColors[1], p, false, []savedRule{{2, fullHSL(), 1}}},
		}
		damage(pens)
		if err := writeSettingsData(path, pens); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		a.inkState = newInkState()
		a.migratePens()
		if a.inkLoadError == "" || a.setPenEnabled(initialColors[1].Hex, true) == nil {
			t.Fatalf("allowed damaged library: %s", before)
		}
		a.clearInks()
		if got, err := os.ReadFile(path); err != nil || string(got) != string(before) {
			t.Fatal("temporary defaults replaced damaged file", err)
		}
	}
}
