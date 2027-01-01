package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAppSettingsStoreRoundTrip(t *testing.T) {
	want := defaultAppSettings()
	want.Mode = traceModeOptions[1].Label
	want.RotateSteps = 2
	want.Brightness = -24
	want.Contrast = 1.4
	want.Denoise = 1.25
	want.ArcTolerance = 0.125
	want.HatchSpacing, want.HatchMaxSpacing = 1.15, 12.75
	want.HatchInsetMultiplier = 1.75
	want.PenDownZ = 90
	want.LiftOffset = .1
	want.OutlineFirst = true
	want.Adaptive = true
	want.ContourPasses = 3
	want.OriginalResolution = true

	path := filepath.Join(t.TempDir(), "Xplotter", "settings.json")
	if err := writeAppSettingsFile(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := readAppSettingsFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("loaded settings = %+v, want %+v", got, want)
	}
}

func TestPenSettingsMigration(t *testing.T) {
	for _, tc := range []struct {
		data       string
		calibrated int
		kind       penKind
	}{
		{`{"pen_width":0.45}`, 0, gel},
		{`{"pen_width":0.45}`, 2, brush},
		{`{"pressure":{"count":2,"gray":[0,255],"extra_z":[0.2]}}`, 0, brush},
		{`{"pen_kind":"brush"}`, 0, brush},
		{`{"pen_kind":"gel"}`, 3, gel},
		{`{"pen_kind":"unknown"}`, 0, ""},
		{`{"pen_kind":"gel","pressure":{"count":2,"gray":[0,128],"extra_z":[0.2]}}`, 0, ""},
		{`{"pen_kind":"brush","other_pen":{"pressure":{"count":2,"gray":[0,128],"extra_z":[0.2]}}}`, 0, ""},
		{`{"pen_kind":"gel","other_pen":{"z_resolution":0.101}}`, 0, ""},
		{`{"pressure_strip":{"step":0.011}}`, 0, ""},
		{`{"pressure_strip":{"lines":2.5}}`, 0, ""},
		{`{"pressure_strip":{"spacing":0}}`, 0, ""},
		{`{"other_pen":{"pressure":{"widths":[0,-0.2]}}}`, 0, ""},
	} {
		s, err := decodeAppSettings([]byte(tc.data), tc.calibrated)
		if tc.kind == "" {
			if err == nil {
				t.Fatal("accepted invalid pen profile", tc.data)
			}
			continue
		}
		if err != nil || s.PenKind != tc.kind || s.OtherPen != defaultPenSettings(tc.kind.other()) ||
			s.ZResolution != defaultPenSettings(tc.kind).ZResolution || s.Pressure.Count == 2 && s.Pressure.Gray[1] != 128 {
			t.Fatalf("migration %s: %+v %v", tc.data, s, err)
		}
	}
}

func TestPenDamagedCalibrationProfiles(t *testing.T) {
	for _, key := range []string{"pressure_depths", "other_depths"} {
		t.Run(key, func(t *testing.T) {
			settings, path := calibrationStorePaths(t)
			m := contactTestMap()
			raw := map[string]any{
				"drawing_level": m, "center_contact_z": 1.35, "depth_kind": brush,
				"pressure_depths": depthSelection{Count: 2, Ticks: [4]int{20, 5}},
				"other_depths":    depthSelection{Count: 1, Ticks: [4]int{10}},
			}
			raw[key] = map[string]any{"Count": 2, "Ticks": []int{20}}
			if err := writeSettingsData(path, raw); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(settings, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
				if a.penKind.Peek() != brush || a.level.Peek() != m || a.centerContactZ.Peek() != 1.35 || a.editorError.Peek() == "" {
					t.Fatal("damaged ordinary settings lost shared calibration")
				}
				for _, kind := range []penKind{brush, gel} {
					a.switchPen(kind)
					tt.Frame()
					damaged := (kind == brush) == (key == "pressure_depths")
					if a.needsSelection.Peek() != damaged || (a.pressureProblem() != "") != damaged || (a.appliedDepths.Peek().Count == 0) != damaged {
						t.Fatalf("wrong pressure status for %s: %q", kind, a.pressureProblem())
					}
				}
			})
		})
	}
}

func TestPenLegacyDefaultUsesNamedSlot(t *testing.T) {
	settings, _ := calibrationStorePaths(t)
	base := 1.5
	brushDepths := depthSelection{Count: 2, Ticks: [4]int{50, 10}}
	if err := saveCalibration(savedCalibration{
		CenterContactZ: &base, DepthKind: gel, Depths: depthSelection{Count: 1}, OtherDepths: brushDepths,
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(settings), "colors.json")
	if err := os.WriteFile(path, []byte(`[{"name":"红","hex":"#FF0000","kind":"brush"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	withStoredCalibration(t, func(a *appState, _ *ui.Tester) {
		cfg := a.plotConfig()
		if a.contactDepths() != brushDepths || cfg.Pressure.Count != 2 || cfg.PenDownZ != 1.25 || cfg.pressureZ(1) != 1.45 {
			t.Fatalf("default brush used active gel pressure: %+v", cfg.Pressure)
		}
	})
}

func TestPenDamagedSelectionSurvivesPaletteSave(t *testing.T) {
	calibrationStorePaths(t)
	base := 1.5
	if err := saveCalibration(savedCalibration{CenterContactZ: &base, DepthKind: gel, NeedsSelection: true}); err != nil {
		t.Fatal(err)
	}
	p := penProfile{Depths: depthSelection{Count: 1}}
	withStoredCalibration(t, func(a *appState, _ *ui.Tester) {
		if err := a.savePen("新增", penColor{"绿", "#008000"}, p); err != nil {
			t.Fatal(err)
		}
	})
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		if a.pressureProblem() != reselectPressure {
			t.Fatal("unrelated palette save authorized damaged pressure")
		}
		if err := a.savePen("保存修改", initialColors[0], p); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if a.pressureProblem() != "" {
			t.Fatal("explicit pressure selection did not repair default", a.pressureProblem())
		}
		setTestPens(a)
		a.preview.Set(plotPreview{Config: a.plotConfig(), Paths: [][]point{{{10, 10}, {20, 20}}}, PenIndices: []int{1}})
		if !strings.Contains(a.outputCalibrationProblem(), reselectPressure) {
			t.Fatal("repairing the default silently repaired another pen")
		}
	})
}

func TestPenDamagedLibraryBlocksFallbackOutput(t *testing.T) {
	settings, _ := calibrationStorePaths(t)
	if err := saveAppSettings(defaultAppSettings()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(settings), "colors.json")
	if err := os.WriteFile(path, []byte(`[{`), 0600); err != nil {
		t.Fatal(err)
	}
	withStoredCalibration(t, func(a *appState, _ *ui.Tester) {
		for _, multi := range []bool{false, true} {
			if multi {
				setTestPens(a)
			}
			v := plotPreview{Config: a.plotConfig(), Paths: [][]point{{{10, 10}, {20, 20}}}}
			if multi {
				v.PenIndices = []int{1}
			}
			a.preview.Set(v)
			if _, err := a.currentJob(); err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("temporary fallback pen reached output: %v", err)
			}
		}
	})
}

func TestAppSettingsMigrateRemovedModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	for _, tc := range []struct {
		mode string
		want traceMode
	}{
		{"动漫 · 色块分层轮廓", modeAnimeLineHatch},
		{"现实 · 流场线条画", modeRealisticSketch},
		{"realistic-sketch", modeRealisticSketch},
		{"动漫 · XDoG 单线线稿", modeAnimeXDoG},
	} {
		data := `{"mode":"` + tc.mode + `","contour_levels":5,"flow_spacing":0.9,"hatch_angle":-30,"pen_down_z":90,"pen_up_z":94}`
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readAppSettingsFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if selectedMode(got.Mode) != tc.want || got.HatchAngle != -30 || got.PenDownZ != 90 || got.LiftOffset != .5 {
			t.Fatalf("migration from %q lost settings: %+v", tc.mode, got)
		}
	}
}

func TestAppSettingsCapsLegacyFeedValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"draw_feed":8000,"travel_feed":12000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readAppSettingsFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.DrawFeed != maxDrawFeed || got.TravelFeed != maxTravelFeed ||
		got.ArcTolerance != defaultArcToleranceMM || got.HatchInsetMultiplier != defaultHatchInsetMultiplier {
		t.Fatalf("legacy values = feeds %v/%v, arc tolerance %v, hatch inset multiplier %v",
			got.DrawFeed, got.TravelFeed, got.ArcTolerance, got.HatchInsetMultiplier)
	}
}

func TestAppSettingsMissingFileUsesDefaultsAndRejectsInvalidValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	got, err := readAppSettingsFile(path)
	if err != nil || !got.ProtectBW || got != defaultAppSettings() {
		t.Fatalf("missing settings = %+v, %v", got, err)
	}
	if err := os.WriteFile(path, []byte(`{"brightness":101}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAppSettingsFile(path); err == nil {
		t.Fatal("invalid saved settings were accepted")
	}
}

func TestAppSettingsProtectBW(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"brightness":20}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readAppSettingsFile(path)
	if err != nil || got.ProtectBW {
		t.Fatal("legacy tone changed", err)
	}
	for _, on := range []bool{true, false} {
		got.ProtectBW = on
		if err := writeAppSettingsFile(path, got); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), `"protect_bw"`) {
			t.Fatal("missing explicit protection", err)
		}
		got, err = readAppSettingsFile(path)
		if err != nil || got.ProtectBW != on {
			t.Fatal("protection round trip", on, err)
		}
	}
}

func TestSettingsHatchSpacingMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	for _, tc := range []struct {
		data string
		want float64
	}{
		{`{"hatch_spacing":1.25}`, 5},
		{`{"hatch_spacing":4,"hatch_max_spacing":0}`, 16},
		{`{"hatch_spacing":0.2,"hatch_max_spacing":0.2}`, .2},
		{`{"hatch_spacing":2,"hatch_max_spacing":1.95}`, 0},
		{`{"hatch_max_spacing":-1}`, 0},
		{`{"hatch_max_spacing":16.05}`, 0},
	} {
		if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readAppSettingsFile(path)
		if (err != nil) != (tc.want == 0) || err == nil && got.HatchMaxSpacing != tc.want {
			t.Fatalf("%s: max spacing = %g, err = %v", tc.data, got.HatchMaxSpacing, err)
		}
	}
}

func TestAppSettingsRejectsHatchInsetMultiplierOutsideRange(t *testing.T) {
	for _, value := range []float64{minHatchInsetMultiplier - .01, maxHatchInsetMultiplier + .01} {
		settings := defaultAppSettings()
		settings.HatchInsetMultiplier = value
		if err := settings.validate(); err == nil {
			t.Fatalf("accepted hatch inset multiplier %v", value)
		}
	}
}

func TestAppSettingsRejectsFeedValuesAboveLimits(t *testing.T) {
	settings := defaultAppSettings()
	settings.DrawFeed = maxDrawFeed + 1
	if err := settings.validate(); err == nil {
		t.Fatal("drawing feed above 5000 mm/min accepted")
	}
	settings = defaultAppSettings()
	settings.TravelFeed = maxTravelFeed + 1
	if err := settings.validate(); err == nil {
		t.Fatal("travel feed above 10000 mm/min accepted")
	}
}

func TestAppSettingsRestoreIntoSignals(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("APPDATA", configDir)
	t.Setenv("XDG_CONFIG_HOME", configDir)
	want := defaultAppSettings()
	want.Mode = traceModeOptions[1].Label
	want.Brightness = -30
	want.ProtectBW = false
	want.ByRegion, want.ProtectText = true, true
	want.OriginalResolution = true
	want.RegionAngle, want.StrokeStyle = "按灰度", "居中单线"
	want.Denoise = 2
	want.ArcTolerance = 0.12
	want.HatchSpacing, want.HatchMaxSpacing = .65, 2.85
	want.HatchInsetMultiplier = 1.5
	want.PenDownZ = 89.5
	want.LiftOffset = .325
	path, err := userAppFilePath("settings.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeAppSettingsFile(path, want); err != nil {
		t.Fatal(err)
	}

	var state *appState
	tt := ui.NewTester(func() {
		state = newAppState(ui.Current())
		ui.Text("settings restored")
	}, 320, 100)
	t.Cleanup(func() {
		tt.Close()
		if state != nil {
			state.closeLife()
		}
	})
	tt.Frame()
	if !state.originalResolution.Peek() || !state.settingsSnapshot().OriginalResolution {
		t.Fatal("original resolution not restored")
	}
	if state.protectBW.Peek() || state.settingsSnapshot().ProtectBW {
		t.Fatal("restored protection")
	}
	state.protectBW.Set(true)
	if !state.settingsSnapshot().ProtectBW {
		t.Fatal("missing protection in snapshot")
	}
	if state.mode.Peek() != want.Mode || state.brightness.Peek() != want.Brightness ||
		state.byRegion.Peek() != want.ByRegion || state.protectText.Peek() != want.ProtectText ||
		state.regionAngle.Peek() != want.RegionAngle || state.strokeStyle.Peek() != want.StrokeStyle ||
		state.denoise.Peek() != want.Denoise || state.arcTolerance.Peek() != want.ArcTolerance ||
		state.hatchSpacing.Peek() != want.HatchSpacing || state.hatchMaxSpacing.Peek() != want.HatchMaxSpacing ||
		state.hatchInsetMultiplier.Peek() != want.HatchInsetMultiplier ||
		state.penDownZ.Peek() != want.PenDownZ || state.liftOffset.Peek() != want.LiftOffset || state.penUpZ.Peek() != 89.825 {
		t.Fatalf("restored values: mode=%q brightness=%v denoise=%v arc-tolerance=%v hatch-inset=%v pen-down=%v pen-up=%v",
			state.mode.Peek(), state.brightness.Peek(), state.denoise.Peek(), state.arcTolerance.Peek(),
			state.hatchInsetMultiplier.Peek(), state.penDownZ.Peek(), state.penUpZ.Peek())
	}
}

func calibrationStorePaths(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	path, err := userAppFilePath("settings.json")
	if err != nil {
		t.Fatal(err)
	}
	return path, filepath.Join(filepath.Dir(path), "calibration.json")
}

func withStoredCalibration(t *testing.T, check func(*appState, *ui.Tester)) {
	t.Helper()
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		pressureControls(a)
	}, 420, 650)
	defer tt.Close()
	defer a.closeLife()
	tt.Frame()
	check(a, tt)
}

func legacyLiftMap() levelMap {
	return levelMap{X: 5, Y: 5, W: 246, H: 246, Counts: contactTestMap().Counts}
}

func TestCalibrationLegacyLift(t *testing.T) {
	const warning = "落笔 Z 由旧抬笔高度估算，未实测；请先核对纸笔高度"
	for _, tc := range []struct {
		name     string
		up, want float64
		slope    bool
	}{
		{"flat", 2.1, 1.6, false},
		{"extrapolated", 2.1, 1.4975, true},
		{"zero", .5, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings, _ := calibrationStorePaths(t)
			m := legacyLiftMap()
			if !tc.slope {
				for i := range m.Counts {
					m.Counts[i] = 9
				}
			}
			if err := writeSettingsData(settings, map[string]any{
				"drawing_level": m, "pen_up_z": tc.up, "pen_down_z": -7, "brightness": "obsolete",
			}); err != nil {
				t.Fatal(err)
			}
			withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
				base := a.centerContactZ.Peek()
				if a.level.Peek() != m || a.appliedDepths.Peek() != (depthSelection{Count: 1}) ||
					math.Abs(base-tc.want) > 1e-12 || a.penDownZ.Peek() != base || a.contactDraft.Peek() != base ||
					a.penUpZ.Peek() != tc.up || !a.relativeOnly.Peek() || !a.estimatedContact.Peek() || !tt.HasText(warning) {
					t.Fatalf("legacy lift: base %g, settings %+v, notices %v", base, a.settingsSnapshot(), tt.Texts())
				}
				if a.busy.Peek() || a.homed.Peek() || a.machineZ.Peek() != 0 || a.penHeightsConfirmed.Peek() {
					t.Fatal("migration started motion or confirmed pen heights")
				}
				a.machineX.Set(251)
				a.machineY.Set(128)
				if got := a.trialZ(); math.Abs(tc.up-got-.5) > 1e-12 {
					t.Fatalf("extrapolated Z %g lacks expected clearance below %g", got, tc.up)
				}
				a.liftOffset.Set(.2)
				a.penHeightsConfirmed.Set(true)
				tt.Frame()
				if err := saveAppSettings(a.settingsSnapshot()); err != nil {
					t.Fatal(err)
				}
			})
			withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
				base := a.centerContactZ.Peek()
				if math.Abs(base-tc.want) > 1e-12 || math.Abs(a.penUpZ.Peek()-(tc.up-.3)) > 1e-12 || !tt.HasText(warning) || a.penHeightsConfirmed.Peek() {
					t.Fatalf("re-estimated after restart: %g, up %g", base, a.penUpZ.Peek())
				}
				if tc.slope {
					d := depthSelection{Count: 1, Ticks: [4]int{3}}
					a.depths.Set(d)
					a.applyCalibration()
					tt.Frame()
					if a.appliedDepths.Peek() != d || !a.estimatedContact.Peek() || a.centerContactZ.Peek() != base {
						t.Fatal("depth-only change lost the estimated baseline")
					}
				}
				a.applyContactBase(base)
				tt.Frame()
				c, err := loadCalibration()
				if err != nil || c.CenterContactZ == nil || *c.CenterContactZ != base || c.Level != m ||
					c.Estimated || !c.RelativeOnly || a.estimatedContact.Peek() || tt.HasText(warning) {
					t.Fatalf("manual confirmation lost the map or kept the estimate: %+v %v", c, err)
				}
			})
		})
	}
}

func TestCalibrationLegacyLiftUnsafe(t *testing.T) {
	m := legacyLiftMap()
	for _, tc := range []struct {
		name string
		up   any
	}{
		{"missing", nil}, {"null", nil}, {"text", "2.1"}, {"too low", .49},
		{"negative extrapolation", .7}, {"above 90", 90.55}, {"final lift", 237},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings, _ := calibrationStorePaths(t)
			raw := map[string]any{"drawing_level": m, "pen_down_z": 1.6}
			if tc.name != "missing" {
				raw["pen_up_z"] = tc.up
			}
			if err := writeSettingsData(settings, raw); err != nil {
				t.Fatal(err)
			}
			c, err := loadCalibration()
			if err != nil || c.Level != m || c.CenterContactZ != nil || c.Estimated || !c.RelativeOnly || c.Depths.Count != 0 {
				t.Fatalf("unsafe estimate: %+v %v", c, err)
			}
			if tc.name != "missing" {
				return
			}
			withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
				a.preview.Set(deviceTestPreview())
				if !a.levelActive() || a.centerContactZ.Peek() >= 0 || a.calibrationLoadError.Peek() != "" ||
					a.pressureProblem() == "" || a.plotUnavailableReason() == "" {
					t.Fatal("missing contact did not block output with map retained")
				}
				a.applyContactBase(1.25)
				tt.Frame()
				d := depthSelection{Count: 1}
				if a.penDownZ.Peek() != 1.25 || a.appliedDepths.Peek() != d || a.depths.Peek() != d ||
					a.level.Peek() != m || !a.relativeOnly.Peek() || a.pressureProblem() != "" {
					t.Fatal("manual entry did not recover the relative map")
				}
			})
		})
	}
}

func TestCalibrationLegacyDepths(t *testing.T) {
	settings, _ := calibrationStorePaths(t)
	m := legacyLiftMap()
	d := depthSelection{Count: 2, Ticks: [4]int{20, 5}}
	if err := writeSettingsData(settings, map[string]any{
		"drawing_level": m, "pressure_depths": d, "pen_down_z": 3, "pen_up_z": 5,
	}); err != nil {
		t.Fatal(err)
	}
	// Even though BaseZ is zero and the extrapolated minimum is negative,
	// depths identify an absolute map. Validate actual paths at output time.
	c, err := loadCalibration()
	if err != nil || c.CenterContactZ == nil || math.Abs(*c.CenterContactZ-.2) > 1e-12 ||
		c.Estimated || c.RelativeOnly || c.Level != m || c.Depths != d {
		t.Fatalf("absolute scan was reinterpreted: %+v %v", c, err)
	}
	s := defaultAppSettings()
	c.restore(&s.penSettings)
	if math.Abs(s.PenDownZ-.1) > 1e-12 || math.Abs(s.Pressure.ExtraZ[0]-.175) > 1e-12 {
		t.Fatalf("incorrect pressure: %+v", s)
	}
}

func TestCalibrationDamagedPressure(t *testing.T) {
	m := contactTestMap()
	d := depthSelection{Count: 2, Ticks: [4]int{20, 5}}
	for _, tc := range []struct {
		name   string
		legacy bool
		depths any
		base   any
	}{
		{"legacy type", true, "unknown", nil},
		{"legacy order", true, depthSelection{Count: 2, Ticks: [4]int{5, 20}}, nil},
		{"bad count", false, depthSelection{Count: 5}, 1.35},
		{"bad ticks", false, map[string]any{"Count": 2, "Ticks": []int{20}}, 1.35},
		{"null depth", true, map[string]any{"Count": 1, "Ticks": []any{nil}}, nil},
		{"missing contact", false, d, nil},
		{"bad contact", false, d, "unknown"},
		{"negative down", false, d, .05},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings, path := calibrationStorePaths(t)
			if tc.legacy {
				path = settings
			}
			if err := writeSettingsData(path, map[string]any{
				"drawing_level": m, "pressure_depths": tc.depths, "center_contact_z": tc.base, "pen_up_z": 2.1,
			}); err != nil {
				t.Fatal(err)
			}
			want := depthSelection{}
			if tc.depths == d {
				want = d
			}
			for range 2 {
				c, err := loadCalibration()
				if err != nil || c.Level != m || c.CenterContactZ != nil || c.Estimated || c.Depths != want {
					t.Fatalf("bad pressure discarded the map or enabled output: %+v %v", c, err)
				}
			}
		})
	}
}

func TestCalibrationRestart(t *testing.T) {
	settings, path := calibrationStorePaths(t)
	m := contactTestMap()
	d := depthSelection{Count: 2, Ticks: [4]int{20, 5}}
	legacy := map[string]any{"drawing_level": m, "pressure_depths": d, "mode": "obsolete", "pen_down_z": 10}
	if err := writeSettingsData(settings, legacy); err != nil {
		t.Fatal(err)
	}
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		if a.level.Peek() != m || a.appliedDepths.Peek() != d || math.Abs(a.centerContactZ.Peek()-1.2) > 1e-12 ||
			a.pressureGray[1].Peek() != 128 || a.pressureCount.Peek() != 2 {
			t.Fatalf("invalid ordinary options prevented migration: %+v", a.settingsSnapshot())
		}
		a.applyContactBase(1.35)
		tt.Frame()
		a.pressureGray[1].Set(101)
		a.liftOffset.Set(.1)
		draft := m
		draft.BaseZ = 3
		a.rememberLevel(draft)
		tt.Frame()
		if err := saveAppSettings(a.settingsSnapshot()); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(settings)
		if err != nil || strings.Contains(string(data), "drawing_level") || strings.Contains(string(data), "pressure_depths") || strings.Contains(string(data), "pen_up_z") {
			t.Fatalf("ordinary settings still contain calibration: %s %v", data, err)
		}
	})
	t.Chdir(t.TempDir())
	for _, corrupt := range []bool{false, true} {
		if corrupt {
			if err := os.WriteFile(settings, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
			if a.level.Peek() != m || a.lastLevel.Peek() != m || a.depths.Peek() != d || a.appliedDepths.Peek() != d ||
				a.centerContactZ.Peek() != 1.35 || a.penDownZ.Peek() != 1.25 || math.Abs(a.extraZ[0].Peek()-1.325) > 1e-12 {
				t.Fatalf("lost calibration after restart, corrupt=%v: %+v", corrupt, a.settingsSnapshot())
			}
			if !corrupt && (a.pressureGray[1].Peek() != 101 || a.penUpZ.Peek() != 1.579) || corrupt && a.penUpZ.Peek() != 1.979 {
				t.Fatal("restore did not apply the offset above the highest contact", a.penUpZ.Peek())
			}
			line := []point{{176, 128}, {176, 129}}
			cfg := a.plotConfig()
			job := plotJob{Config: cfg, Paths: [][]point{line, line}, PathZ: []float64{cfg.PenDownZ, cfg.pressureZ(1)}}
			a.levelJob(&job)
			var out strings.Builder
			if err := writeGCode(&out, job); err != nil || !strings.Contains(out.String(), "G1 Z1.300 ") ||
				!strings.Contains(out.String(), "G1 Z1.375 ") {
				t.Fatalf("wrong compensated output after restart: %s %v", out.String(), err)
			}
			if corrupt {
				a.clearCalibration()
			}
		})
	}
	if err := writeSettingsData(settings, legacy); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
			if a.levelActive() || a.centerContactZ.Peek() >= 0 || a.calibrationLoadError.Peek() != "" {
				t.Fatalf("cleared map revived from legacy settings despite %s", path)
			}
		})
	}
}

func TestCalibrationAbsent(t *testing.T) {
	settings, path := calibrationStorePaths(t)
	for _, ordinary := range []bool{false, true} {
		if ordinary {
			if err := writeAppSettingsFile(settings, defaultAppSettings()); err != nil {
				t.Fatal(err)
			}
		}
		if c, err := loadCalibration(); err != nil || c != (savedCalibration{}) {
			t.Fatalf("unexpected calibration: %+v %v", c, err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created an empty calibration file: %v", err)
		}
	}
}

func TestCalibrationReadFailure(t *testing.T) {
	m := contactTestMap()
	conflict, err := json.Marshal(savedCalibration{Level: m, Cleared: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, data string
		legacy     bool
	}{
		{"invalid legacy", `{"drawing_level":{"X":1}}`, true},
		{"broken legacy", `{"drawing_level":`, true},
		{"empty", `{}`, false},
		{"damaged", `{`, false},
		{"too large", strings.Repeat(" ", maxAppSettingsSize) + `{}`, false},
		{"bad frame", `{"drawing_level":{"W":1}}`, false},
		{"conflict", string(conflict), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings, path := calibrationStorePaths(t)
			if err := writeSettingsData(settings, map[string]any{"drawing_level": m, "pen_up_z": 2.1}); err != nil {
				t.Fatal(err)
			}
			if tc.legacy {
				path = settings
			}
			if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := loadCalibration()
			if err == nil || !strings.Contains(err.Error(), path) || c != (savedCalibration{}) {
				t.Fatalf("failed load returned %+v %v", c, err)
			}
			if tc.name != "damaged" && tc.name != "broken legacy" {
				return
			}
			withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
				a.preview.Set(deviceTestPreview())
				if !strings.Contains(a.calibrationLoadError.Peek(), path) || a.plotUnavailableReason() == "" || a.levelActive() {
					t.Fatal("calibration read failure allowed unlevelled export")
				}
			})
			before, err := os.ReadFile(settings)
			if err != nil {
				t.Fatal(err)
			}
			tt := ui.NewTester(view, 1420, 900)
			defer tt.Close()
			tt.Frame()
			if err := tt.Click("黑白反色"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if data, err := os.ReadFile(settings); err != nil || string(data) != string(before) {
				t.Fatalf("settings change destroyed the original settings: %v", err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != tc.data {
				t.Fatalf("automatic save replaced damaged source: %s %v", data, err)
			}
		})
	}
}

func TestCalibrationWriteFailure(t *testing.T) {
	settings, path := calibrationStorePaths(t)
	m := contactTestMap()
	d := depthSelection{Count: 2, Ticks: [4]int{20, 5}}
	if err := writeSettingsData(settings, map[string]any{"drawing_level": m, "pressure_depths": d}); err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	// A directory at the destination blocks atomic replacement on all platforms.
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if c, err := migrateCalibration(settings); err == nil || c != (savedCalibration{}) || !strings.Contains(err.Error(), path) {
		t.Fatalf("migration succeeded without a durable copy: %+v %v", c, err)
	}
	if data, err := os.ReadFile(settings); err != nil || string(data) != string(source) {
		t.Fatalf("failed migration changed the source: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	withStoredCalibration(t, func(a *appState, tt *ui.Tester) {
		if a.level.Peek() != m {
			t.Fatal("could not migrate after fixing destination")
		}
		original := path + ".original"
		if err := os.Rename(path, original); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		a.penHeightsConfirmed.Set(true)
		a.depths.Set(depthSelection{Count: 1})
		before := a.settingsSnapshot()
		for _, apply := range []func(){func() { a.applyContactBase(1.35) }, a.applyCalibration, a.clearCalibration} {
			a.errorText.Set("")
			apply()
			tt.Frame()
			if !strings.Contains(a.errorText.Peek(), "保存校准数据失败：") || a.settingsSnapshot() != before ||
				a.level.Peek() != m || a.appliedDepths.Peek() != d || !a.penHeightsConfirmed.Peek() ||
				math.Abs(a.centerContactZ.Peek()-1.2) > 1e-12 {
				t.Fatalf("failed save changed applied calibration: %+v %s", a.settingsSnapshot(), a.errorText.Peek())
			}
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(original, path); err != nil {
			t.Fatal(err)
		}
	})
	if err := saveCalibration(savedCalibration{Level: m, Cleared: true}); err == nil {
		t.Fatal("invalid save replaced calibration")
	}
	if c, err := loadCalibration(); err != nil || c.Level != m || c.Depths != d {
		t.Fatalf("original map lost: %+v %v", c, err)
	}
}
