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

func loadPenColors() ([]penColor, error) {
	path, err := userAppFilePath("colors.json")
	if err != nil {
		return nil, err
	}
	data, err := readSettingsData(path)
	if errors.Is(err, os.ErrNotExist) {
		return initialColors, nil
	}
	if err != nil {
		return nil, err
	}
	var colors []penColor
	if err = json.Unmarshal(data, &colors); err == nil {
		err = normalizeColors(colors)
	}
	if err != nil {
		return nil, fmt.Errorf("%s：%w", path, err)
	}
	return colors, nil
}

// Coordinates stay in the original, unrotated bitmap, independent of placement.
type inkOverride struct {
	layerID uint64
	u, v    float64
	hex     string
}

type inkMapping struct {
	colors    []penColor
	bySource  map[tracePixel]string
	overrides []inkOverride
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

func (o inkOverride) region(part plotComponent) int32 {
	u, v, ok := part.scene.inkPosition(o.layerID, o.u, o.v)
	if !ok {
		return 0
	}
	return part.trace.inks.idAt(u, v)
}

// Only local labels of this exact composition are meaningful. Last visible
// anchor wins when separate regions merge during final shape preparation.
func (m *inkMapping) resolve(part plotComponent) map[int32]int {
	if m == nil || part.trace.inks == nil || len(m.bySource)+len(m.overrides) == 0 {
		return nil
	}
	indices := make(map[int32]int)
	for id, source := range part.trace.inks.source {
		if hex, ok := m.bySource[source]; ok {
			indices[id] = m.index(hex)
		}
	}
	for _, o := range m.overrides {
		if id := o.region(part); id != 0 {
			indices[id] = m.index(o.hex)
		}
	}
	return indices
}

func (m *inkMapping) referenced(hex string) bool {
	for _, target := range m.bySource {
		if target == hex {
			return true
		}
	}
	return slices.ContainsFunc(m.overrides, func(o inkOverride) bool { return o.hex == hex })
}

type inkState struct {
	inks, singleInk                       *ui.Signal[*inkMapping]
	multiColor                            *ui.Signal[bool]
	inkTool, inkTarget, inkInfo, inkError *ui.Signal[string]
}

var inkTools = []string{"移动图像", "指定同原色", "指定单块", "清除同原色", "清除单块"}

func newInkState() inkState {
	colors, err := loadPenColors()
	msg := ""
	if err != nil {
		colors = initialColors
		msg = "读取画笔色表失败：" + err.Error()
	}
	return inkState{
		inks: ui.NewSignal(&inkMapping{colors: colors}), singleInk: ui.NewSignal(&inkMapping{colors: colors[:1:1]}),
		multiColor: ui.NewSignal(false), inkTool: ui.NewSignal(inkTools[0]), inkTarget: ui.NewSignal(colors[0].Hex),
		inkInfo: ui.NewSignal(""), inkError: ui.NewSignal(msg),
	}
}

func (a *appState) changePalette(action string, draft penColor) error {
	old := a.inks.Peek()
	hex := a.inkTarget.Peek()
	i := old.index(hex)
	next := *old
	colors := slices.Clone(old.colors)
	switch action {
	case "新增":
		i = len(colors)
		colors = append(colors, draft)
	case "保存修改":
		colors[i] = draft
	case "删除":
		if old.referenced(hex) {
			return errors.New("请先清除该画笔的分配")
		}
		colors = slices.Delete(colors, i, i+1)
		i = 0
	case "设为默认":
		copy(colors[1:i+1], colors[:i])
		colors[0], i = old.colors[i], 0
	}
	if err := normalizeColors(colors); err != nil {
		return err
	}
	if action == "保存修改" && colors[i].Hex != hex {
		copied := false
		for src, target := range old.bySource {
			if target == hex {
				if !copied {
					next.bySource = maps.Clone(old.bySource)
					copied = true
				}
				next.bySource[src] = colors[i].Hex
			}
		}
		copied = false
		for j, o := range old.overrides {
			if o.hex == hex {
				if !copied {
					next.overrides = slices.Clone(old.overrides)
					copied = true
				}
				next.overrides[j].hex = colors[i].Hex
			}
		}
	}
	path, err := userAppFilePath("colors.json")
	if err != nil {
		return err
	}
	if err = writeSettingsData(path, colors); err != nil {
		return err
	}
	next.colors = colors
	a.inks.Set(&next)
	if old.colors[0] != colors[0] {
		a.singleInk.Set(&inkMapping{colors: colors[:1:1]})
	}
	a.inkTarget.Set(colors[i].Hex)
	a.inkInfo.Set("")
	a.inkError.Set("")
	return nil
}

func (a *appState) clearInks() {
	a.inks.Set(&inkMapping{colors: a.inks.Peek().colors})
	a.inkInfo.Set("")
}

func (a *appState) pruneInks() {
	if len(a.layers) == 0 {
		a.clearInks()
		return
	}
	next := *a.inks.Peek()
	deleted := func(o inkOverride) bool {
		return !slices.ContainsFunc(a.layers, func(l artworkLayer) bool { return l.id == o.layerID })
	}
	if slices.ContainsFunc(next.overrides, deleted) {
		next.overrides = slices.DeleteFunc(slices.Clone(next.overrides), deleted)
		a.inks.Set(&next)
	}
	a.inkInfo.Set("")
}

func (a *appState) assignInk(p ui.Point, bed previewBedLayout, offset point) {
	if a.previewBusy.Peek() || a.finalPreview.Peek() || a.colorPreviewActive() || a.scanning.Peek() {
		return
	}
	const miss = "此处没有可绘制的色块"
	bounds, ok := plotBounds(a.preview.Peek().Config)
	px, py := float64((p.X-bed.x)/bed.scale), float64(bed.size-(p.Y-bed.y)/bed.scale)
	if !ok || a.previewError.Peek() != "" || px < bounds.minX || px > bounds.maxX || py < bounds.minY || py > bounds.maxY {
		a.inkInfo.Set(miss)
		return
	}
	parts := a.editingParts
	if a.outputParts != nil {
		parts = a.outputParts
	}
	for _, part := range parts {
		box := part.frame.box(bed, offset)
		if !insideLayer(p, box) || part.trace.inks == nil {
			continue
		}
		u, v := min(1, float64((p.X-box.X)/box.W)), min(1, float64((p.Y-box.Y)/box.H))
		id := part.trace.inks.idAt(u, v)
		if id == 0 {
			continue
		}
		_, layer, x, y := part.scene.inkAt(u, v)
		if layer == 0 {
			continue
		}
		src := part.trace.inks.source[id]
		next := *a.inks.Peek()
		tool, target := a.inkTool.Peek(), a.inkTarget.Peek()
		switch tool {
		case "指定同原色", "清除同原色":
			next.bySource = maps.Clone(next.bySource)
			if tool == "指定同原色" {
				if next.bySource == nil {
					next.bySource = make(map[tracePixel]string)
				}
				next.bySource[src] = target
			} else {
				delete(next.bySource, src)
			}
		case "指定单块", "清除单块":
			next.overrides = slices.DeleteFunc(slices.Clone(next.overrides), func(o inkOverride) bool { return o.region(part) == id })
			if tool == "指定单块" {
				next.overrides = append(next.overrides, inkOverride{layer, x, y, target})
			}
		default:
			return
		}
		a.inks.Set(&next)
		reason, pen := "默认笔", next.pen(0)
		if hex, ok := next.bySource[src]; ok {
			reason, pen = "同原色", next.pen(next.index(hex))
		}
		for _, o := range slices.Backward(next.overrides) {
			if o.region(part) == id {
				reason, pen = "单块", next.pen(next.index(o.hex))
				break
			}
		}
		a.inkInfo.Set(fmt.Sprintf("原色 #%02X%02X%02X · %s · %s", src.r, src.g, src.b, pen.label(), reason))
		return
	}
	a.inkInfo.Set(miss)
}
