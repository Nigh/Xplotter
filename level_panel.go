package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type levelState struct {
	contactZ, contactOffset    *ui.Signal[float64]
	contacts                   *ui.Signal[contactSeries]
	zResolution                *ui.Signal[float64]
	calibrationZ               *ui.Signal[float64]
	sampleIndex                *ui.Signal[int]
	depths, appliedDepths      *ui.Signal[depthSelection]
	entries                    *ui.Memo[levelEntries]
	level, levelBox, lastLevel *ui.Signal[levelMap]
	levelCounts                [25]*ui.Signal[string]
	levelDrag                  struct {
		start ui.Point
		box   levelMap
		x, y  int // -1: lower edge, +1: upper edge, 0: move
	}
}

func (a *appState) initLevel(settings appSettings) {
	m := settings.Level
	a.contactZ = ui.NewSignal(-1.0)
	a.contacts = ui.NewSignal(contactSeries{})
	a.contactOffset = ui.NewSignal(settings.ScanOffset)
	a.zResolution = ui.NewSignal(settings.ZResolution)
	a.calibrationZ = ui.NewSignal(settings.PenDownZ)
	a.sampleIndex = ui.NewSignal(12)
	a.depths = ui.NewSignal(settings.Depths)
	a.appliedDepths = ui.NewSignal(settings.Depths)
	if m.W != 0 {
		a.calibrationZ.Set(m.BaseZ)
		a.calibrationMode.Set(readLadder)
	}
	box := m
	if !m.valid() {
		m = levelMap{}
		b, _ := plotBounds(defaultPlotConfig())
		box = levelMap{X: (b.minX + b.maxX - 200) / 2, Y: (b.minY + b.maxY - 200) / 2, W: 200, H: 200}
	}
	box = levelMap{X: box.X, Y: box.Y, W: box.W, H: box.H}
	a.level = ui.NewSignal(m)
	a.levelBox = ui.NewSignal(box)
	reset := func() { a.contactZ.Set(-1); a.contacts.Set(contactSeries{}) }
	ui.Watch(a.levelBox.Get, func(_, _ levelMap) { reset() })
	ui.Watch(a.surfaceReady.Get, func(_, _ bool) { reset() })
	ui.Watch(a.contacts.Get, func(_, _ contactSeries) {
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
	a.lastLevel = ui.NewSignal(m)
	for i := range a.levelCounts {
		text := ""
		if m.W > 0 {
			text = strconv.Itoa(m.Counts[i])
		}
		a.levelCounts[i] = ui.NewSignal(text)
	}
	a.entries = ui.NewMemo(a.levelEntries)
	ui.Watch(a.calibrationZ.Get, func(_, _ float64) { a.penHeightsConfirmed.Set(false) })
}

func (a *appState) levelFrame() levelMap {
	m := a.levelBox.Get()
	m.Lines, m.StepTicks, m.SpanTicks = 17, 5, 80
	return m
}

// Entries belong to the output, even if the next frame has already moved.
func (a *appState) rememberLevel(m levelMap) {
	if m.W == 0 {
		return
	}
	a.lastLevel.Set(m)
	a.depths.Set(depthSelection{})
	a.sampleIndex.Set(12)
	a.calibrationMode.Set(readLadder)
	for _, count := range a.levelCounts {
		count.Set("")
	}
}

func (a *appState) calibrationLocked() bool {
	return a.busy.Get() || a.sdActive.Get() || a.exporting.Get()
}

func levelControls(a *appState) {
	locked := a.calibrationLocked
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.Button("绘制图样").Disabled(func() bool { return locked() || a.calibrationMode.Get() == drawLadder }).OnClick(func() { a.calibrationMode.Set(drawLadder) })
		ui.Button("录入与选档").Disabled(func() bool { return locked() || a.lastLevel.Get().W == 0 || a.calibrationMode.Get() == readLadder }).OnClick(func() { a.calibrationMode.Set(readLadder) })
		ui.Button("验证笔压").Disabled(func() bool { return locked() || !a.levelActive() || a.calibrationMode.Get() == verifyPressure }).OnClick(func() { a.calibrationMode.Set(verifyPressure) })
	})
	ui.Show(func() bool { return a.calibrationMode.Get() == drawLadder }, func() {
		ui.Text("1 · 绘制 5 × 5 校准图样").Style(s.FontWeight(s.Semibold))
		ui.Text("拖动选框移动，拖动四角缩放。调整选框会重置试画记录。").Style(hintStyle)
		levelFrameFields(a)
		contactControls(a)
		labeledNumber("上下偏移 mm", a.contactOffset, 0, 1, .005, "在五点最低和最高 Z 两端各扩展此距离", locked)
		labeledNumber("Z 分辨率 mm", a.zResolution, .005, .1, .005, "按设备实际可重复的最小 Z 步距设置，不是 G-code 小数位数", locked)
		ui.Show(func() bool { return a.contacts.Get().Count == 0 }, func() {
			labeledNumber("手动最低 Z mm", a.calibrationZ, 0, 89.6, .005, "不试画时按手动最低 Z 向上扫描 0.4 mm", locked)
		})
		ui.Text(a.scanDescription).Style(hintStyle)
	})
	ui.Show(func() bool { return a.calibrationMode.Get() == readLadder }, func() {
		ui.Text("2 · 录入连续出墨线数").Style(s.FontWeight(s.Semibold))
		ui.Text(func() string {
			m := a.lastLevel.Get()
			return fmt.Sprintf("左下角 (%.2f, %.2f) · %.2f × %.2f mm\n最低 Z %.3f mm", m.X, m.Y, m.W, m.H, m.BaseZ)
		}).Style(hintStyle)
		calibrationGrid(a)
		ui.Text("3 · 在右侧选择 1–4 档笔压").Style(s.FontWeight(s.Semibold))
		ui.Text(a.calibrationHint).Style(hintStyle)
		ui.PrimaryButton("应用调平与笔压").Disabled(func() bool { return locked() || a.calibrationProblem() != "" || a.calibrationApplied() }).OnClick(a.applyCalibration)
	})
	ui.Show(func() bool { return a.calibrationMode.Get() == verifyPressure }, func() {
		ui.Text("验证已应用的笔压").Style(s.FontWeight(s.Semibold))
		ui.Text("从左到右由重到轻。拖到纸面空白处，使用绘制或导出功能。圆和排线均启用调平。").Style(hintStyle)
		b, _ := plotBounds(defaultPlotConfig())
		labeledSlider("X", a.scanX, 0, 1, .001, func(v float64) string {
			return fmt.Sprintf("%.2f mm", scanFrame(b, int(a.pressureCount.Get()), v, 0).minX)
		}, "验证框左边缘", locked)
		labeledSlider("Y", a.scanY, 0, 1, .001, func(v float64) string { return fmt.Sprintf("%.2f mm", scanFrame(b, 1, 0, v).minY) }, "验证框下边缘", locked)
	})
	ui.Show(a.levelActive, func() {
		ui.Text(func() string {
			d := a.appliedDepths.Get()
			var depths []string
			for i := range d.Count {
				depths = append(depths, fmt.Sprintf("%.3f", float64(d.Ticks[i])*.005))
			}
			return "已应用深度 mm · " + strings.Join(depths, " / ")
		}).Style(hintStyle)
	})
	ui.Button("清除校准数据").Disabled(func() bool { return locked() || a.lastLevel.Get().W == 0 }).OnClick(a.clearCalibration)
}

func levelFrameFields(a *appState) {
	locked := a.calibrationLocked
	b, _ := plotBounds(defaultPlotConfig())
	field := func(label string, lo, hi float64, get func(levelMap) float64, set func(*levelMap, float64)) {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.Grow(1))
			entry := ui.NewSignal(get(a.levelBox.Peek()))
			input := ui.NumberInput(entry, lo, hi, .01).Label(label).Disabled(locked)
			input.OnChange(func() {
				m := a.levelBox.Peek()
				set(&m, entry.Peek())
				m.X = min(m.X, b.maxX-m.W)
				m.Y = min(m.Y, b.maxY-m.H)
				a.levelBox.Set(m)
			})
			input.OnFocusLeave(func() { entry.Set(get(a.levelBox.Peek())) })
			ui.Watch(func() float64 { return get(a.levelFrame()) }, func(v, _ float64) {
				if !input.FocusWithin() {
					entry.Set(v)
				}
			})
		})
	}
	field("宽度 mm", levelMinW, b.maxX-b.minX, func(m levelMap) float64 { return m.W }, func(m *levelMap, v float64) { m.W = v })
	field("高度 mm", levelMinH, b.maxY-b.minY, func(m levelMap) float64 { return m.H }, func(m *levelMap, v float64) { m.H = v })
	field("左下角 X mm", b.minX, b.maxX-levelMinW, func(m levelMap) float64 { return m.X }, func(m *levelMap, v float64) { m.X = v })
	field("左下角 Y mm", b.minY, b.maxY-levelMinH, func(m levelMap) float64 { return m.Y }, func(m *levelMap, v float64) { m.Y = v })

}

func (a *appState) drawLevelFrame(p *ui.Painter, bed previewBedLayout) {
	m := a.levelFrame()
	corner := previewPoint(point{m.X, m.Y + m.H}, bed.x, bed.y, bed.scale, bed.size)
	box := ui.Rect{X: corner[0], Y: corner[1], W: float32(m.W) * bed.scale, H: float32(m.H) * bed.scale}
	ink := s.Hex("#267cad")
	p.Border(box, ink, 1.5, 0)
	for i := range 5 {
		start := contactCorner(m, i)
		top := previewPoint(point{start.x, start.y + 14}, bed.x, bed.y, bed.scale, bed.size)
		color := s.Hex("#82919c")
		if i < a.contacts.Peek().Count {
			color = s.Hex("#20835f")
		} else if i == a.contacts.Peek().Count {
			color = s.Hex("#c56213")
		}
		p.Border(ui.Rect{X: top[0], Y: top[1], W: 8 * bed.scale, H: 14 * bed.scale}, color, 1.5, 0)
	}
	for _, x := range [...]float32{box.X, box.X + box.W} {
		for _, y := range [...]float32{box.Y, box.Y + box.H} {
			h := ui.Rect{X: x - 5, Y: y - 5, W: 10, H: 10}
			p.Fill(h, s.Palette.Background, 2)
			p.Border(h, ink, 2, 2)
		}
	}
}

func (a *appState) handleLevelPointer(ev ui.PointerEvent) {
	d := &a.levelDrag
	cfg := defaultPlotConfig()
	bed := a.previewBed(a.canvas.Bounds(), cfg.BedSize)
	if bed.scale <= 0 || a.busy.Peek() || a.sdActive.Peek() || ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel {
		d.box = levelMap{}
		return
	}
	switch ev.Kind {
	case ui.PointerPress:
		d.box = levelMap{}
		if ev.Button != 0 {
			return
		}
		m := a.levelBox.Peek()
		pos := point{float64((ev.Window.X - bed.x) / bed.scale), float64(bed.size - (ev.Window.Y-bed.y)/bed.scale)}
		edge := func(v, lo, size float64) int {
			tol := min(10/float64(bed.scale), size/3)
			if math.Abs(v-lo) <= tol {
				return -1
			}
			if math.Abs(v-lo-size) <= tol {
				return 1
			}
			return 0
		}
		d.x, d.y = edge(pos.x, m.X, m.W), edge(pos.y, m.Y, m.H)
		if d.x == 0 || d.y == 0 {
			if !pointInRect(rect{m.X, m.Y, m.X + m.W, m.Y + m.H}, pos) {
				return
			}
			d.x, d.y = 0, 0
		}
		d.start, d.box = ev.Window, m
	case ui.PointerMove:
		m := d.box
		if m.W == 0 {
			return
		}
		b, _ := plotBounds(cfg)
		axis := func(start, size, lo, hi, minimum float64, edge int, pixels float32) (float64, float64) {
			delta := math.Round(float64(pixels/bed.scale)*100) / 100
			switch edge {
			case -1:
				end := start + size
				size = max(minimum, min(end-lo, size-delta))
				return max(lo, end-size), size
			case 1:
				return start, max(minimum, min(hi-start, size+delta))
			default:
				return max(lo, min(hi-size, start+delta)), size
			}
		}
		m.X, m.W = axis(m.X, m.W, b.minX, b.maxX, levelMinW, d.x, ev.Window.X-d.start.X)
		m.Y, m.H = axis(m.Y, m.H, b.minY, b.maxY, levelMinH, d.y, d.start.Y-ev.Window.Y)
		a.levelBox.Set(m)
	}
}
