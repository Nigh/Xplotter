package main

import (
	"errors"
	"fmt"
	"math"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type passPen struct {
	color      penColor
	profile    penProfile
	kind       penKind // Legacy palettes only.
	nonDefault bool
}

func (m *inkMapping) passPen(index int, fallback penKind) passPen {
	p := passPen{color: m.pen(index), kind: m.kind(index, fallback), nonDefault: index != 0}
	if m != nil {
		p.profile = m.profiles[p.color.Hex]
	}
	return p
}

// Ordered by palette, not path order: editing geometry can still be unsorted.
func (v plotPreview) usedPens(fallback penKind) []passPen {
	m := v.Config.inks
	if len(v.Paths) == 0 || m != nil && len(m.colors) == 0 {
		return nil
	}
	if v.PenIndices == nil {
		return []passPen{m.passPen(0, fallback)}
	}
	if m == nil || len(v.PenIndices) != len(v.Paths) {
		return nil
	}
	used := make([]bool, len(m.colors))
	for _, index := range v.PenIndices {
		if index < 0 || index >= len(used) {
			return nil
		}
		used[index] = true
	}
	var pens []passPen
	for i, present := range used {
		if present {
			pens = append(pens, m.passPen(i, fallback))
		}
	}
	return pens
}

type probeReceipt struct {
	pens                  []passPen
	slot                  int
	origin                point
	gap, base, liftOffset float64
	level                 levelMap
	depths                depthSelection
}

func (m *probeReceipt) pen() passPen { return m.pens[m.slot] }

func (a *appState) needsPenProbe() bool {
	if a.previewPens == nil || a.scanning.Get() {
		return false
	}
	return a.probeRequired(a.previewPens.Get())
}

func (a *appState) rowActive() bool {
	if !a.adjustingContact() {
		return false
	}
	return a.probeRequired(a.probePens.Get())
}

func (a *appState) probeRequired(pens []passPen) bool {
	if len(pens) != 1 {
		return len(pens) > 1
	}
	p := pens[0]
	return p.nonDefault || p.profile.Depths.Count == 0 && p.kind != a.penKind.Get()
}

func (a *appState) rowCount() int {
	if a.adjustingContact() {
		return max(1, len(a.probePens.Get()))
	}
	return 1
}

func (a *appState) rowOrigin() point {
	if a.inPressureLab() {
		return point{a.labX.Get(), a.labY.Get()}
	}
	return point{a.probeX.Get(), a.probeY.Get()}
}

func rowPoint(first point, gap float64, slot int) point {
	return point{math.Round((first.x+float64(slot)*(probeSideMM+gap))*1000) / 1000, first.y}
}

func probeRowBounds(first point, n int, gap float64) (rect, error) {
	b, _ := plotBounds(defaultPlotConfig())
	if n < 1 || !inSettingsRange(gap, 1, 30) {
		return rect{}, errors.New("方框间隔须在 1–30 mm 之间")
	}
	box, err := probeRectangle(first, b)
	if err != nil {
		return rect{}, err
	}
	r := rect{min(first.x, box[2].x), min(first.y, box[2].y), max(first.x, box[2].x), max(first.y, box[2].y)}
	if n > 1 {
		r.maxX = rowPoint(first, gap, n-1).x + probeSideMM
		if r.maxX > b.maxX {
			return rect{}, errors.New("整排方框超出绘制区，请向左移或缩小间隔")
		}
	}
	return r, nil
}

func (a *appState) rowProblem(first point) string {
	if _, err := probeRowBounds(first, a.rowCount(), a.probeGap.Get()); err != nil {
		return err.Error()
	}
	return ""
}

// Only automatic placement avoids artwork and its border.
const probeClearance = 1.

func (a *appState) outsideArtwork(first point) bool {
	r, err := probeRowBounds(first, a.rowCount(), a.probeGap.Get())
	if err != nil {
		return false
	}
	a.layerRevision.Get()
	offset := a.plotConfig().placementOffset()
	for i := range a.layers {
		l := a.displayLayer(i).outer()
		x, y := l.x+offset.x, l.y+offset.y
		if !l.hidden && r.minX < x+l.w+probeClearance && r.maxX > x-probeClearance && r.minY < y+l.h+probeClearance && r.maxY > y-probeClearance {
			return false
		}
	}
	return true
}

func (a *appState) positionRow(first point) {
	if a.inPressureLab() {
		a.labX.Set(first.x)
		a.labY.Set(first.y)
		return
	}
	a.probeX.Set(first.x)
	a.probeY.Set(first.y)
}

// Prefer a strip just outside the artwork, within the sampled surface when
// possible. Bed edges may be clamped or outside the actual sheet of paper.
func (a *appState) placeOutside() bool {
	b, _ := plotBounds(defaultPlotConfig())
	w := float64(a.rowCount()-1)*(probeSideMM+a.probeGap.Peek()) + probeSideMM
	x, y := (b.minX+b.maxX-w)/2, (b.minY+b.maxY-probeSideMM)/2
	area := b
	if m := a.level.Peek(); m.W > 0 {
		first, last := m.sample(0), m.sample(24)
		area = rect{first.x, last.y, last.x, first.y}
	}
	var fallback point
	try := func(p point) bool {
		p.x, p.y = commandZ(p.x), commandZ(p.y)
		if p.x < b.minX || p.y < b.minY || p.x+w > b.maxX || p.y+probeSideMM > b.maxY || !a.outsideArtwork(p) {
			return false
		}
		if fallback == (point{}) {
			fallback = p
		}
		if pointInRect(area, p) && pointInRect(area, point{p.x + w, p.y + probeSideMM}) {
			fallback = p
			return true
		}
		return false
	}
	offset := a.plotConfig().placementOffset()
	for i := range a.layers {
		l := a.displayLayer(i).outer()
		if l.hidden {
			continue
		}
		left, bottom := l.x+offset.x, l.y+offset.y
		cx, cy := max(b.minX, min(left+(l.w-w)/2, b.maxX-w)), max(b.minY, min(bottom+(l.h-probeSideMM)/2, b.maxY-probeSideMM))
		const pad = probeClearance + 2
		if try(point{cx, bottom - pad - probeSideMM}) || try(point{cx, bottom + l.h + pad}) ||
			try(point{left - pad - w, cy}) || try(point{left + l.w + pad, cy}) {
			break
		}
	}
	if fallback == (point{}) {
		for _, p := range [...]point{{x, b.minY}, {x, b.maxY - probeSideMM}, {b.minX, y}, {b.maxX - w, y}, {b.minX, b.minY}, {b.maxX - w, b.minY}, {b.minX, b.maxY - probeSideMM}, {b.maxX - w, b.maxY - probeSideMM}} {
			if try(p) {
				break
			}
		}
	}
	if fallback != (point{}) {
		a.positionRow(fallback)
		a.status.Set("已将试画框放在画外，请核对纸边和夹具。设备未移动")
		return true
	}
	a.status.Set("画外空白不足。可在画内试画，会留下墨迹；也可缩放画面留底边")
	return false
}

func (a *appState) initProbeRow(v plotPreview) {
	if a.changingPen.Peek() {
		return
	}
	pens := v.usedPens(a.penKind.Peek())
	a.probePens.Set(pens)
	a.probeSlot.Set(0)
	if len(pens) > 1 {
		a.probeSlot.Set(-1)
	}
	if m := a.measured.Peek(); m != nil && slices.Equal(pens, m.pens) {
		a.probeSlot.Set(m.slot)
	}
	if a.image.Peek() != nil && !a.probeRowInitialized {
		a.probeRowInitialized = true
		if !a.outsideArtwork(a.rowOrigin()) {
			a.placeOutside()
		}
	}
}

func (a *appState) drawProbeRow(p *ui.Painter, bed previewBedLayout) {
	n := a.rowCount()
	first := a.rowOrigin()
	valid := a.rowProblem(first) == ""
	if a.adjustingContact() && !a.changingPen.Peek() {
		offset := a.plotConfig().placementOffset()
		for i := range a.layers {
			l := a.displayLayer(i).outer()
			if !l.hidden {
				p.Border(l.box(bed, offset), s.Hex("#9aaebc"), 1, 0)
			}
		}
	}
	b, _ := plotBounds(defaultPlotConfig())
	for i := range n {
		box, err := probeRectangle(rowPoint(first, a.probeGap.Peek(), i), b)
		if err != nil || n > 1 && box[2].x < box[0].x {
			continue
		}
		var path [5][2]float32
		for j, q := range box {
			path[j] = previewPoint(q, bed.x, bed.y, bed.scale, bed.size)
		}
		ink, width := s.Hex("#c56213"), float32(2)
		if n > 1 && i != a.probeSlot.Peek() {
			ink, width = s.Hex("#366483"), 1.5
		}
		if !valid {
			ink = s.Hex("#b52c32")
		}
		if d := a.probeDrag; d != nil && d.moved {
			area := ui.Rect{X: min(path[0][0], path[2][0]), Y: min(path[0][1], path[2][1]), W: probeSideMM * bed.scale, H: probeSideMM * bed.scale}
			p.Fill(area, s.RGBA(255, 190, 60, .24), 0)
			p.StrokePolyline(path[:], width+2, s.Hex("#fffefa"))
		}
		p.StrokePolyline(path[:], width, ink)
		if n == 1 || i == a.probeSlot.Peek() {
			p.Fill(ui.Rect{X: path[0][0] - 4, Y: path[0][1] - 4, W: 8, H: 8}, ink, 4)
		}
		if n > 1 {
			label := p.ShapeText(fmt.Sprint(i+1), s.FontSize(11), 0)
			x := (path[0][0]+path[2][0])/2 - label.Width/2
			y := min(path[0][1], path[2][1]) - 16
			below := max(path[0][1], path[2][1]) + 3
			if y < bed.y || first.y < plotHomeY && below+14 < bed.y+bed.size*bed.scale {
				y = below
			}
			if label.Width+1 <= float32(probeSideMM+a.probeGap.Peek())*bed.scale || i == a.probeSlot.Peek() {
				p.Fill(ui.Rect{X: x - 1, Y: y, W: label.Width + 2, H: 14}, s.Hex("#fffefa"), 2)
				p.Text(label, x, y, ink)
			}
		}
	}
	if d := a.probeDrag; d != nil && d.moved {
		q := a.probePoint()
		label := p.ShapeText(fmt.Sprintf("起点 X %.3f  Y %.3f mm", q.x, q.y), s.FontSize(12), 0)
		r := a.canvas.Bounds()
		box := ui.Rect{X: r.X + 6, Y: r.Y + 6, W: label.Width + 16, H: 24}
		at := previewPoint(q, bed.x, bed.y, bed.scale, bed.size)
		if at[1] < box.Y+box.H+probeSideMM*bed.scale+6 {
			box.Y = r.Y + r.H - box.H - 6
		}
		p.Fill(box, s.Hex("#173143"), 5)
		p.Text(label, box.X+8, box.Y+4, s.Hex("#ffffff"))
	}
}

func (a *appState) selectProbePen(i int) {
	if a.calibrationLocked() || i == a.probeSlot.Peek() {
		return
	}
	a.invalidateContact()
	a.measured.Set(nil)
	a.probeSlot.Set(i)
	pen := a.probePens.Peek()[i]
	a.status.Set(fmt.Sprintf("已选 %s · 第 %d 框。设备未移动", pen.color.label(), i+1))
}

func probeRowControls(a *appState) {
	ui.Show(a.rowActive, func() {
		ui.Text(func() string {
			if a.changingPen.Get() {
				return fmt.Sprintf("已锁定第 %d 框 · 请勿移动画纸", a.probeSlot.Get()+1)
			}
			return fmt.Sprintf("%d 支笔 · 选择当前装好的画笔", a.rowCount())
		}).Style(s.FontWeight(s.Semibold))
		ui.Dynamic(func() {
			for i, pen := range a.probePens.Get() {
				current := func() bool { return a.probeSlot.Get() == i }
				ui.ButtonBase().Role(ui.RoleToggleButton).Label("装入 "+pen.color.label()).Checked(current).Style(s.Height(32), s.Padding(4, 8), s.Gap(7), s.Align(s.Center), s.Radius(5), s.Background(s.Palette.Surface), s.Hover(s.Background(s.Palette.SurfaceHover)), s.Checked(s.Background(s.Palette.Selection))).Disabled(a.calibrationLocked).OnClick(func() {
					a.selectProbePen(i)
				}).Children(func() {
					ui.Box().Style(s.Width(14), s.Height(14), s.Background(s.Hex(pen.color.Hex)), s.Radius(3), s.BorderColor(s.Palette.Border), s.BorderWidth(1))
					ui.Text(fmt.Sprintf("%d  %s", i+1, pen.color.label())).Style(checkboxLabelStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).Tooltip(pen.color.label())
					ui.Text(func() string {
						if current() {
							return "当前"
						}
						if !a.changingPen.Get() {
							return ""
						}
						r := a.colorRun
						for j := range r.index + 1 {
							if r.slot(j) == i {
								return "已绘"
							}
						}
						return "待绘"
					}).Style(checkboxLabelStyle, s.FontWeight(s.Semibold))
				})
			}
		})
		ui.Show(func() bool { return !a.changingPen.Get() && a.rowCount() > 1 }, func() {
			labeledNumber("方框间隔 mm", a.probeGap, 1, 30, .5, "相邻方框之间的净空；点击画布移动整排", a.calibrationLocked)
		})
		ui.Show(func() bool { return a.rowCount() > 1 && a.probeSlot.Get() >= 0 }, func() {
			ui.Text("画布突出当前笔，其余笔迹显示为浅灰。").Style(hintStyle)
		})
	})
}
