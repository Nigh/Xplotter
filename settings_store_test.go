package main

import (
	"os"
	"path/filepath"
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
	want.PenUpZ = 94
	want.OutlineFirst = true
	want.Adaptive = true
	want.ContourPasses = 3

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
		if selectedMode(got.Mode) != tc.want || got.HatchAngle != -30 || got.PenDownZ != 90 || got.PenUpZ != 94 {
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
	if err != nil || got != defaultAppSettings() {
		t.Fatalf("missing settings = %+v, %v", got, err)
	}
	if err := os.WriteFile(path, []byte(`{"brightness":101}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAppSettingsFile(path); err == nil {
		t.Fatal("invalid saved settings were accepted")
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
	want.ByRegion, want.ProtectText = true, true
	want.RegionAngle, want.StrokeStyle = "按灰度", "居中单线"
	want.Denoise = 2
	want.ArcTolerance = 0.12
	want.HatchSpacing, want.HatchMaxSpacing = .65, 2.85
	want.HatchInsetMultiplier = 1.5
	want.PenDownZ = 89.5
	want.PenUpZ = 94.5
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
	if state.mode.Peek() != want.Mode || state.brightness.Peek() != want.Brightness ||
		state.byRegion.Peek() != want.ByRegion || state.protectText.Peek() != want.ProtectText ||
		state.regionAngle.Peek() != want.RegionAngle || state.strokeStyle.Peek() != want.StrokeStyle ||
		state.denoise.Peek() != want.Denoise || state.arcTolerance.Peek() != want.ArcTolerance ||
		state.hatchSpacing.Peek() != want.HatchSpacing || state.hatchMaxSpacing.Peek() != want.HatchMaxSpacing ||
		state.hatchInsetMultiplier.Peek() != want.HatchInsetMultiplier ||
		state.penDownZ.Peek() != want.PenDownZ || state.penUpZ.Peek() != want.PenUpZ {
		t.Fatalf("restored values: mode=%q brightness=%v denoise=%v arc-tolerance=%v hatch-inset=%v pen-down=%v pen-up=%v",
			state.mode.Peek(), state.brightness.Peek(), state.denoise.Peek(), state.arcTolerance.Peek(),
			state.hatchInsetMultiplier.Peek(), state.penDownZ.Peek(), state.penUpZ.Peek())
	}
}
