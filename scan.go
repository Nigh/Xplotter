package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	scanRadius = 5.0
	scanPitch  = 15.0
	scanHeight = 16.0 // 4 mm digits, 2 mm gap, 10 mm circle
)

type scanState struct {
	editorTab               *ui.Signal[int]
	scanning                *ui.Memo[bool]
	scanDescending          *ui.Signal[bool]
	lastScan                *ui.Signal[scanRun]
	scanPicks               [16]*ui.Signal[bool]
	scanCount, scanX, scanY *ui.Signal[float64]
	scanDragging            bool
	scanGrab                point
}

func (a *appState) initScan() {
	a.editorTab = ui.NewSignal(0)
	a.scanning = ui.NewMemo(func() bool { return a.editorTab.Get() == 1 })
	a.lastScan = ui.NewSignal(scanRun{})
	for i := range a.scanPicks {
		a.scanPicks[i] = ui.NewSignal(false)
	}
	a.scanDescending = ui.NewSignal(false)
	a.scanCount = ui.NewSignal(8.0)
	a.scanX, a.scanY = ui.NewSignal(.5), ui.NewSignal(.5)
}

func scanLimit(bounds rect) int {
	if bounds.maxY-bounds.minY < scanHeight {
		return 0
	}
	return int((bounds.maxX - bounds.minX + 5) / scanPitch)
}

func scanZ(start float64, i int, descending bool) float64 {
	if descending {
		i = -i
	}
	return start + float64(i)/20
}

// Fractions of the remaining space keep the whole frame on paper as N changes.
func scanFrame(bounds rect, n int, x, y float64) rect {
	w := float64(n)*scanPitch - 5
	left := bounds.minX + x*(bounds.maxX-bounds.minX-w)
	bottom := bounds.minY + y*(bounds.maxY-bounds.minY-scanHeight)
	return rect{left, bottom, left + w, bottom + scanHeight}
}

func scanControls(a *appState) {
	bounds, _ := plotBounds(defaultPlotConfig())
	type pressureRange struct {
		active, descending bool
		count              float64
	}
	ui.Watch(func() pressureRange {
		return pressureRange{a.scanning.Get(), a.scanDescending.Get(), a.scanCount.Get()}
	}, func(_, _ pressureRange) {
		a.penHeightsConfirmed.Set(false)
		a.scanDragging = false
	})
	tabs := ui.Tabs(a.editorTab, "图像处理", "笔压调试")
	for i := range 2 {
		tabs.Choice(i).Disabled(a.busy)
	}
	ui.Show(a.scanning.Get, func() {
		ui.Text("从落笔 Z 开始，从左到右每圆变化 0.05 mm。调试时暂停图像导入。").Style(hintStyle)
		labeledSlider("圆的数量", a.scanCount, 1, float64(scanLimit(bounds)), 1, func(v float64) string {
			return fmt.Sprintf("%.0f 个", v)
		}, "圆直径 10 mm，间隔 5 mm", a.busy.Get)
		ui.Switch(a.scanDescending, "逐渐加压").Disabled(a.busy)
		ui.Text(func() string {
			if a.scanDescending.Get() {
				return "从当前落笔高度逐渐加压 · 每圆 Z 降低 0.05 mm"
			}
			return "从当前落笔高度逐渐减压 · 每圆 Z 升高 0.05 mm"
		}).Style(hintStyle)
		ui.Text(func() string {
			start := a.penDownZ.Get()
			end := scanZ(start, int(a.scanCount.Get())-1, a.scanDescending.Get())
			return fmt.Sprintf("首圆 Z %.2f · 末圆 Z %.2f mm\n编号统一用 Z %.2f mm", start, end, min(start, end))
		}).Style(hintStyle)
		ui.Text("拖动绘制框，或调整左下角坐标。").Style(hintStyle)
		labeledSlider("X", a.scanX, 0, 1, .001, func(v float64) string {
			return fmt.Sprintf("%.2f mm", scanFrame(bounds, int(a.scanCount.Get()), v, 0).minX)
		}, "绘制框左边缘", a.busy.Get)
		labeledSlider("Y", a.scanY, 0, 1, .001, func(v float64) string {
			return fmt.Sprintf("%.2f mm", scanFrame(bounds, 1, 0, v).minY)
		}, "绘制框下边缘", a.busy.Get)
		scanSelection(a)
	})
}

// Keep the numbers tied to the job sent to the printer, not later editor changes.
type scanRun struct {
	start      float64
	count      int
	descending bool
}

func (a *appState) scanSnapshot() scanRun {
	if !a.scanning.Peek() {
		return scanRun{}
	}
	return scanRun{a.penDownZ.Peek(), int(a.scanCount.Peek()), a.scanDescending.Peek()}
}

func (a *appState) rememberScan(run scanRun) {
	if run.count == 0 {
		return
	}
	a.lastScan.Set(run)
	for _, pick := range a.scanPicks {
		pick.Set(false)
	}
}

func scanSelection(a *appState) {
	ui.Text("按圆号选取笔压").Style(s.FontWeight(s.Semibold))
	ui.Show(func() bool { return a.lastScan.Get().count == 0 }, func() {
		ui.Text("绘制或导出调试图样后，可按纸面编号选择 1–4 档笔压。").Style(hintStyle)
	})
	ui.Show(func() bool { return a.lastScan.Get().count > 0 }, func() {
		ui.Text(func() string {
			r := a.lastScan.Get()
			return fmt.Sprintf("上次输出：%d 个圆 · Z %.2f 至 %.2f mm", r.count, r.start, scanZ(r.start, r.count-1, r.descending))
		}).Style(hintStyle)
		count := ui.NewMemo(func() int {
			n := 0
			for _, pick := range a.scanPicks {
				if pick.Get() {
					n++
				}
			}
			return n
		})
		ui.Row().Style(s.Wrap(true), s.Gap(8)).Children(func() {
			for i, pick := range a.scanPicks {
				ui.Show(func() bool { return i < a.lastScan.Get().count }, func() {
					ui.Checkbox(pick, fmt.Sprintf("%d 号", i+1)).Style(s.Width(68)).Disabled(func() bool { return !pick.Get() && count.Get() >= 4 })
				})
			}
		})
		ui.Text("最多选 4 个。应用后按笔压从强到弱均分灰度，替换现有档位。").Style(hintStyle)
		ui.PrimaryButton("应用").Disabled(func() bool { return count.Get() == 0 || a.busy.Get() || a.sdActive.Get() }).OnClick(a.applyScan)
	})
}

func (a *appState) applyScan() {
	r := a.lastScan.Peek()
	var heights [4]float64
	n := 0
	for j := range r.count {
		i := j
		if r.descending {
			i = r.count - 1 - j
		}
		if a.scanPicks[i].Peek() {
			if n == len(heights) {
				return
			}
			heights[n] = scanZ(r.start, i, r.descending)
			n++
		}
	}
	if n == 0 {
		return
	}
	if !validPenHeights(heights[n-1], a.penUpZ.Peek(), defaultPlotConfig().BedSize) {
		a.editorError.Set("所选笔压需要更高的抬笔 Z，请至少留出 0.5 mm")
		return
	}
	a.penDownZ.Set(heights[0])
	a.pressureCount.Set(float64(n))
	for i := range n {
		if i > 0 {
			a.extraZ[i-1].Set(heights[i])
		}
		a.pressureGray[i].Set(pressureGrayAt(i, n))
	}
	a.penHeightsConfirmed.Set(false)
	a.editorError.Set("")
	a.editorTab.Set(0)
	a.openMachine.Set(true)
	a.status.Set(fmt.Sprintf("已应用 %d 档笔压，请重新确认落笔和抬笔高度", n))
}

func (a *appState) scanPreview(cfg plotConfig) (plotPreview, error) {
	cfg.PenDownZ, cfg.PenUpZ = a.penDownZ.Get(), a.penUpZ.Get()
	return pressureScan(cfg, int(a.scanCount.Get()), a.scanDescending.Get(), a.scanX.Get(), a.scanY.Get())
}

// Single-stroke digits on a 2 × 4 mm grid, in machine coordinates.
var scanDigits = [...][]point{
	{{0, 0}, {0, 4}, {2, 4}, {2, 0}, {0, 0}},
	{{0, 3}, {1, 4}, {1, 0}},
	{{0, 4}, {2, 4}, {2, 2}, {0, 2}, {0, 0}, {2, 0}},
	{{0, 4}, {2, 4}, {1, 2}, {2, 2}, {2, 0}, {0, 0}},
	{{0, 4}, {0, 2}, {2, 2}, {2, 4}, {2, 0}},
	{{2, 4}, {0, 4}, {0, 2}, {2, 2}, {2, 0}, {0, 0}},
	{{2, 4}, {0, 4}, {0, 0}, {2, 0}, {2, 2}, {0, 2}},
	{{0, 4}, {2, 4}, {0, 0}},
	{{0, 2}, {0, 4}, {2, 4}, {2, 0}, {0, 0}, {0, 2}, {2, 2}},
	{{2, 2}, {0, 2}, {0, 4}, {2, 4}, {2, 0}, {0, 0}},
}

func pressureScan(cfg plotConfig, n int, descending bool, x, y float64) (plotPreview, error) {
	if err := validateConfig(cfg); err != nil {
		return plotPreview{}, err
	}
	bounds, ok := plotBounds(cfg)
	if !ok || n < 1 || n > scanLimit(bounds) || !(x >= 0 && x <= 1 && y >= 0 && y <= 1) {
		return plotPreview{}, errors.New("笔压调试图样超出绘制区，请减少圆的数量或调整位置")
	}
	end := scanZ(cfg.PenDownZ, n-1, descending)
	if end < 0 {
		return plotPreview{}, errors.New("末圆 Z 低于 0 mm，请提高起始 Z 或减少圆的数量")
	}
	for _, z := range [...]float64{cfg.PenDownZ, end} {
		check := cfg
		check.PenDownZ = z
		if err := validateDrawingHeights(check); err != nil {
			return plotPreview{}, fmt.Errorf("笔压调试 Z %.2f mm 不安全：%w", z, err)
		}
	}
	frame := scanFrame(bounds, n, x, y)
	v := plotPreview{Config: cfg}
	add := func(line []point, z float64, hatch bool) {
		v.Paths = append(v.Paths, line)
		v.PathZ = append(v.PathZ, z)
		v.SegmentsBefore += len(line) - 1
		if hatch {
			v.HatchPaths = append(v.HatchPaths, line)
		} else {
			v.ContourPaths = append(v.ContourPaths, line)
		}
	}
	spacing := max(.5, cfg.PenWidth*1.5)
	rows := int((scanRadius - .5) / spacing)
	cy := frame.maxY - scanRadius
	for i := range n {
		cx := frame.minX + scanRadius + scanPitch*float64(i)
		z := scanZ(cfg.PenDownZ, i, descending)
		circle := make([]point, 65)
		for j := range 64 {
			sin, cos := math.Sincos(float64(j) * math.Pi / 32)
			circle[j] = point{cx + scanRadius*cos, cy + scanRadius*sin}
		}
		circle[64] = circle[0]
		add(circle, z, false)
		for row := rows; row >= -rows; row-- {
			dy := float64(row) * spacing
			dx := math.Sqrt(scanRadius*scanRadius - dy*dy)
			if row%2 != 0 {
				dx = -dx
			}
			// Rotate each chord and its row offset together to keep spacing uniform.
			u, v := (dx+dy)/math.Sqrt2, (dx-dy)/math.Sqrt2
			add([]point{{cx - u, cy - v}, {cx + v, cy + u}}, z, true)
		}
		// The strongest pressure in the sweep keeps numbers legible even
		// when the corresponding test circle does not reach the paper.
		label := strconv.Itoa(i + 1)
		left := cx - float64(3*len(label)-1)/2
		for j, digit := range label {
			glyph := scanDigits[digit-'0']
			line := make([]point, len(glyph))
			for k, p := range glyph {
				line[k] = point{left + float64(3*j) + p.x, frame.minY + p.y}
			}
			add(line, min(cfg.PenDownZ, end), false)
		}
	}
	v.SegmentsAfter = v.SegmentsBefore
	// Preserve calibration geometry even when automatic arc fitting is enabled.
	v.ArcPaths = make([][]fittedArc, len(v.Paths))
	return v, nil
}

func (a *appState) drawScanFrame(p *ui.Painter, bed previewBedLayout) {
	bounds, _ := plotBounds(defaultPlotConfig())
	frame := scanFrame(bounds, int(a.scanCount.Peek()), a.scanX.Peek(), a.scanY.Peek())
	corner := previewPoint(point{frame.minX, frame.maxY}, bed.x, bed.y, bed.scale, bed.size)
	box := ui.Rect{X: corner[0], Y: corner[1], W: float32(frame.maxX-frame.minX) * bed.scale, H: scanHeight * bed.scale}
	p.Border(box, s.Hex("#267cad"), 1.5, 0)
}

func (a *appState) handleScanPointer(ev ui.PointerEvent) {
	cfg := defaultPlotConfig()
	bed := a.previewBed(a.canvas.Bounds(), cfg.BedSize)
	if bed.scale <= 0 || a.busy.Peek() {
		a.scanDragging = false
		return
	}
	bounds, _ := plotBounds(cfg)
	frame := scanFrame(bounds, int(a.scanCount.Peek()), a.scanX.Peek(), a.scanY.Peek())
	pos := point{float64((ev.Window.X - bed.x) / bed.scale), float64(bed.size - (ev.Window.Y-bed.y)/bed.scale)}
	switch ev.Kind {
	case ui.PointerPress:
		a.scanDragging = ev.Button == 0 && pointInRect(frame, pos)
		if a.scanDragging {
			a.scanGrab = point{pos.x - frame.minX, pos.y - frame.minY}
		}
	case ui.PointerMove:
		if a.scanDragging {
			freeX := bounds.maxX - bounds.minX - (frame.maxX - frame.minX)
			freeY := bounds.maxY - bounds.minY - scanHeight
			if freeX > 0 {
				a.scanX.Set(max(0, min(1, (pos.x-a.scanGrab.x-bounds.minX)/freeX)))
			}
			if freeY > 0 {
				a.scanY.Set(max(0, min(1, (pos.y-a.scanGrab.y-bounds.minY)/freeY)))
			}
		}
	case ui.PointerRelease, ui.PointerCancel:
		a.scanDragging = false
	}
}
