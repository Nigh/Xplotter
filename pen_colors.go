package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

type penColor struct {
	Name string `json:"name"`
	Hex  string `json:"hex"`
}

func (c penColor) label() string { return c.Name + " " + c.Hex }

var initialColors = []penColor{{"黑", "#000000"}, {"红", "#FF0000"}, {"蓝", "#0000FF"}}

func normalizeColors(colors []penColor) error {
	if len(colors) == 0 {
		return errors.New("至少保留一支画笔")
	}
	seen := make(map[string]bool, len(colors))
	for i := range colors {
		c := &colors[i]
		if strings.ContainsAny(c.Name, "\r\n") {
			return errors.New("画笔名称不能换行")
		}
		c.Name = strings.TrimSpace(c.Name)
		if c.Name == "" {
			return errors.New("画笔名称不能为空")
		}
		c.Hex = strings.ToUpper(c.Hex)
		if len(c.Hex) != 7 || c.Hex[0] != '#' || strings.TrimLeft(c.Hex[1:], "0123456789ABCDEF") != "" {
			return errors.New("色码须为 #RRGGBB，例如 #FF0000")
		}
		if seen[c.Hex] {
			return fmt.Errorf("色码 %s 已存在", c.Hex)
		}
		seen[c.Hex] = true
	}
	return nil
}

// Keep the palette array, never the canvas assignments. Legacy metadata is
// needed only while reading a palette that has not been edited yet.
type savedPen struct {
	penColor
	Profile penProfile `json:"profile"`
}

func loadPenColors() (*inkMapping, error) {
	path, err := userAppFilePath("colors.json")
	if err != nil {
		return nil, err
	}
	data, err := readSettingsData(path)
	if errors.Is(err, os.ErrNotExist) {
		return &inkMapping{colors: initialColors}, nil
	}
	if err != nil {
		return nil, err
	}
	var stored []struct {
		penColor
		Kind    penKind         `json:"kind"`
		Profile json.RawMessage `json:"profile"`
	}
	if err = json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("%s：%w", path, err)
	}
	m := &inkMapping{colors: make([]penColor, len(stored))}
	for i, p := range stored {
		m.colors[i] = p.penColor
	}
	if err = normalizeColors(m.colors); err != nil {
		return nil, fmt.Errorf("%s：%w", path, err)
	}
	for i, p := range stored {
		hex := m.colors[i].Hex
		if p.Kind != "" && p.Kind != gel && p.Kind != brush {
			return nil, fmt.Errorf("%s：画笔 %s 的旧配置无效", path, hex)
		}
		if p.Profile != nil {
			// A present but invalid profile (including null) is not a legacy pen.
			var raw struct {
				Depths         json.RawMessage `json:"depths"`
				Widths         []*float64      `json:"widths"`
				NeedsSelection bool            `json:"needs_selection"`
			}
			if err := json.Unmarshal(p.Profile, &raw); err != nil {
				return nil, fmt.Errorf("%s：画笔 %s：%w", path, hex, err)
			}
			d, ok := decodeDepths(raw.Depths)
			profile := penProfile{Depths: d, NeedsSelection: raw.NeedsSelection}
			if !ok || len(raw.Widths) > len(profile.Widths) {
				return nil, fmt.Errorf("%s：画笔 %s 的挡位无效", path, hex)
			}
			for j, w := range raw.Widths {
				if w == nil {
					return nil, fmt.Errorf("%s：画笔 %s 的线宽无效", path, hex)
				}
				profile.Widths[j] = *w
			}
			if err := profile.validate(); err != nil {
				return nil, fmt.Errorf("%s：画笔 %s：%w", path, hex, err)
			}
			if m.profiles == nil {
				m.profiles = make(map[string]penProfile, len(stored))
			}
			m.profiles[hex] = profile
		} else if p.Kind != "" {
			if m.kinds == nil {
				m.kinds = make(map[string]penKind)
			}
			m.kinds[hex] = p.Kind
		}
	}
	return m, nil
}

// Coordinates stay in the original, unrotated layer, independent of placement.
type inkOverride struct {
	layerID uint64
	svgPath int
	u, v    float64
	hex     string
	level   int
}

type inkMapping struct {
	colors       []penColor
	profiles     map[string]penProfile
	kinds        map[string]penKind
	rules        []hatchRule
	palette      *hslPalette
	contourHex   string
	contourLevel int
	contours     []inkOverride
}

func (m *inkMapping) kind(index int, fallback penKind) penKind {
	if m != nil && index >= 0 && index < len(m.colors) {
		if kind := m.kinds[m.colors[index].Hex]; kind != "" {
			return kind
		}
	}
	return fallback
}

func (m *inkMapping) frozen() *inkMapping {
	if m == nil {
		return nil
	}
	return &inkMapping{colors: slices.Clone(m.colors), profiles: maps.Clone(m.profiles), kinds: maps.Clone(m.kinds)}
}

func (m *inkMapping) single() *inkMapping {
	single := &inkMapping{colors: m.colors[:1:1]}
	hex := m.colors[0].Hex
	if p, ok := m.profiles[hex]; ok {
		single.profiles = map[string]penProfile{hex: p}
	}
	return single
}

func (m *inkMapping) pen(index int) penColor {
	if m == nil {
		return initialColors[0]
	}
	return m.colors[index]
}

func (m *inkMapping) index(hex string) int {
	return slices.IndexFunc(m.colors, func(c penColor) bool { return c.Hex == hex })
}

func (m *inkMapping) referenced(hex string) bool {
	return m.contourHex == hex ||
		slices.ContainsFunc(m.contours, func(o inkOverride) bool { return o.hex == hex }) ||
		slices.ContainsFunc(m.rules, func(r hatchRule) bool { return r.hex == hex })
}

// Keep the old preview immutable when a palette entry changes.
func (m *inkMapping) retarget(from, to string) {
	if m.contourHex == from {
		m.contourHex = to
		if to == "" {
			m.contourLevel = 0
		}
	}
	if match := func(o inkOverride) bool { return o.hex == from }; slices.ContainsFunc(m.contours, match) {
		m.contours = slices.Clone(m.contours)
		if to == "" {
			m.contours = slices.DeleteFunc(m.contours, match)
		} else {
			for i, o := range m.contours {
				if match(o) {
					m.contours[i].hex = to
				}
			}
		}
	}
	if match := func(r hatchRule) bool { return r.hex == from }; slices.ContainsFunc(m.rules, match) {
		m.rules = slices.Clone(m.rules)
		if to == "" {
			m.rules = slices.DeleteFunc(m.rules, match)
			m.rebuildPalette()
		} else {
			for i, rule := range m.rules {
				if match(rule) {
					m.rules[i].hex = to
				}
			}
		}
	}
}

func (m *inkMapping) usesHigherLevel(hex string, count int) bool {
	return m.contourHex == hex && m.contourLevel > count ||
		slices.ContainsFunc(m.contours, func(o inkOverride) bool { return o.hex == hex && o.level > count }) ||
		slices.ContainsFunc(m.rules, func(r hatchRule) bool { return r.hex == hex && r.levels>>count != 0 })
}

type inkState struct {
	inks, singleInk                       *ui.Signal[*inkMapping]
	multiColor                            *ui.Signal[bool]
	inkTool, inkTarget, inkInfo, inkError *ui.Signal[string]
	inkLevel                              *ui.Signal[int]
	inkLoadError                          string
}

var inkTools = []string{"移动图像", "查看分配", "指定单轮廓", "清除单轮廓"}

func newInkState() inkState {
	m, err := loadPenColors()
	msg := ""
	if err != nil {
		m = &inkMapping{colors: initialColors}
		msg = "读取画笔色表失败：" + err.Error()
	}
	return inkState{
		inks: ui.NewSignal(m), singleInk: ui.NewSignal(m.single()),
		multiColor: ui.NewSignal(false), inkTool: ui.NewSignal(inkTools[0]), inkTarget: ui.NewSignal(m.colors[0].Hex),
		inkLevel: ui.NewSignal(1), inkInfo: ui.NewSignal(""), inkError: ui.NewSignal(msg), inkLoadError: msg,
	}
}

func (a *appState) copyPenProfiles(m *inkMapping) map[string]penProfile {
	profiles := make(map[string]penProfile, len(m.colors))
	for i, c := range m.colors {
		p, ok := m.profiles[c.Hex]
		if !ok {
			p = a.legacyProfile(m.kind(i, a.penKind.Peek()))
		}
		profiles[c.Hex] = p
	}
	return profiles
}

// Resolve old pens after loading pressure settings, without rewriting the file.
func (a *appState) migratePens() {
	m := a.inks.Peek()
	if len(m.profiles) == len(m.colors) {
		return
	}
	next := *m
	next.profiles = a.copyPenProfiles(m)
	next.kinds = nil
	a.inks.Set(&next)
	a.singleInk.Set(next.single())
}

func (a *appState) savePen(action string, draft penColor, profile penProfile) error {
	// Never replace an unreadable palette with the temporary launch defaults.
	if a.inkLoadError != "" {
		return errors.New(a.inkLoadError)
	}
	old := a.inks.Peek()
	hex := a.inkTarget.Peek()
	i := old.index(hex)
	if i < 0 && action != "新增" {
		return errors.New("请选择已有画笔")
	}
	next := *old
	next.colors = slices.Clone(old.colors)
	switch action {
	case "新增":
		i = len(next.colors)
		next.colors = append(next.colors, draft)
	case "保存修改":
		if old.usesHigherLevel(hex, profile.Depths.Count) {
			return errors.New("作品使用了将删除的挡位，请先调整轮廓或排线分配")
		}
		next.colors[i] = draft
	case "删除":
		if old.referenced(hex) {
			return errors.New("请先清除该画笔的分配")
		}
		next.colors = slices.Delete(next.colors, i, i+1)
		i = 0
	case "设为默认":
		copy(next.colors[1:i+1], next.colors[:i])
		next.colors[0], i = old.colors[i], 0
	default:
		return errors.New("未知画笔操作")
	}
	colors := next.colors
	if err := normalizeColors(colors); err != nil {
		return err
	}
	if action != "设为默认" || len(old.profiles) != len(old.colors) {
		next.profiles = a.copyPenProfiles(old)
		next.kinds = nil
	}
	if action == "删除" || action == "保存修改" {
		delete(next.profiles, hex)
	}
	if action == "新增" || action == "保存修改" {
		next.profiles[colors[i].Hex] = profile
	}
	if action == "保存修改" && colors[i].Hex != hex {
		next.retarget(hex, colors[i].Hex)
	}
	if err := next.savePalette(); err != nil {
		return err
	}
	a.inks.Set(&next)
	if old.colors[0] != colors[0] || old.profiles[colors[0].Hex] != next.profiles[colors[0].Hex] {
		a.singleInk.Set(next.single())
	}
	a.inkTarget.Set(colors[i].Hex)
	a.inkInfo.Set("")
	a.inkError.Set("")
	return nil
}

func (m *inkMapping) savePalette() error {
	path, err := userAppFilePath("colors.json")
	if err != nil {
		return err
	}
	stored := make([]savedPen, len(m.colors))
	for j, c := range m.colors {
		p := m.profiles[c.Hex]
		if err := p.validate(); err != nil {
			return fmt.Errorf("%s：%w", c.label(), err)
		}
		stored[j] = savedPen{c, p}
	}
	return writeSettingsData(path, stored)
}

func (a *appState) clearInks() {
	a.hslEdit.Set(nil)
	m := a.inks.Peek()
	a.inks.Set(&inkMapping{colors: m.colors, profiles: m.profiles, kinds: m.kinds})
	a.inkInfo.Set("")
}

func (a *appState) pruneInks() {
	if len(a.layers) == 0 {
		a.clearInks()
		return
	}
	next := *a.inks.Peek()
	deleted := func(o inkOverride) bool {
		return !slices.ContainsFunc(a.layers, func(l artworkLayer) bool { return l.id == o.layerID || ^l.id == o.layerID })
	}
	if slices.ContainsFunc(next.contours, deleted) {
		next.contours = slices.DeleteFunc(slices.Clone(next.contours), deleted)
		a.inks.Set(&next)
	}
	a.inkInfo.Set("")
}

func (a *appState) assignInk(p ui.Point, bed previewBedLayout, offset point) {
	if a.previewBusy.Peek() || a.finalPreview.Peek() || a.colorPreviewActive() || a.scanning.Peek() {
		return
	}
	tool, target := a.inkTool.Peek(), a.inkTarget.Peek()
	miss := "请点击可绘制的轮廓线"
	if tool == "查看分配" {
		miss = "请点击轮廓或图像查看 HSL 分配"
	}
	v := a.preview.Peek()
	bounds, ok := plotBounds(v.Config)
	px, py := float64((p.X-bed.x)/bed.scale), float64(bed.size-(p.Y-bed.y)/bed.scale)
	if !ok || a.previewError.Peek() != "" || px < bounds.minX || px > bounds.maxX || py < bounds.minY || py > bounds.maxY {
		a.inkInfo.Set(miss)
		return
	}
	parts := a.editingParts
	if a.outputParts != nil {
		parts = a.outputParts
	}
	if a.showContours.Peek() && a.assignContour(v, parts, point{px, py}, float64(bed.scale), tool, target) {
		return
	}
	if tool != "查看分配" {
		if !a.showContours.Peek() {
			miss = "请先开启轮廓显示"
		}
		a.inkInfo.Set(miss)
		return
	}
	for _, part := range parts {
		box := part.frame.box(bed, offset)
		if !insideLayer(p, box) {
			continue
		}
		rgb, layer, _, _ := part.scene.inkAt(float64((p.X-box.X)/box.W), float64((p.Y-box.Y)/box.H))
		if layer == 0 {
			continue
		}
		h, s, l := rgb.hsl()
		label := "未覆盖，不排线"
		m := a.inks.Peek()
		if m.palette != nil {
			if n := m.palette.match(rgb); n > 0 {
				label = fmt.Sprintf("范围 %d · %s", n, m.pen(m.index(m.rules[n-1].hex)).label())
			}
		}
		a.inkInfo.Set(fmt.Sprintf("HSL %d° %d%% %d%% · %s", h, s, l, label))
		return
	}
	a.inkInfo.Set(miss)
}
