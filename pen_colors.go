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

// Rules belong to pens, but their numbers span the entire library.
type savedRule struct {
	Number int      `json:"number"`
	Bounds hslRange `json:"bounds"`
	Levels uint8    `json:"levels"`
}

func (r *savedRule) UnmarshalJSON(data []byte) error {
	// Missing or null endpoints must not silently expand a range to zero.
	type plain savedRule
	r.Bounds = hslRange{-1, -1, -1, -1, -1, -1}
	return json.Unmarshal(data, (*plain)(r))
}

type savedPen struct {
	penColor
	Profile penProfile  `json:"profile"`
	Enabled bool        `json:"enabled"`
	Rules   []savedRule `json:"rules"`
}

func initialInks() *inkMapping {
	return &inkMapping{colors: initialColors, active: map[string]bool{initialColors[0].Hex: true}}
}

func loadPenColors() (*inkMapping, error) {
	path, err := userAppFilePath("colors.json")
	if err != nil {
		return nil, err
	}
	data, err := readSettingsData(path)
	if errors.Is(err, os.ErrNotExist) {
		return initialInks(), nil
	}
	if err != nil {
		return nil, err
	}
	var stored []struct {
		penColor
		Kind    penKind         `json:"kind"`
		Profile json.RawMessage `json:"profile"`
		Enabled json.RawMessage `json:"enabled"`
		Rules   []savedRule     `json:"rules"`
	}
	if err = json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("%s：%w", path, err)
	}
	m := &inkMapping{colors: make([]penColor, len(stored)), active: make(map[string]bool)}
	count := 0
	for i, p := range stored {
		m.colors[i] = p.penColor
		count += len(p.Rules)
	}
	if err = normalizeColors(m.colors); err != nil {
		return nil, fmt.Errorf("%s：%w", path, err)
	}
	legacy := stored[0].Enabled == nil
	if legacy {
		m.active[m.colors[0].Hex] = true
	}
	if count > 0 {
		m.rules = make([]hatchRule, count)
	}
	for i, p := range stored {
		hex := m.colors[i].Hex
		if legacy {
			if p.Enabled != nil || p.Rules != nil {
				return nil, fmt.Errorf("%s：画笔 %s 的启用状态不完整", path, hex)
			}
		} else {
			if p.Profile == nil || p.Rules == nil || string(p.Enabled) != "true" && string(p.Enabled) != "false" {
				return nil, fmt.Errorf("%s：画笔 %s 的配置不完整", path, hex)
			}
			if string(p.Enabled) == "true" {
				m.active[hex] = true
			}
			for _, r := range p.Rules {
				if r.Number < 1 || r.Number > count || m.rules[r.Number-1].hex != "" {
					return nil, fmt.Errorf("%s：画笔 %s 的颜色范围编号无效", path, hex)
				}
				m.rules[r.Number-1] = hatchRule{r.Bounds, hex, r.Levels}
			}
		}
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
	if err := m.validateAssignments(); err != nil {
		return nil, fmt.Errorf("%s：%w", path, err)
	}
	if count > 0 {
		m.rebuildPalette()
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
	active       map[string]bool // Set of enabled hex codes; nil means all listed pens.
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

func (m *inkMapping) enabled(hex string) bool {
	if m.active == nil {
		return m.index(hex) >= 0
	}
	return m.active[hex]
}

func (m *inkMapping) enabledCount() int {
	if m.active == nil {
		return len(m.colors)
	}
	return len(m.active)
}

func (m *inkMapping) copyActive() map[string]bool {
	if m.active != nil {
		return maps.Clone(m.active)
	}
	active := make(map[string]bool, len(m.colors))
	for _, c := range m.colors {
		active[c.Hex] = true
	}
	return active
}

func (m *inkMapping) firstEnabled() int {
	return slices.IndexFunc(m.colors, func(c penColor) bool { return m.enabled(c.Hex) })
}

func (m *inkMapping) single() *inkMapping {
	i := m.firstEnabled()
	single := &inkMapping{colors: m.colors[i : i+1 : i+1]}
	hex := m.colors[i].Hex
	if p, ok := m.profiles[hex]; ok {
		single.profiles = map[string]penProfile{hex: p}
	} else if k := m.kinds[hex]; k != "" {
		single.kinds = map[string]penKind{hex: k}
	}
	return single
}

func (m *inkMapping) drawing() *inkMapping {
	n := m.enabledCount()
	if n == 1 {
		return m.single()
	}
	if n == len(m.colors) {
		return m
	}
	d := &inkMapping{colors: make([]penColor, 0, n)}
	if m.profiles != nil {
		d.profiles = make(map[string]penProfile, n)
	}
	if m.kinds != nil {
		d.kinds = make(map[string]penKind)
	}
	for _, c := range m.colors {
		if m.enabled(c.Hex) {
			d.colors = append(d.colors, c)
			if p, ok := m.profiles[c.Hex]; ok {
				d.profiles[c.Hex] = p
			}
			if k, ok := m.kinds[c.Hex]; ok {
				d.kinds[c.Hex] = k
			}
		}
	}
	if m.enabled(m.contourHex) {
		d.contourHex, d.contourLevel = m.contourHex, m.contourLevel
	}
	for _, o := range m.contours {
		if m.enabled(o.hex) {
			d.contours = append(d.contours, o)
		}
	}
	for _, r := range m.rules {
		if m.enabled(r.hex) {
			d.rules = append(d.rules, r)
		}
	}
	if len(d.rules) == len(m.rules) {
		d.palette = m.palette
	} else if len(d.rules) > 0 {
		d.rebuildPalette()
	}
	return d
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
	drawingInks                           *ui.Memo[*inkMapping]
	multiColor                            *ui.Memo[bool]
	inkTool, inkTarget, inkInfo, inkError *ui.Signal[string]
	inkLevel                              *ui.Signal[int]
	inkLoadError                          string
}

var inkTools = []string{"移动图像", "查看分配", "指定单轮廓", "清除单轮廓"}

func newInkState() inkState {
	m, err := loadPenColors()
	msg := ""
	if err != nil {
		m = initialInks()
		msg = "读取画笔色表失败：" + err.Error()
	}
	inks, single := ui.NewSignal(m), ui.NewSignal(m.single())
	multi := ui.NewMemo(func() bool { return inks.Get().enabledCount() > 1 })
	var previous *hslPalette
	drawing := ui.NewMemo(func() *inkMapping {
		if !multi.Get() {
			return single.Get()
		}
		library := inks.Get()
		d := library.drawing()
		// Keep the trace cache key when only a filtered rule's pen or levels changed.
		if d != library && previous != nil && d.palette != nil && slices.Equal(previous.ranges, d.palette.ranges) {
			d.palette = previous
		}
		previous = d.palette
		return d
	})
	return inkState{
		inks: inks, singleInk: single, drawingInks: drawing,
		multiColor: multi, inkTool: ui.NewSignal(inkTools[0]), inkTarget: ui.NewSignal(single.Peek().pen(0).Hex),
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
	a.publishInks(&next)
}

func (a *appState) publishInks(next *inkMapping) {
	a.inks.Set(next)
	old := a.singleInk.Peek()
	c := next.pen(next.firstEnabled())
	if c != old.pen(0) || next.profiles[c.Hex] != old.profiles[c.Hex] {
		a.singleInk.Set(next.single())
	}
}

func (a *appState) setPenEnabled(hex string, on bool) error {
	old := a.inks.Peek()
	if old.index(hex) < 0 {
		return errors.New("请选择已有画笔")
	}
	if old.enabled(hex) == on {
		return nil
	}
	next := *old
	next.active = old.copyActive()
	if on {
		next.active[hex] = true
	} else {
		delete(next.active, hex)
	}
	return a.storeInks(&next)
}

func (a *appState) savePen(action string, draft penColor, profile penProfile) error {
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
		if old.active == nil {
			next.active = old.copyActive()
		}
		i = len(next.colors)
		next.colors = append(next.colors, draft)
	case "保存修改":
		if old.usesHigherLevel(hex, profile.Depths.Count) {
			return errors.New("请先调整使用该挡位的轮廓或颜色范围")
		}
		next.colors[i] = draft
	case "删除":
		if old.referenced(hex) {
			return errors.New("请先清除该画笔的分配")
		}
		next.colors = slices.Delete(next.colors, i, i+1)
		next.active = old.copyActive()
		delete(next.active, hex)
		if len(next.active) == 0 && len(next.colors) != 0 {
			next.active[next.colors[0].Hex] = true
		}
		i = 0
	case "设为默认":
		if old.enabledCount() == 1 {
			next.active = map[string]bool{hex: true}
		} else if !old.enabled(hex) {
			next.active = old.copyActive()
			next.active[hex] = true
		}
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
		if old.enabled(hex) && old.active != nil {
			next.active = old.copyActive()
			delete(next.active, hex)
			next.active[colors[i].Hex] = true
		}
		next.retarget(hex, colors[i].Hex)
	}
	if err := a.storeInks(&next); err != nil {
		return err
	}
	a.inkTarget.Set(colors[i].Hex)
	return nil
}

func (a *appState) storeInks(next *inkMapping) error {
	// Never replace an unreadable palette with the temporary launch defaults.
	if a.inkLoadError != "" {
		return errors.New(a.inkLoadError)
	}
	if len(next.profiles) != len(next.colors) {
		migrated := *next
		migrated.profiles = a.copyPenProfiles(next)
		migrated.kinds = nil
		next = &migrated
	}
	if err := next.savePalette(); err != nil {
		return err
	}
	a.publishInks(next)
	a.inkInfo.Set("")
	a.inkError.Set("")
	return nil
}

func (a *appState) saveAssignments(next *inkMapping) bool {
	if err := a.storeInks(next); err != nil {
		a.inkError.Set(err.Error())
		return false
	}
	return true
}

func (m *inkMapping) validateAssignments() error {
	if m.enabledCount() == 0 {
		return errors.New("至少启用一支画笔")
	}
	return m.validateRules()
}

func (m *inkMapping) savePalette() error {
	if err := m.validateAssignments(); err != nil {
		return err
	}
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
		stored[j] = savedPen{c, p, m.enabled(c.Hex), []savedRule{}}
	}
	for i, r := range m.rules {
		pen := &stored[m.index(r.hex)]
		pen.Rules = append(pen.Rules, savedRule{i + 1, r.bounds, r.levels})
	}
	return writeSettingsData(path, stored)
}

func (m *inkMapping) resetContours() {
	m.contourHex, m.contourLevel, m.contours = "", 0, nil
}

func (a *appState) clearInks() {
	next := *a.inks.Peek()
	next.resetContours()
	next.rules, next.palette = nil, nil
	if a.saveAssignments(&next) {
		a.hslEdit.Set(nil)
	}
}

func (a *appState) clearContours() {
	next := *a.inks.Peek()
	if next.contourHex != "" || len(next.contours) != 0 {
		next.resetContours()
		a.inks.Set(&next)
	}
	a.inkInfo.Set("")
}

func (a *appState) pruneInks() {
	if len(a.layers) == 0 {
		a.clearContours()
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
		if part.scene.isLineArt() {
			continue
		}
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
		m := a.drawingInks.Peek()
		if m.palette != nil {
			if n := m.palette.match(rgb); n > 0 {
				label = fmt.Sprintf("范围 %d · %s", a.inks.Peek().ruleNumber(n), m.pen(m.index(m.rules[n-1].hex)).label())
			}
		}
		a.inkInfo.Set(fmt.Sprintf("HSL %d° %d%% %d%% · %s", h, s, l, label))
		return
	}
	a.inkInfo.Set(miss)
}
