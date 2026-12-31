package main

import (
	"math"
	"os"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPenProfilesSwitchRestart(t *testing.T) {
	calibrationStorePaths(t)
	var gelProfile, brushProfile penSettings
	var a *appState
	var published []appSettings
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		pressureControls(a)
		ui.Watch(a.settingsSnapshot, func(s, _ appSettings) { published = append(published, s) })
	}, 420, 720)
	defer tt.Close()
	defer a.closeLife()
	tt.Frame()
	a.penWidth.Set(.4)
	a.pressureWidth[0].Set(.32)
	a.penDownZ.Set(1.25)
	tt.Frame()
	a.liftOffset.Set(.6)
	a.penHeightsConfirmed.Set(true)
	tt.Frame()
	gelProfile = a.settingsSnapshot().penSettings
	published = nil
	a.switchPen(brush)
	tt.Frame()
	if a.penHeightsConfirmed.Peek() || a.penWidth.Peek() != .35 || a.zResolution.Peek() != .1 || len(published) != 1 || published[0].OtherPen != gelProfile {
		t.Fatalf("partial or incorrect switch: %+v", published)
	}
	a.penWidth.Set(.8)
	a.pressureWidth[0].Set(1.23)
	a.pressureWidth[1].Set(.71)
	a.labSpacing.Set(3.5)
	a.labStep.Set(.065)
	a.labLines.Set(12)
	a.penDownZ.Set(1)
	a.pressureCount.Set(4)
	a.adaptivePressure.Set(true)
	a.zResolution.Set(.075)
	a.drawFeed.Set(1700)
	a.contactOffset.Set(.3)
	tt.Frame()
	a.liftOffset.Set(.8)
	a.pressureGray[1].Set(53)
	tt.Frame()
	brushProfile = a.settingsSnapshot().penSettings
	if brushProfile.Pressure.ExtraZ != [3]float64{1.1, 1.2, 1.3} || !tt.HasText("自适应笔压灰度") {
		t.Fatalf("new pressure levels: %+v", brushProfile)
	}
	a.switchPen(gel)
	tt.Frame()
	got := a.settingsSnapshot()
	if got.penSettings != gelProfile || got.OtherPen != brushProfile || got.DrawFeed != 1700 || got.ScanOffset != .3 || got.LiftOffset != .8 {
		t.Fatalf("profiles mixed after switch: %+v", got)
	}
	if err := saveAppSettings(got); err != nil {
		t.Fatal(err)
	}
	withStoredCalibration(t, func(b *appState, tester *ui.Tester) {
		if b.settingsSnapshot() != got {
			t.Fatalf("restart lost settings: %+v", b.settingsSnapshot())
		}
		b.switchPen(brush)
		tester.Frame()
		if b.settingsSnapshot().penSettings != brushProfile || b.pressureTones().Gray[1] != 64 {
			t.Fatalf("restart lost brush settings: %+v", b.settingsSnapshot())
		}
		b.adaptivePressure.Set(false)
		if b.pressureTones().Gray[1] != 53 {
			t.Fatal("manual gray lost on adaptive toggle")
		}
	})
}

func TestPenSharedLevelAndContact(t *testing.T) {
	_, path := calibrationStorePaths(t)
	m, base := contactTestMap(), 1.2
	gelDepth := depthSelection{Count: 1, Ticks: [4]int{20}}
	brushDepths := depthSelection{Count: 2, Ticks: [4]int{40, 10}}
	if err := saveCalibration(savedCalibration{Level: m, Depths: gelDepth, CenterContactZ: &base}); err != nil {
		t.Fatal(err)
	}
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		a.switchPen(brush)
		tt.Frame()
		if a.penDownZ.Peek() != base || !a.initialPressure.Peek() || a.appliedDepths.Peek() != (depthSelection{Count: 1}) || a.pressureProblem() != "" || !tt.HasText("初始下压 0 mm") || a.busy.Peek() {
			t.Fatal("new pen did not start at shared contact", tt.Texts())
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != string(original) {
			t.Fatal("switch rewrote calibration", err)
		}
		a.depths.Set(brushDepths)
		a.penHeightsConfirmed.Set(true)
		a.applyCalibration()
		tt.Frame()
		if a.penHeightsConfirmed.Peek() || a.initialPressure.Peek() || a.penDownZ.Peek() != 1 || a.level.Peek() != m {
			t.Fatal("brush application changed shared level or retained confirmation")
		}
		a.pressureGray[1].Set(99)
		a.switchPen(gel)
		tt.Frame()
		a.probeX.Set(176)
		a.probeY.Set(128)
		tt.Frame()
		a.contactZ.Set(1.4)
		a.applyContactBase(a.probeBase())
		tt.Frame()
		if math.Abs(a.centerContactZ.Peek()-1.35) > 1e-10 || math.Abs(a.penDownZ.Peek()-1.25) > 1e-10 || a.appliedDepths.Peek() != gelDepth {
			t.Fatalf("wrong local contact: %v / %v", a.centerContactZ.Peek(), a.penDownZ.Peek())
		}
		c, err := loadCalibration()
		if err != nil || c.DepthKind != brush || c.Depths != brushDepths || c.OtherDepths != gelDepth || c.Level != m {
			t.Fatalf("contact review replaced a pen: %+v, %v", c, err)
		}
		if err := saveAppSettings(a.settingsSnapshot()); err != nil {
			t.Fatal(err)
		}
	})
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		if a.penKind.Peek() != gel || a.appliedDepths.Peek() != gelDepth {
			t.Fatal("restart chose last calibrated pen instead of last selected pen")
		}
		a.switchPen(brush)
		tt.Frame()
		if a.appliedDepths.Peek() != brushDepths || math.Abs(a.penDownZ.Peek()-1.15) > 1e-10 || math.Abs(a.extraZ[0].Peek()-1.3) > 1e-10 || a.pressureGray[1].Peek() != 99 {
			t.Fatalf("stale absolute brush heights: %+v", a.settingsSnapshot())
		}
		a.clearCalibration()
		a.switchPen(gel)
		tt.Frame()
		c, err := loadCalibration()
		if err != nil || c != (savedCalibration{Cleared: true}) || a.levelActive() || a.centerContactZ.Peek() >= 0 || a.needsSelection.Peek() {
			t.Fatal("cleared profile revived", c, err)
		}
	})
}

func TestPenOtherDepthChecksTravelNotScanSpan(t *testing.T) {
	for _, changeMap := range []bool{false, true} {
		t.Run(strconv.FormatBool(changeMap), func(t *testing.T) {
			calibrationStorePaths(t)
			m, base := contactTestMap(), 1.35
			for i := range m.Counts {
				m.Counts[i] = 9
			}
			c := savedCalibration{Level: m, CenterContactZ: &base, DepthKind: gel, Depths: depthSelection{Count: 1}, OtherDepths: depthSelection{Count: 2, Ticks: [4]int{60, 10}}}
			if err := saveCalibration(c); err != nil {
				t.Fatal(err)
			}
			withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
				if changeMap {
					m.SpanTicks, m.Lines = 40, 9
					a.rememberLevel(m)
					for i, count := range m.Counts {
						a.levelCounts[i].Set(strconv.Itoa(count))
					}
					a.depths.Set(c.Depths)
					a.applyCalibration()
				} else {
					a.applyContactBase(.2)
				}
				tt.Frame()
				got, err := loadCalibration()
				if err != nil || got.Level != m || got.OtherNeedsSelection == changeMap || a.pressureProblem() != "" {
					t.Fatalf("wrong pressure status: %+v %v", got, err)
				}
				if changeMap && got.OtherDepths != c.OtherDepths || !changeMap && got.OtherDepths.Count != 0 {
					t.Fatalf("incorrect inactive depth selection: %+v", got)
				}
			})
			withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
				a.switchPen(brush)
				tt.Frame()
				if changeMap {
					if a.pressureProblem() != "" || a.contactDepths() != c.OtherDepths {
						t.Fatalf("narrower map discarded safe brush depths: %+v", a.contactDepths())
					}
					return
				}
				a.preview.Set(deviceTestPreview())
				if a.pressureProblem() != reselectPressure || a.plotUnavailableReason() == "" || !math.IsNaN(a.trialZ()) || a.depths.Peek().Count != 0 {
					t.Fatal("invalid brush silently used ordinary heights")
				}
				a.applyContactBase(1.35)
				if !a.needsSelection.Peek() || a.pressureProblem() == "" {
					t.Fatal("contact review bypassed pressure selection")
				}
				a.depths.Set(depthSelection{Count: 2, Ticks: [4]int{20, 10}})
				a.applyCalibration()
				tt.Frame()
				if a.pressureProblem() != "" || a.needsSelection.Peek() || a.penDownZ.Peek() != 1.25 {
					t.Fatal("new pressure did not clear blocker", a.errorText.Peek())
				}
			})
		})
	}
}
