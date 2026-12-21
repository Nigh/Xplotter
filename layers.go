package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *appState) layersLocked() bool {
	// Running jobs own a snapshot; the editor prepares the next drawing.
	return a.scanning.Get()
}

func (a *appState) layersChanged() {
	a.updatingLayers = false
	a.layerRevision.Set(a.layerRevision.Peek() + 1)
	if a.canvas.Valid() {
		a.canvas.Repaint()
	}
}

func (a *appState) allHidden() bool {
	if a.layerRevision != nil {
		a.layerRevision.Get()
	}
	for _, l := range a.layers {
		if !l.hidden {
			return false
		}
	}
	return len(a.layers) > 0
}

func (a *appState) toggleLayer(i int) {
	if a.layersLocked() || a.selection[i] && len(a.selection) == 1 {
		return
	}
	a.saveLayer()
	if !a.selection[i] {
		a.selection[i] = true
		a.activateLayer(i)
		return
	}
	delete(a.selection, i)
	primary := a.selected.Peek()
	if i == primary {
		primary = 0
		for j := range a.selection {
			primary = max(primary, j)
		}
	}
	a.activateLayer(primary)
}

func (a *appState) toggleHidden(i int) {
	if a.layersLocked() {
		return
	}
	a.finishImageDrag(false)
	a.saveLayer()
	a.layers[i].hidden = !a.layers[i].hidden
	a.clipApproved.Set(false)
	a.outputReady = false
	a.layersChanged()
}

func (a *appState) moveLayers(step int) {
	if a.layersLocked() {
		return
	}
	a.finishImageDrag(false)
	a.saveLayer()
	primary := a.selected.Peek()
	start := 1
	if step > 0 {
		start = len(a.layers) - 2
	}
	for i := start; i >= 0 && i < len(a.layers); i -= step {
		j := i + step
		if !a.selection[i] || a.selection[j] {
			continue
		}
		a.layers[i], a.layers[j] = a.layers[j], a.layers[i]
		delete(a.selection, i)
		a.selection[j] = true
		if primary == i {
			primary = j
		}
	}
	a.activateLayer(primary)
}

func (a *appState) canAlign() bool {
	a.layerRevision.Get()
	n := 0
	for i := range a.selection {
		if !a.layers[i].hidden {
			n++
		}
	}
	return n >= 2 && !a.layersLocked()
}

var alignLabels = [...]string{"左", "水平居中", "右", "下", "垂直居中", "上"}

func (a *appState) alignLayers(axis int) {
	if !a.canAlign() {
		return
	}
	a.finishImageDrag(false)
	a.saveLayer()
	visible := make([]artworkLayer, 0, len(a.selection))
	for i := range a.selection {
		if !a.layers[i].hidden {
			visible = append(visible, a.layers[i].outer())
		}
	}
	frame := sceneFor(visible).frame
	fraction := float64(axis%3) / 2
	for i := range a.selection {
		l := &a.layers[i]
		if l.hidden {
			continue
		}
		r := l.outer()
		if axis < 3 {
			l.x = frame.x + (frame.w-r.w)*fraction + (l.x-r.x)
		} else {
			l.y = frame.y + (frame.h-r.h)*fraction + (l.y-r.y)
		}
	}
	a.activateLayer(a.selected.Peek())
}

func insideLayer(p ui.Point, box ui.Rect) bool {
	return p.X >= box.X && p.X <= box.X+box.W && p.Y >= box.Y && p.Y <= box.Y+box.H
}

func (a *appState) displayLayer(i int) artworkLayer {
	l := a.layers[i]
	d := a.imageDrag
	if i == a.selected.Peek() {
		l = a.activeLayer()
		if d.mode == imageDragScale {
			l.x, l.y = d.previewX, d.previewY
			if isRectangle(l.src) {
				l.w, l.h = d.previewWidth, d.previewHeight
			} else {
				l.w *= d.previewScale / d.scale
				l.h *= d.previewScale / d.scale
			}
		}
	}
	if d.mode == imageDragMove && a.selection[i] && !l.hidden {
		l.x += d.previewX - d.x
		l.y += d.previewY - d.y
	}
	return l
}

func layerControls(a *appState) {
	ui.Column().Style(s.MaxHeight(138), s.Gap(3), s.Overflow(s.Scroll)).Children(func() {
		ui.DynamicOn(a.layerRevision.Get, func(int) {
			for i := len(a.layers) - 1; i >= 0; i-- {
				ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
					label := "加入"
					if a.selection[i] {
						label = "已选"
					}
					if i == a.selected.Peek() {
						label = "主选"
					}
					ui.Button(label).Disabled(a.layersLocked).OnClick(func() { a.toggleLayer(i) })
					ui.Button(a.layers[i].name).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).Disabled(a.layersLocked).OnClick(func() { a.selectLayer(i) })
					action := "隐藏"
					if a.layers[i].hidden {
						action = "显示"
					}
					ui.Button(action).Disabled(a.layersLocked).OnClick(func() { a.toggleHidden(i) })
				})
			}
		})
	})
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.Button("上移").Disabled(a.layersLocked).OnClick(func() { a.moveLayers(1) })
		ui.Button("下移").Disabled(a.layersLocked).OnClick(func() { a.moveLayers(-1) })
		ui.Button("删除选中").Disabled(a.layersLocked).OnClick(a.deleteLayer)
	})
	for row := range 2 {
		ui.Row().Style(s.Gap(6)).Children(func() {
			for i := row * 3; i < row*3+3; i++ {
				ui.Button(alignLabels[i]).Disabled(func() bool { return !a.canAlign() }).OnClick(func() { a.alignLayers(i) })
			}
		})
	}
}

func (a *appState) drawSelection(p *ui.Painter, box ui.Rect, bed previewBedLayout, offset point) {
	color := s.Hex("#267cad")
	if len(a.layers) == 0 || !a.layers[a.selected.Peek()].hidden {
		p.Border(box, color, 1.5, 2)
		if len(a.selection) <= 1 {
			p.Fill(ui.Rect{X: box.X + box.W - 5, Y: box.Y + box.H - 5, W: 10, H: 10}, color, 2)
		}
	}
	var lines [][2]float32
	for i := range a.selection {
		if i == a.selected.Peek() || a.layers[i].hidden {
			continue
		}
		r := a.displayLayer(i).box(bed, offset)
		corners := [...][2]float32{{r.X, r.Y}, {r.X + r.W, r.Y}, {r.X + r.W, r.Y + r.H}, {r.X, r.Y + r.H}, {r.X, r.Y}}
		for j := range 4 {
			lines = appendDashedLine(lines, corners[j], corners[j+1])
		}
	}
	if len(lines) > 0 {
		p.StrokePolyline(lines, 1.5, color)
	}
}
