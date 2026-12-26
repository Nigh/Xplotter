package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

const maxAppSettingsSize = 16 * 1024

type savedCalibration struct {
	Level          levelMap       `json:"drawing_level"`
	Depths         depthSelection `json:"pressure_depths"`
	CenterContactZ *float64       `json:"center_contact_z"`
	Cleared        bool           `json:"cleared"`
	Estimated      bool           `json:"estimated,omitempty"`
	RelativeOnly   bool           `json:"relative_only,omitempty"`
	MigratedUp     *float64       `json:"-"` // Original lift on the first startup only.
}

type appSettings struct {
	ScanOffset           float64         `json:"scan_offset"`
	ZResolution          float64         `json:"z_resolution"`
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
	ProtectBW            bool            `json:"protect_bw"`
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
		Denoise:       pre.Denoise, Sharpen: pre.Sharpen, RotateSteps: pre.RotateSteps, ProtectBW: pre.ProtectBW,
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
		ScanOffset: a.contactOffset.Get(), ZResolution: a.zResolution.Get(),
		Mode: a.mode.Get(), RotateSteps: a.rotateSteps.Get(),
		StrokeStyle: a.strokeStyle.Get(), RegionAngle: a.regionAngle.Get(), ProtectText: a.protectText.Get(), ByRegion: a.byRegion.Get(),
		ContourPasses: int(a.contourPasses.Get()),
		Brightness:    a.brightness.Get(), Contrast: a.contrast.Get(), Gamma: a.gamma.Get(),
		Denoise: a.denoise.Get(), Sharpen: a.sharpen.Get(), Invert: a.invert.Get(), ProtectBW: a.protectBW.Get(),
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

func readSettingsData(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxAppSettingsSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxAppSettingsSize {
		return nil, errors.New("app settings exceed size limit")
	}
	return data, nil
}

func readAppSettingsFile(path string) (appSettings, error) {
	settings := defaultAppSettings()
	data, err := readSettingsData(path)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return settings, fmt.Errorf("read app settings: %w", err)
	}
	settings.HatchMaxSpacing = 0
	settings.ProtectBW = false // Preserve the tone curve of profiles saved before protection.
	if err := json.Unmarshal(data, &settings); err != nil {
		return defaultAppSettings(), fmt.Errorf("decode app settings: %w", err)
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
	return writeSettingsData(path, settings)
}

func writeSettingsData(path string, value any) error {
	data, err := json.Marshal(value)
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

// A clear marker is authoritative, just like a map. Only a missing file
// permits migration; an unreadable one must never revive an older map.
func loadCalibration() (savedCalibration, error) {
	path, err := userAppFilePath("calibration.json")
	if err != nil {
		return savedCalibration{}, err
	}
	data, err := readSettingsData(path)
	if errors.Is(err, os.ErrNotExist) {
		return migrateCalibration(filepath.Join(filepath.Dir(path), "settings.json"))
	}
	var c savedCalibration
	if err == nil {
		c, err = decodeCalibration(data, false)
	}
	if err != nil {
		return savedCalibration{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func migrateCalibration(path string) (savedCalibration, error) {
	data, err := readSettingsData(path)
	if errors.Is(err, os.ErrNotExist) {
		return savedCalibration{}, nil
	}
	var c savedCalibration
	if err == nil {
		c, err = decodeCalibration(data, true)
	}
	if err == nil && c.Level.W != 0 {
		err = saveCalibration(c)
	}
	if err != nil {
		return savedCalibration{}, fmt.Errorf("迁移 %s: %w", path, err)
	}
	return c, nil
}

func saveCalibration(c savedCalibration) error {
	path, err := userAppFilePath("calibration.json")
	if err != nil {
		return err
	}
	if c.Cleared {
		if c != (savedCalibration{Cleared: true}) {
			return errors.New("清除标志与校准数据冲突")
		}
	} else {
		if !c.Level.valid() {
			return errors.New("调平数据无效")
		}
		if c.CenterContactZ != nil || c.Depths != (depthSelection{}) {
			base := plotHomeZ
			if c.CenterContactZ != nil {
				base = *c.CenterContactZ
			}
			if _, err := c.Depths.heights(c.Level, base); err != nil {
				return err
			}
		}
	}
	if err := writeSettingsData(path, c); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// Decode the map independently. Bad pressure data makes the contact height
// unknown, not the 25 samples unusable. Never substitute ordinary defaults.
func decodeCalibration(data []byte, legacy bool) (savedCalibration, error) {
	type scanFields struct {
		Level struct {
			levelMap
			Counts []*int
		} `json:"drawing_level"`
		Depths json.RawMessage `json:"pressure_depths"`
		Up     json.RawMessage `json:"pen_up_z"`
	}
	var raw struct {
		scanFields
		CenterContactZ json.RawMessage `json:"center_contact_z"`
		Cleared        bool            `json:"cleared"`
		Estimated      bool            `json:"estimated"`
		RelativeOnly   bool            `json:"relative_only"`
	}
	var target any = &raw
	if legacy {
		target = &raw.scanFields
	}
	if err := json.Unmarshal(data, target); err != nil {
		return savedCalibration{}, err
	}
	m := raw.Level.levelMap
	if len(raw.Level.Counts) != 0 && len(raw.Level.Counts) != len(m.Counts) {
		return savedCalibration{}, errors.New("调平数据须包含 25 组线数")
	}
	for i, count := range raw.Level.Counts {
		if count == nil {
			return savedCalibration{}, errors.New("调平线数无效")
		}
		m.Counts[i] = *count
	}
	if raw.Cleared {
		if m != (levelMap{}) {
			return savedCalibration{}, errors.New("清除标志与调平数据冲突")
		}
		return savedCalibration{Cleared: true}, nil
	}
	if legacy && m == (levelMap{}) {
		return savedCalibration{}, nil
	}
	if !m.valid() || len(raw.Level.Counts) == 0 {
		return savedCalibration{}, errors.New("调平数据无效")
	}

	c := savedCalibration{Level: m, RelativeOnly: raw.RelativeOnly}
	d, ok := decodeDepths(raw.Depths, m)
	if !ok {
		return c, nil
	}
	if legacy && d.Count == 0 {
		c.RelativeOnly = true
		var up *float64
		if json.Unmarshal(raw.Up, &up) == nil && up != nil {
			if z, ok := inferredPenDownZ(m, *up); ok {
				c.Depths.Count = 1
				c.CenterContactZ, c.Estimated, c.MigratedUp = &z, true, up
			}
		}
		return c, nil
	}
	c.Depths = d
	var base *float64
	if legacy {
		z := m.contact(point{plotHomeX, plotHomeY})
		base = &z
	} else if json.Unmarshal(raw.CenterContactZ, &base) != nil || base == nil {
		return c, nil
	}
	if _, err := d.heights(m, *base); err == nil {
		c.CenterContactZ, c.Estimated = base, raw.Estimated
	}
	return c, nil
}

func decodeDepths(data json.RawMessage, m levelMap) (depthSelection, bool) {
	var d depthSelection
	if data == nil {
		return d, true
	}
	// A fixed array would silently fill missing depths with zero.
	var raw struct {
		Count *int
		Ticks []*int
	}
	if json.Unmarshal(data, &raw) != nil || raw.Count == nil || len(raw.Ticks) < *raw.Count || len(raw.Ticks) > len(d.Ticks) {
		return d, false
	}
	d.Count = *raw.Count
	for i, tick := range raw.Ticks {
		if tick == nil {
			return d, false
		}
		d.Ticks[i] = *tick
	}
	if d == (depthSelection{}) {
		return d, true
	}
	// Check the depth selection independently of the possibly missing base.
	_, err := d.heights(m, plotHomeZ)
	return d, err == nil
}

// Match the actual %.3f command, including half-way cases.
func commandZ(z float64) float64 {
	var buf [32]byte
	v, _ := strconv.ParseFloat(string(strconv.AppendFloat(buf[:0], z, 'f', 3, 64)), 64)
	return v
}

func inferredPenDownZ(m levelMap, up float64) (float64, bool) {
	if !m.valid() || !inSettingsRange(up, .5, 256-finalPenLiftMM) {
		return 0, false
	}
	peak := m.peakCorrection()
	z := up - .5 - peak
	if _, err := (depthSelection{Count: 1}).adjustedHeights(m, z); err != nil ||
		!validPenHeights(z+peak, up, 256) || !validPenHeights(commandZ(z+peak), commandZ(up), 256) {
		return 0, false
	}
	return z, true
}

func (c savedCalibration) restore(s *appSettings) {
	if c.CenterContactZ == nil {
		return
	}
	z, err := c.Depths.heights(c.Level, *c.CenterContactZ)
	if err != nil {
		return
	}
	n := c.Depths.Count
	if s.Pressure.Count != n {
		s.Pressure.Count = n
		for i := range n {
			s.Pressure.Gray[i] = int(pressureGrayAt(i, n))
		}
	}
	s.PenDownZ = z[0]
	copy(s.Pressure.ExtraZ[:], z[1:n])
	up := liftAbove(z[n-1] + c.Level.peakCorrection())
	if c.MigratedUp != nil {
		s.PenUpZ = *c.MigratedUp
	} else if !inSettingsRange(s.PenUpZ, up, 256-finalPenLiftMM) {
		s.PenUpZ = up
	}
}
