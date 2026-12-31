package main

import (
	"fmt"
	"math"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A click on a multi-pen box selects a pen. Dragging any box moves the
// entire row without changing the mounted pen or issuing a motion command.
type probeDrag struct {
	start, origin point
	slot          int
	moved         bool
}

func (a *appState) handleProbePointer(ev ui.PointerEvent, pos point, bounds rect, scale float64) {
	n, gap := a.rowCount(), a.probeGap.Peek()
	width := float64(n-1)*(probeSideMM+gap) + probeSideMM
	if ev.Kind == ui.PointerPress {
		a.probeDrag = nil
		if ev.Button != 0 {
			return
		}
		if width > bounds.maxX-bounds.minX {
			a.status.Set("整排方框过宽，请缩小间隔")
			return
		}
		d := &probeDrag{start: pos, origin: a.rowOrigin(), slot: -1}
		// The start dot itself reaches 4 DIP outside a 5 mm box. Prefer
		// the nearest box when the hit margins overlap at fit-to-page zoom.
		best := 4 / scale
		for i := range n {
			box, err := probeRowBounds(rowPoint(d.origin, gap, i), 1, gap)
			if err != nil {
				continue
			}
			dist := math.Hypot(max(0, box.minX-pos.x, pos.x-box.maxX), max(0, box.minY-pos.y, pos.y-box.maxY))
			if dist < best {
				d.slot, best = i, dist
			}
		}
		if d.slot < 0 && !pointInRect(bounds, pos) {
			a.status.Set("试画正方形超出绘制区，请重新选点")
			return
		}
		a.probeDrag = d
		return
	}
	d := a.probeDrag
	if d == nil {
		return
	}
	if ev.Kind == ui.PointerCancel {
		a.probeDrag = nil
		if d.moved {
			a.positionRow(d.origin)
			a.canvas.Repaint()
			a.status.Set("已取消拖动，设备未移动")
		}
		return
	}
	if ev.Kind == ui.PointerRelease {
		a.probeDrag = nil
	}
	dx, dy := pos.x-d.start.x, pos.y-d.start.y
	if !d.moved && (dx*dx+dy*dy)*scale*scale < 4 {
		if ev.Kind != ui.PointerRelease {
			return
		}
		if n > 1 && d.slot >= 0 {
			a.selectProbePen(d.slot)
			return
		}
		if !pointInRect(bounds, d.start) {
			return
		}
		pos = d.start
	} else {
		d.moved = true
		if d.slot >= 0 {
			// Drag the physical box, not its start corner. Near the top/right
			// edge a clicked start may have made the square extend inward.
			axis := func(start, delta, lo, hi, size float64) float64 {
				flipped := start+probeSideMM > hi
				if flipped {
					start -= probeSideMM
				}
				v := max(lo, min(hi-size, start+delta))
				if flipped && v+2*probeSideMM > hi {
					return v + probeSideMM
				}
				return v
			}
			pos.x = axis(d.origin.x, dx, bounds.minX, bounds.maxX, width)
			pos.y = axis(d.origin.y, dy, bounds.minY, bounds.maxY, probeSideMM)
		}
	}
	right, top := bounds.maxX, bounds.maxY
	if n > 1 {
		right -= width
	}
	if d.moved && d.slot < 0 {
		right, top = bounds.maxX-width, bounds.maxY-probeSideMM
	}
	first := point{commandZ(max(bounds.minX, min(right, pos.x))), commandZ(max(bounds.minY, min(top, pos.y)))}
	if problem := a.rowProblem(first); problem != "" {
		a.status.Set(problem)
		return
	}
	a.positionRow(first)
	if d.moved {
		a.canvas.Repaint()
	}
	if ev.Kind == ui.PointerRelease {
		a.status.Set("已选试画起点，设备未移动")
	}
}

func probeCanvasTools(a *appState) {
	ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
		ui.Text(func() string {
			if a.inPressureLab() {
				if z := a.labContact.Get(); z >= 0 {
					return fmt.Sprintf("试画接触 Z %.3f · 已选 %d 档", z, a.sampleDepths().Count)
				}
				return "拖动橙框定位 · 样线自上向下加重"
			}
			if problem := a.rowProblem(a.rowOrigin()); problem != "" {
				return problem
			}
			if a.rowCount() > 1 {
				if a.probeSlot.Get() < 0 {
					return fmt.Sprintf("共 %d 框 · 点击选笔，拖动整排", a.rowCount())
				}
				return fmt.Sprintf("当前第 %d / %d 框 · 净间隔 %.1f mm", a.probeSlot.Get()+1, a.rowCount(), a.probeGap.Get())
			}
			return "橙点为起点 · 5 × 5 mm"
		}).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.TextColor(func() s.Color {
			if a.rowProblem(a.rowOrigin()) != "" {
				return s.Palette.Danger
			}
			return sectionColor
		}))
		ui.Show(func() bool { return a.inPressureLab() && a.labContact.Get() >= 0 }, func() {
			ui.Button("对照选档").OnClick(a.revealSamples)
		}, func() {
			ui.Button("查看试画").OnClick(a.revealProbe)
		})
	})
	ui.Effect(func() {
		if a.inPressureLab() {
			a.samples.profile(a.labSettings())
			if a.canvas.Valid() {
				a.canvas.Repaint()
			}
		}
	})
}

// No descent on selection or positioning. A long approach needs its own
// clearance check; the last 2 mm and final contact stay under jog control.
func approachControls(a *appState) {
	ui.Show(func() bool { return a.atContactStart() && a.contactZ.Get() < 0 }, func() {
		ui.Text(func() string {
			z := a.machineZ.Get()
			if z == 0 {
				return "已到 Z 0。若仍未触纸，请检查画笔装夹高度。"
			}
			return fmt.Sprintf("下次下降目标 Z %.3f mm。近纸面最多点动 1 mm，微调建议用 0.1 mm 或更小步长。", z-parseStep(a.jogStep.Get()))
		}).Style(hintStyle)
		target := func() float64 { return commandZ(a.probeLift() + 2) }
		ui.Show(func() bool {
			return a.atContactStart() && a.machineZ.Get() > target() && a.contactZ.Get() < 0 && a.measured.Get() == nil
		}, func() {
			checked := ui.NewSignal(false)
			ui.Watch(func() [4]float64 {
				return [4]float64{a.machineX.Get(), a.machineY.Get(), a.machineZ.Get(), target()}
			}, func(_, _ [4]float64) { checked.Set(false) })
			ui.Checkbox(checked, "已核对装夹，快速下降全程不触纸").Style(checkboxLabelStyle)
			ui.Button(func() string {
				return fmt.Sprintf("快速靠近至 Z %.3f mm", target())
			}).Disabled(func() bool { return !checked.Get() || !a.atContactStart() }).OnClick(func() {
				if checked.Peek() && a.atContactStart() && target() < a.machineZ.Peek() {
					a.jog("Z", target()-a.machineZ.Peek())
				}
			})
		})
	})
}

// Explicit opt-in only. Keep all visible layers and their borders in the
// same coordinate system; never resize an image merely by entering a probe.
func (a *appState) reserveProbeStrip() {
	if !a.adjustingContact() || a.calibrationLocked() || len(a.layers) == 0 || a.allHidden() {
		return
	}
	b, _ := plotBounds(defaultPlotConfig())
	w := probeSideMM + float64(a.rowCount()-1)*(probeSideMM+a.probeGap.Peek())
	if w > b.maxX-b.minX {
		a.status.Set("方框过多，请先缩小间隔")
		return
	}
	a.saveLayer()
	frame := a.activeLayer().outer()
	if scene := a.snapshotScene(); scene != nil {
		frame = scene.frame
	}
	bottom := b.minY + probeSideMM + probeClearance + 1
	factor := min(1, (b.maxX-b.minX)/frame.w, (b.maxY-bottom)/frame.h)
	for _, l := range a.layers {
		if !l.hidden && (max(l.w, l.h)*factor < .1 || isRectangle(l.src) && min(l.w, l.h)*factor < .1) {
			a.status.Set("部分图层会小于 0.1 mm，请返回画布手动调整")
			return
		}
	}
	offset := a.plotConfig().placementOffset()
	x := (b.minX+b.maxX-frame.w*factor)/2 - offset.x
	y := (bottom+b.maxY-frame.h*factor)/2 - offset.y
	a.updatingLayers = true
	for i := range a.layers {
		l := &a.layers[i]
		if l.hidden {
			continue
		}
		l.x, l.y = x+(l.x-frame.x)*factor, y+(l.y-frame.y)*factor
		l.w, l.h = l.w*factor, l.h*factor
		if l.border.enabled {
			p := &l.border
			p.left, p.right, p.top, p.bottom = p.left*factor, p.right*factor, p.top*factor, p.bottom*factor
		}
	}
	a.activateLayer(a.selected.Peek())
	a.measured.Set(nil)
	a.positionRow(point{commandZ((b.minX + b.maxX - w) / 2), b.minY})
	a.editorTab.Set(0)
	a.resetPreviewZoom()
	a.status.Set(fmt.Sprintf("已为试画预留底边 · 画面缩放至 %.1f%%。核对排版后点「换纸调高」", factor*100))
}

func (a *appState) focusProbe() {
	if !a.testingSquare() || !a.canvas.Valid() {
		return
	}
	bounds, err := probeRowBounds(a.rowOrigin(), a.rowCount(), a.probeGap.Peek())
	if err != nil {
		a.status.Set(err.Error())
		return
	}
	if a.inPressureLab() {
		for _, path := range a.preview.Peek().Paths {
			for _, q := range path {
				bounds.minX, bounds.maxX = min(bounds.minX, q.x), max(bounds.maxX, q.x)
				bounds.minY, bounds.maxY = min(bounds.minY, q.y), max(bounds.maxY, q.y)
			}
		}
	}
	r := a.canvas.Bounds()
	fit := layoutPreviewBed(r, 256)
	if fit.scale <= 0 {
		return
	}
	scale := min(float64(r.W-44)/(bounds.maxX-bounds.minX+8), float64(r.H-44)/(bounds.maxY-bounds.minY+8))
	zoom := max(1, min(8, scale/float64(fit.scale)))
	a.previewPanX = 128 - zoom*(bounds.minX+bounds.maxX)/2
	a.previewPanY = 128 - zoom*(256-(bounds.minY+bounds.maxY)/2)
	a.previewZoom.Set(zoom)
	a.canvas.Repaint()
}

func (a *appState) pickSample(q point) {
	v, strip := a.preview.Peek(), a.labSettings()
	if a.calibrationLocked() || len(v.Paths) == 0 || strip.validate() != nil {
		return
	}
	i := int(math.Round((v.Paths[0][0].y - q.y) / strip.Spacing))
	if i < 0 || i >= len(v.Paths) || q.x < v.Paths[i][0].x-1 || q.x > v.Paths[i][1].x+1 {
		a.status.Set("接触位置已锁定。点击样线选档；需换位置时请点「重新测量接触 Z」")
		return
	}
	a.toggleLabLine(i + 1)
	a.revealSamples()
}

func (a *appState) revealSamples() {
	a.revealLab(&a.sampleSection)
}

// Match the paper's top-to-bottom numbering. Labels and selection dots are
// screen-sized, whereas the sample width always scales in physical mm.
func (a *appState) drawLabSamples(p *ui.Painter, bed previewBedLayout) {
	strip := a.labSettings()
	profile, _ := a.samples.profile(strip)
	selected := profile.Depths
	step := strip.stepTicks()
	for i, path := range a.preview.Peek().Paths {
		line := [2][2]float32{previewPoint(path[0], bed.x, bed.y, bed.scale, bed.size), previewPoint(path[1], bed.x, bed.y, bed.scale, bed.size)}
		ink := s.Hex("#173143")
		width := a.penWidth.Peek()
		j := slices.Index(selected.Ticks[:selected.Count], i*step)
		chosen := j >= 0 && a.labContact.Peek() >= 0
		if chosen {
			ink = s.Hex("#006b57")
			if w := profile.Widths[j]; w > 0 {
				width = w
			}
		}
		stroke := float32(width) * bed.scale
		if chosen {
			p.Fill(ui.Rect{X: line[0][0] - stroke/2 - 8, Y: line[0][1] - 2.5, W: 5, H: 5}, ink, 2.5)
		}
		p.StrokePolyline(line[:], stroke, ink)
		spacing := float32(strip.Spacing) * bed.scale
		if spacing >= 14 || spacing*5 >= 14 && (i+1)%5 == 0 {
			label := fmt.Sprint(i + 1)
			if chosen {
				label = fmt.Sprintf("%d · %d挡", i+1, selected.Count-j)
			}
			text := p.ShapeText(label, s.FontSize(11), 0)
			x := line[1][0] + stroke/2 + 5
			if x+text.Width > bed.x+bed.size*bed.scale || path[1].x < a.labX.Peek() {
				x = line[0][0] - stroke/2 - 12 - text.Width
			}
			p.Text(text, x, line[0][1]-7, ink)
		}
	}
}
