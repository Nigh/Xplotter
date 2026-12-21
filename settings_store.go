package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

const maxAppSettingsSize = 16 * 1024

var errLegacyLevel = errors.New("旧调平数据缺少起始 Z，已停用，请重新校准笔压")

type appSettings struct {
	ScanOffset           float64         `json:"scan_offset"`
	ZResolution          float64         `json:"z_resolution"`
	Level                levelMap        `json:"drawing_level"`
	Depths               depthSelection  `json:"pressure_depths"`
	Adaptive             bool            `json:"adaptive_pressure"`
	ContourPasses        int             `json:"contour_passes"`
	StrokeStyle          string          `json:"stroke_style"`
	RegionAngle          string          `json:"region_angle"`
	ProtectText          bool            `json:"protect_text"`
	ByRegion             bool            `json:"by_region"`
	Mode                 string          `json:"mode"`
	RotateSteps          int             `json:"rotate_steps"`
	Brightness           float64         `json:"brightness"`
	Contrast             float64         `json:"contrast"`
	Gamma                float64         `json:"gamma"`
	Denoise              float64         `json:"denoise"`
	Sharpen              float64         `json:"sharpen"`
	Invert               bool            `json:"invert"`
	Hatch                bool            `json:"hatch"`
	CrossHatch           bool            `json:"cross_hatch"`
	HatchSpacing         float64         `json:"hatch_spacing"`
	HatchMaxSpacing      float64         `json:"hatch_max_spacing"`
	HatchAngle           float64         `json:"hatch_angle"`
	HatchInsetMultiplier float64         `json:"hatch_inset_multiplier"`
	EdgeThreshold        float64         `json:"edge_threshold"`
	WhiteThreshold       float64         `json:"white_threshold"`
	VectorTolerance      float64         `json:"vector_tolerance"`
	ArcTolerance         float64         `json:"arc_tolerance_mm"`
	PenWidth             float64         `json:"pen_width"`
	MinStroke            float64         `json:"min_stroke"`
	PenDownZ             float64         `json:"pen_down_z"`
	Pressure             pressureProfile `json:"pressure"`
	PenUpZ               float64         `json:"pen_up_z"`
	DrawFeed             float64         `json:"draw_feed"`
	TravelFeed           float64         `json:"travel_feed"`
	OutlineFirst         bool            `json:"outline_first"`
}

func defaultAppSettings() appSettings {
	pre := defaultPreprocessOptions()
	return appSettings{
		ScanOffset: .2, ZResolution: .025,
		Mode: traceModeOptions[0].Label, Contrast: pre.Contrast, Gamma: pre.Gamma,
		StrokeStyle: strokeStyles[0], RegionAngle: regionAngles[0],
		ContourPasses: 1,
		Denoise:       pre.Denoise, Sharpen: pre.Sharpen, RotateSteps: pre.RotateSteps,
		VectorTolerance: .08, PenWidth: .35, MinStroke: defaultMinStrokeMM,
		HatchSpacing: .8, HatchMaxSpacing: 3.2, HatchAngle: 45, HatchInsetMultiplier: defaultHatchInsetMultiplier,
		EdgeThreshold: 80, WhiteThreshold: 242,
		ArcTolerance: defaultArcToleranceMM,
		Pressure:     pressureProfile{pressureTones: pressureTones{Count: 1, Gray: [4]int{0, 64, 128, 192}}},
		PenUpZ:       4, DrawFeed: 1200, TravelFeed: 3000,
	}
}

func (s appSettings) validate() error {
	if !inSettingsRange(s.ScanOffset, 0, 1) || !inSettingsRange(s.ZResolution, .005, .1) {
		return errors.New("试画偏移或 Z 分辨率无效")
	}
	if s.Level != (levelMap{}) && !s.Level.valid() {
		return errors.New("调平数据无效")
	}
	if s.Level.W != 0 {
		z, err := s.Depths.heights(s.Level)
		if err != nil || s.Depths.Count != s.Pressure.Count || s.PenDownZ != z[0] {
			return errors.New("校准笔压与触纸高度不一致")
		}
		for i := 1; i < s.Depths.Count; i++ {
			if s.Pressure.ExtraZ[i-1] != z[i] {
				return errors.New("校准档位高度不一致")
			}
		}
	} else if s.Depths != (depthSelection{}) {
		return errors.New("缺少笔压校准数据")
	}
	modeOK := false
	for _, option := range traceModeOptions {
		if s.Mode == option.Label {
			modeOK = true
			break
		}
	}
	if !slices.Contains(strokeStyles, s.StrokeStyle) || !slices.Contains(regionAngles, s.RegionAngle) ||
		s.ContourPasses < 1 || s.ContourPasses > 3 ||
		!modeOK || s.RotateSteps < 0 || s.RotateSteps > 3 ||
		!inSettingsRange(s.Brightness, -100, 100) || !inSettingsRange(s.Contrast, .3, 3) ||
		!inSettingsRange(s.Gamma, .3, 3) || !inSettingsRange(s.Denoise, 0, 3) ||
		!inSettingsRange(s.Sharpen, 0, 2) || !inSettingsRange(s.HatchSpacing, minHatchSpacing, maxDenseSpacing) ||
		!inSettingsRange(s.HatchMaxSpacing, s.HatchSpacing, maxHatchSpacing) ||
		!inSettingsRange(s.HatchAngle, -90, 90) ||
		!inSettingsRange(s.HatchInsetMultiplier, minHatchInsetMultiplier, maxHatchInsetMultiplier) ||
		!inSettingsRange(s.EdgeThreshold, 10, 240) ||
		!inSettingsRange(s.WhiteThreshold, 140, 255) || !inSettingsRange(s.VectorTolerance, 0, .5) ||
		!inSettingsRange(s.ArcTolerance, minArcToleranceMM, maxArcToleranceMM) ||
		!inSettingsRange(s.PenWidth, .1, 2) || !inSettingsRange(s.MinStroke, 0, 5) ||
		!inSettingsRange(s.PenDownZ, 0, 256) || !inSettingsRange(s.PenUpZ, 0, 256) ||
		!inSettingsRange(s.DrawFeed, 60, maxDrawFeed) || !inSettingsRange(s.TravelFeed, 60, maxTravelFeed) {
		return errors.New("saved app settings contain invalid values")
	}
	return s.Pressure.validate(s.PenDownZ, 256)
}

func inSettingsRange(v, min, max float64) bool {
	return finite(v) && v >= min && v <= max
}

func (a *appState) settingsSnapshot() appSettings {
	return appSettings{
		Level: a.level.Get(), Depths: a.appliedDepths.Get(),
		ScanOffset: a.contactOffset.Get(), ZResolution: a.zResolution.Get(),
		Mode: a.mode.Get(), RotateSteps: a.rotateSteps.Get(),
		StrokeStyle: a.strokeStyle.Get(), RegionAngle: a.regionAngle.Get(), ProtectText: a.protectText.Get(), ByRegion: a.byRegion.Get(),
		ContourPasses: int(a.contourPasses.Get()),
		Brightness:    a.brightness.Get(), Contrast: a.contrast.Get(), Gamma: a.gamma.Get(),
		Denoise: a.denoise.Get(), Sharpen: a.sharpen.Get(), Invert: a.invert.Get(),
		Hatch: a.hatch.Get(), CrossHatch: a.crossHatch.Get(),
		HatchSpacing: a.hatchSpacing.Get(), HatchMaxSpacing: a.hatchMaxSpacing.Get(), HatchAngle: a.hatchAngle.Get(),
		HatchInsetMultiplier: a.hatchInsetMultiplier.Get(),
		EdgeThreshold:        a.edgeThreshold.Get(), WhiteThreshold: a.whiteThreshold.Get(),
		VectorTolerance: a.vectorTolerance.Get(), ArcTolerance: a.arcTolerance.Get(),
		PenWidth: a.penWidth.Get(), MinStroke: a.minStroke.Get(),
		PenDownZ: a.penDownZ.Get(), PenUpZ: a.penUpZ.Get(),
		DrawFeed: a.drawFeed.Get(), TravelFeed: a.travelFeed.Get(),
		Adaptive: a.adaptivePressure.Get(),
		Pressure: a.pressureSettings(), OutlineFirst: a.outlineFirst.Get(),
	}
}

func loadAppSettings() (appSettings, error) {
	path, err := userAppFilePath("settings.json")
	if err != nil {
		return defaultAppSettings(), err
	}
	return readAppSettingsFile(path)
}

func saveAppSettings(settings appSettings) error {
	path, err := userAppFilePath("settings.json")
	if err != nil {
		return err
	}
	return writeAppSettingsFile(path, settings)
}

func readAppSettingsFile(path string) (appSettings, error) {
	settings := defaultAppSettings()
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return settings, fmt.Errorf("open app settings: %w", err)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxAppSettingsSize+1))
	if err != nil {
		return settings, fmt.Errorf("read app settings: %w", err)
	}
	if len(data) > maxAppSettingsSize {
		return settings, errors.New("app settings exceed size limit")
	}
	settings.HatchMaxSpacing = 0
	if err := json.Unmarshal(data, &settings); err != nil {
		return settings, fmt.Errorf("decode app settings: %w", err)
	}
	if settings.HatchMaxSpacing == 0 {
		settings.HatchMaxSpacing = 4 * settings.HatchSpacing
	}
	// Older automatic profiles included white as the lightest pen pressure.
	t := &settings.Pressure.pressureTones
	if t.Count >= 1 && t.Count <= len(t.Gray) {
		auto := t.Count > 1
		for i := 0; auto && i < t.Count; i++ {
			auto = t.Gray[i] == (255*i+(t.Count-1)/2)/(t.Count-1)
		}
		for i, g := range t.Gray {
			if auto && i < t.Count {
				t.Gray[i] = int(pressureGrayAt(i, t.Count))
			} else if g == 255 {
				t.Gray[i] = 254
			}
		}
	}
	// Older versions saved the display label rather than a stable mode ID.
	switch settings.Mode {
	case "动漫 · 色块分层轮廓", "anime-cel-contours":
		settings.Mode = string(modeAnimeLineHatch)
	case "现实 · 流场线条画", "realistic-flow":
		settings.Mode = string(modeRealisticSketch)
	}
	for _, option := range traceModeOptions {
		if settings.Mode == string(option.Mode) {
			settings.Mode = option.Label
			break
		}
	}
	// Old relative maps did not record the ladder's base Z. Never infer it
	// from a pressure circle: that would silently change contact depth.
	if settings.Level.W != 0 && settings.Depths.Count == 0 && settings.Level.valid() {
		settings.Level = levelMap{}
		if err := settings.validate(); err != nil {
			return defaultAppSettings(), err
		}
		return settings, errLegacyLevel
	}
	settings.DrawFeed = min(settings.DrawFeed, maxDrawFeed)
	settings.TravelFeed = min(settings.TravelFeed, maxTravelFeed)
	if err := settings.validate(); err != nil {
		return defaultAppSettings(), err
	}
	return settings, nil
}

func writeAppSettingsFile(path string, settings appSettings) error {
	if err := settings.validate(); err != nil {
		return err
	}
	settings.Mode = string(selectedMode(settings.Mode))
	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("encode app settings: %w", err)
	}
	if len(data) > maxAppSettingsSize {
		return errors.New("app settings exceed size limit")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create app settings directory: %w", err)
	}
	if err := writeFileAtomic(path, data); err != nil {
		return fmt.Errorf("save app settings: %w", err)
	}
	return nil
}
