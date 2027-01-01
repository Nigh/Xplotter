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
	Level               levelMap       `json:"drawing_level"`
	Depths              depthSelection `json:"pressure_depths"`
	DepthKind           penKind        `json:"depth_kind,omitempty"`
	OtherDepths         depthSelection `json:"other_depths"`
	NeedsSelection      bool           `json:"needs_selection,omitempty"`
	OtherNeedsSelection bool           `json:"other_needs_selection,omitempty"`
	CenterContactZ      *float64       `json:"center_contact_z"`
	Cleared             bool           `json:"cleared"`
	Estimated           bool           `json:"estimated,omitempty"`
	RelativeOnly        bool           `json:"relative_only,omitempty"`
}

type penSettings struct {
	PenWidth    float64         `json:"pen_width"`
	PenDownZ    float64         `json:"pen_down_z"`
	Pressure    pressureProfile `json:"pressure"`
	Adaptive    bool            `json:"adaptive_pressure"`
	ZResolution float64         `json:"z_resolution"`
	Strip       pressureStrip   `json:"pressure_strip"`
}

func defaultPenSettings(kind penKind) penSettings {
	p := penSettings{PenWidth: .35, ZResolution: .025,
		Strip:    pressureStrip{Step: .025, Spacing: 2, Lines: 9},
		Pressure: pressureProfile{pressureTones: pressureTones{Count: 1, Gray: [4]int{0, 64, 128, 192}}}}
	if kind == brush {
		p.ZResolution = .1
	}
	return p
}

func (p penSettings) validate(kind penKind) error {
	if kind != gel && kind != brush || p.Pressure.Count > kind.maxLevels() {
		return errors.New("笔型或笔压档数无效")
	}
	if !inSettingsRange(p.PenWidth, .1, 2) || !inSettingsRange(p.ZResolution, .005, .1) ||
		!inSettingsRange(p.PenDownZ, 0, 256) {
		return errors.New("笔宽、笔高或 Z 分辨率无效")
	}
	if err := p.Strip.validate(); err != nil {
		return err
	}
	return p.Pressure.validate(p.PenDownZ, 256)
}

type appSettings struct {
	penSettings
	PenKind              penKind     `json:"pen_kind"`
	OtherPen             penSettings `json:"other_pen"`
	ScanOffset           float64     `json:"scan_offset"`
	LiftOffset           float64     `json:"lift_offset"`
	ContourPasses        int         `json:"contour_passes"`
	StrokeStyle          string      `json:"stroke_style"`
	OriginalResolution   bool        `json:"original_resolution"`
	RegionAngle          string      `json:"region_angle"`
	ProtectText          bool        `json:"protect_text"`
	ByRegion             bool        `json:"by_region"`
	Mode                 string      `json:"mode"`
	RotateSteps          int         `json:"rotate_steps"`
	Brightness           float64     `json:"brightness"`
	Contrast             float64     `json:"contrast"`
	Gamma                float64     `json:"gamma"`
	Denoise              float64     `json:"denoise"`
	Sharpen              float64     `json:"sharpen"`
	Invert               bool        `json:"invert"`
	ProtectBW            bool        `json:"protect_bw"`
	Hatch                bool        `json:"hatch"`
	CrossHatch           bool        `json:"cross_hatch"`
	HatchSpacing         float64     `json:"hatch_spacing"`
	HatchMaxSpacing      float64     `json:"hatch_max_spacing"`
	HatchAngle           float64     `json:"hatch_angle"`
	HatchInsetMultiplier float64     `json:"hatch_inset_multiplier"`
	EdgeThreshold        float64     `json:"edge_threshold"`
	WhiteThreshold       float64     `json:"white_threshold"`
	VectorTolerance      float64     `json:"vector_tolerance"`
	ArcTolerance         float64     `json:"arc_tolerance_mm"`
	MinStroke            float64     `json:"min_stroke"`
	DrawFeed             float64     `json:"draw_feed"`
	TravelFeed           float64     `json:"travel_feed"`
	OutlineFirst         bool        `json:"outline_first"`
}

func defaultAppSettings() appSettings {
	pre := defaultPreprocessOptions()
	return appSettings{
		PenKind: gel, penSettings: defaultPenSettings(gel), OtherPen: defaultPenSettings(brush),
		ScanOffset: .2, LiftOffset: defaultLiftOffset,
		Mode: traceModeOptions[0].Label, Contrast: pre.Contrast, Gamma: pre.Gamma,
		StrokeStyle: strokeStyles[0], RegionAngle: regionAngles[0],
		ContourPasses: 1,
		Denoise:       pre.Denoise, Sharpen: pre.Sharpen, RotateSteps: pre.RotateSteps, ProtectBW: pre.ProtectBW,
		VectorTolerance: .08, MinStroke: defaultMinStrokeMM,
		HatchSpacing: .8, HatchMaxSpacing: 3.2, HatchAngle: 45, HatchInsetMultiplier: defaultHatchInsetMultiplier,
		EdgeThreshold: 80, WhiteThreshold: 242,
		ArcTolerance: defaultArcToleranceMM,
		DrawFeed:     1200, TravelFeed: 3000,
	}
}

func validateLiftOffset(offset float64) error {
	if !inSettingsRange(offset, minLiftOffset, maxLiftOffset) {
		return errors.New("抬笔偏移须在 0.1–236 mm 之间")
	}
	return nil
}

func (s appSettings) validate() error {
	if err := validateLiftOffset(s.LiftOffset); err != nil {
		return err
	}
	if !inSettingsRange(s.ScanOffset, 0, 1) {
		return errors.New("试画偏移无效")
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
		!inSettingsRange(s.MinStroke, 0, 5) ||
		!inSettingsRange(s.DrawFeed, 60, maxDrawFeed) || !inSettingsRange(s.TravelFeed, 60, maxTravelFeed) {
		return errors.New("saved app settings contain invalid values")
	}
	if err := s.penSettings.validate(s.PenKind); err != nil {
		return err
	}
	return s.OtherPen.validate(s.PenKind.other())
}

func inSettingsRange(v, min, max float64) bool {
	return finite(v) && v >= min && v <= max
}

func (a *appState) settingsSnapshot() appSettings {
	if a.updatingPen.Get() {
		return a.beforeSwitch
	}
	return appSettings{
		PenKind: a.penKind.Get(), OtherPen: a.otherPen.Get(),
		penSettings: penSettings{
			PenWidth: a.penWidth.Get(), PenDownZ: a.penDownZ.Get(),
			Pressure: a.pressureSettings(), Adaptive: a.adaptivePressure.Get(), ZResolution: a.zResolution.Get(),
			Strip: a.labSettings(),
		},
		ScanOffset: a.contactOffset.Get(), LiftOffset: a.liftOffset.Get(),
		Mode: a.mode.Get(), RotateSteps: a.rotateSteps.Get(),
		StrokeStyle: a.strokeStyle.Get(), RegionAngle: a.regionAngle.Get(), ProtectText: a.protectText.Get(), ByRegion: a.byRegion.Get(),
		ContourPasses:      int(a.contourPasses.Get()),
		OriginalResolution: a.originalResolution.Get(),
		Brightness:         a.brightness.Get(), Contrast: a.contrast.Get(), Gamma: a.gamma.Get(),
		Denoise: a.denoise.Get(), Sharpen: a.sharpen.Get(), Invert: a.invert.Get(), ProtectBW: a.protectBW.Get(),
		Hatch: a.hatch.Get(), CrossHatch: a.crossHatch.Get(),
		HatchSpacing: a.hatchSpacing.Get(), HatchMaxSpacing: a.hatchMaxSpacing.Get(), HatchAngle: a.hatchAngle.Get(),
		HatchInsetMultiplier: a.hatchInsetMultiplier.Get(),
		EdgeThreshold:        a.edgeThreshold.Get(), WhiteThreshold: a.whiteThreshold.Get(),
		VectorTolerance: a.vectorTolerance.Get(), ArcTolerance: a.arcTolerance.Get(),
		MinStroke: a.minStroke.Get(), DrawFeed: a.drawFeed.Get(), TravelFeed: a.travelFeed.Get(),
		OutlineFirst: a.outlineFirst.Get(),
	}
}

func loadAppSettings(saved savedCalibration) (appSettings, error) {
	path, err := userAppFilePath("settings.json")
	if err == nil {
		var data []byte
		data, err = readSettingsData(path)
		if err == nil {
			var settings appSettings
			settings, err = decodeAppSettings(data, saved.Depths.Count)
			if err == nil {
				return settings, nil
			}
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	settings := defaultAppSettings()
	if saved.DepthKind == brush {
		settings.PenKind = brush
		settings.penSettings, settings.OtherPen = settings.OtherPen, settings.penSettings
	}
	return settings, err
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
	data, err := readSettingsData(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultAppSettings(), nil
	}
	if err != nil {
		return defaultAppSettings(), fmt.Errorf("read app settings: %w", err)
	}
	return decodeAppSettings(data, 0)
}

func decodeAppSettings(data []byte, calibrated int) (appSettings, error) {
	settings := defaultAppSettings()
	settings.HatchMaxSpacing = 0
	settings.ProtectBW = false // Preserve the tone curve of profiles saved before protection.
	raw := struct {
		*appSettings
		PenKind     json.RawMessage `json:"pen_kind"`
		OtherPen    json.RawMessage `json:"other_pen"`
		ZResolution json.RawMessage `json:"z_resolution"`
	}{appSettings: &settings}
	if err := json.Unmarshal(data, &raw); err != nil {
		return defaultAppSettings(), fmt.Errorf("decode app settings: %w", err)
	}
	if raw.PenKind == nil {
		settings.PenKind = kindForLevels(max(calibrated, settings.Pressure.Count))
	} else {
		settings.PenKind = ""
		if err := json.Unmarshal(raw.PenKind, &settings.PenKind); err != nil {
			return defaultAppSettings(), err
		}
	}
	settings.ZResolution = defaultPenSettings(settings.PenKind).ZResolution
	if raw.ZResolution != nil {
		if err := json.Unmarshal(raw.ZResolution, &settings.ZResolution); err != nil {
			return defaultAppSettings(), err
		}
	}
	settings.OtherPen = defaultPenSettings(settings.PenKind.other())
	if raw.OtherPen != nil {
		other := &settings.OtherPen
		if err := json.Unmarshal(raw.OtherPen, &other); err != nil || other == nil {
			return defaultAppSettings(), errors.New("另一笔型参数无效")
		}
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
	// Explicit flags distinguish deliberate omissions from damaged older files.
	noSurface := !c.Cleared && c.Level == (levelMap{})
	initial := c.CenterContactZ != nil && c.Depths == (depthSelection{}) && !c.NeedsSelection
	if c.Cleared {
		if c != (savedCalibration{Cleared: true}) {
			return errors.New("清除标志与校准数据冲突")
		}
	} else {
		if noSurface && c.CenterContactZ == nil && c.Depths.Count == 0 && c.OtherDepths.Count == 0 || !noSurface && !c.Level.valid() {
			return errors.New("调平数据无效")
		}
		if c.DepthKind == "" {
			c.DepthKind = kindForLevels(c.Depths.Count)
		}
		if c.DepthKind != gel && c.DepthKind != brush {
			return errors.New("校准笔型无效")
		}
		base := plotHomeZ
		if c.CenterContactZ != nil {
			base = *c.CenterContactZ
			if !inSettingsRange(base, 0, plotHomeZ) {
				return errors.New("中心接触 Z 或笔压无效")
			}
		}
		for _, kind := range [...]penKind{gel, brush} {
			profile := c.forPen(kind)
			if profile.Depths == (depthSelection{}) {
				continue
			}
			if profile.NeedsSelection || profile.Depths.Count > kind.maxLevels() {
				return errors.New("笔压档数与笔型不符")
			}
			if _, err := profile.Depths.heights(base); err != nil {
				return err
			}
		}
	}
	record := struct {
		savedCalibration
		NoSurface bool `json:"no_surface,omitempty"`
		Initial   bool `json:"initial_pressure,omitempty"`
	}{c, noSurface, initial}
	if err := writeSettingsData(path, record); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// A change of pen swaps only the view of the two depth selections. The
// saved owner remains the pen that last applied a pressure calibration.
func (c savedCalibration) forPen(kind penKind) savedCalibration {
	if c.DepthKind != "" && c.DepthKind != kind {
		c.Depths, c.OtherDepths = c.OtherDepths, c.Depths
		c.NeedsSelection, c.OtherNeedsSelection = c.OtherNeedsSelection, c.NeedsSelection
	}
	c.DepthKind = kind
	return c
}

// An uncalibrated pen starts at contact. A damaged selection never does.
func (c savedCalibration) activePen(kind penKind) (savedCalibration, bool) {
	c = c.forPen(kind)
	initial := c.CenterContactZ != nil && c.Depths.Count == 0 && !c.NeedsSelection
	if initial {
		c.Depths.Count = 1
	}
	return c, initial
}

// Decode the map independently. A malformed depth must neither discard
// the samples nor allow a fallback to the pen's ordinary drawing height.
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
		DepthKind           json.RawMessage `json:"depth_kind"`
		OtherDepths         json.RawMessage `json:"other_depths"`
		NeedsSelection      bool            `json:"needs_selection"`
		OtherNeedsSelection bool            `json:"other_needs_selection"`
		CenterContactZ      json.RawMessage `json:"center_contact_z"`
		Cleared             bool            `json:"cleared"`
		Estimated           bool            `json:"estimated"`
		RelativeOnly        bool            `json:"relative_only"`
		NoSurface           bool            `json:"no_surface"`
		Initial             bool            `json:"initial_pressure"`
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
	if raw.NoSurface && m != (levelMap{}) || !raw.NoSurface && !m.valid() || len(raw.Level.Counts) == 0 {
		return savedCalibration{}, errors.New("调平数据无效")
	}

	c := savedCalibration{Level: m, RelativeOnly: raw.RelativeOnly}
	d, ok := decodeDepths(raw.Depths)
	c.DepthKind = kindForLevels(d.Count)
	if raw.DepthKind != nil {
		var kind penKind
		if json.Unmarshal(raw.DepthKind, &kind) != nil || kind != gel && kind != brush {
			c.NeedsSelection, c.OtherNeedsSelection = true, true
		} else {
			c.DepthKind = kind
		}
	}
	if legacy && ok && d.Count == 0 {
		c.RelativeOnly = true
		var up *float64
		if json.Unmarshal(raw.Up, &up) == nil && up != nil {
			if z, ok := inferredPenDownZ(m, *up); ok {
				c.Depths.Count = 1
				c.CenterContactZ, c.Estimated = &z, true
			}
		}
		return c, nil
	}
	var base *float64
	if legacy {
		z := m.contact(point{plotHomeX, plotHomeY})
		base = &z
	} else if json.Unmarshal(raw.CenterContactZ, &base) != nil || base == nil || !inSettingsRange(*base, 0, plotHomeZ) {
		base = nil
	}
	initial := raw.Initial && base != nil && raw.DepthKind != nil && raw.Depths != nil
	c.NeedsSelection = c.NeedsSelection || raw.NeedsSelection || !ok || d.Count > c.DepthKind.maxLevels() ||
		d.Count == 0 && !initial && (base != nil || !c.RelativeOnly)
	if !c.NeedsSelection {
		c.Depths = d
	}
	if raw.DepthKind == nil && c.NeedsSelection {
		// Pre-profile records did not distinguish missing from corrupt depths.
		base = nil
	}
	if base != nil && c.Depths.Count != 0 {
		if _, err := c.Depths.heights(*base); err != nil {
			if raw.DepthKind == nil {
				base = nil
			} else {
				c.Depths, c.NeedsSelection = depthSelection{}, true
			}
		}
	}
	if base != nil {
		c.CenterContactZ, c.Estimated = base, raw.Estimated
	}
	other, ok := decodeDepths(raw.OtherDepths)
	c.OtherNeedsSelection = c.OtherNeedsSelection || raw.OtherNeedsSelection || !ok || other.Count > c.DepthKind.other().maxLevels()
	if !c.OtherNeedsSelection && other.Count != 0 {
		if base != nil {
			_, err := other.heights(*base)
			c.OtherNeedsSelection = err != nil
		}
		if !c.OtherNeedsSelection {
			c.OtherDepths = other
		}
	}
	return c, nil
}

func decodeDepths(data json.RawMessage) (depthSelection, bool) {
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
	_, err := d.heights(plotHomeZ)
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

func (c savedCalibration) restore(s *penSettings) {
	if c.NeedsSelection || c.Depths.Count == 0 {
		return
	}
	// Without a paper contact the preview still needs distinct relative Zs.
	// Never substitute the scrap-paper contact; calibrationBlocker gates output.
	base := c.Depths.previewBase(s.PenDownZ)
	if c.CenterContactZ != nil {
		base = *c.CenterContactZ
	}
	z, err := c.Depths.heights(base)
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
}
