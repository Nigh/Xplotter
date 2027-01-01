package main

import (
	"fmt"
	"slices"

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

func (a *appState) setLineArt(enabled bool) {
	if len(a.layers) == 0 || a.layersLocked() {
		return
	}
	l := &a.layers[a.selected.Peek()]
	if isRectangle(l.src) || l.lineArt == enabled {
		return
	}
	a.finishImageDrag(false)
	a.saveLayer()
	l.lineArt = enabled
	a.inkInfo.Set("")
	a.clipApproved.Set(false)
	a.outputReady = false
	a.layersChanged()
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

func (a *appState) reorderLayers(from, to int) {
	n := len(a.layers)
	if a.layersLocked() || from < 0 || from >= n || to < 0 || to > n {
		return
	}
	primary := a.selected.Peek()
	group := a.selection[n-1-from]
	if !group {
		primary = n - 1 - from
	}
	order := make([]int, n)
	var rows []int
	for r := range order {
		i := n - 1 - r
		order[r] = i
		if r == from || group && a.selection[i] {
			rows = append(rows, r)
		}
	}
	moved := ui.MoveItems(order, rows, to)
	if slices.Equal(order, moved) {
		return
	}
	a.finishImageDrag(false)
	a.saveLayer()
	layers := make([]artworkLayer, n)
	selected := make(map[int]bool, len(rows))
	var nextPrimary int
	for r, old := range moved {
		i := n - 1 - r
		layers[i] = a.layers[old]
		if old == primary {
			nextPrimary = i
		}
		if group && a.selection[old] || old == primary {
			selected[i] = true
		}
	}
	a.layers, a.selection = layers, selected
	a.clipApproved.Set(false)
	a.outputReady = false
	a.activateLayer(nextPrimary)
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
			l.x = frame.x + (frame.w-r.w)*fraction + (l.x - r.x)
		} else {
			l.y = frame.y + (frame.h-r.h)*fraction + (l.y - r.y)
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

type layerRow struct {
	index                              int
	name                               string
	selected, primary, hidden, lineArt bool
}

func layerControls(a *appState) {
	count := func() int { a.layerRevision.Get(); return len(a.layers) }
	multiple := func() bool { a.layerRevision.Get(); return len(a.selection) > 1 }
	ui.Show(func() bool { return count() > 0 }, func() {
		ui.Column().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text(func() string { return fmt.Sprintf("图层 %d · 已选 %d", count(), len(a.selection)) }).Style(panelTitleStyle, s.Grow(1))
				ui.Button("删除选中").Style(s.TextColor(s.Palette.Danger), s.Background(s.Palette.Background)).Tooltip("删除所有选中图层，包括已隐藏的图层").Disabled(a.layersLocked).OnClick(a.deleteLayer)
			})
			rows := func() []layerRow {
				n := count()
				items := make([]layerRow, n)
				for i, l := range a.layers {
					items[n-1-i] = layerRow{i, l.name, a.selection[i], i == a.selected.Peek(), l.hidden, l.lineArt}
				}
				return items
			}
			var revision int
			list := ui.List(rows, func(l layerRow) int { return l.index }, func(l layerRow, row ui.ListRow) {
				row.Element().OnDragging(func(start bool) {
					if start {
						revision = a.layerRevision.Peek()
					}
				})
				line := ui.Row().Style(s.Width(s.Fill), s.Height(34), s.Margin(1, 0), s.Align(s.Center), s.Gap(4), s.Padding(0, 4))
				if l.selected {
					line.Style(s.Background(s.Palette.SurfacePressed))
				}
				line.Children(func() {
					ui.Show(func() bool { return count() > 1 }, func() {
						ui.Box().Style(s.Width(24), s.Height(32)).Draw(func(p *ui.Painter, r ui.Rect) {
							for i := range 6 {
								p.Fill(ui.Rect{X: r.X + 7 + float32(i%2)*7, Y: r.Y + 8 + float32(i/2)*6, W: 3, H: 3}, s.Palette.TextMuted, 1.5)
							}
						})
					})
					ui.Checkbox(ui.NewSignal(l.selected), "").Style(editorCheckStyle).Label("选择图层 " + l.name).
						Disabled(func() bool { return a.layersLocked() || l.selected && !multiple() }).
						OnChange(func() { a.toggleLayer(l.index) })
					ui.Button("").Label(l.name).Style(s.Grow(1), s.MinWidth(0), s.Padding(4, 6)).
						Tooltip(l.name).Disabled(a.layersLocked).OnClick(func() { a.selectLayer(l.index) }).Children(func() {
						ui.Text(l.name).Style(s.MinWidth(0), s.FontSize(13), s.MaxLines(1), s.Ellipsis("…"))
					})
					if l.lineArt {
						ui.Text("线稿").Style(hintStyle, s.NoShrink(true))
					}
					if l.primary {
						ui.Box().Style(s.Width(3), s.Height(18), s.Background(s.LightDark(s.Palette.Accent, s.Palette.AccentHover)))
						ui.Text("主选").Style(checkboxLabelStyle, s.FontWeight(s.Semibold))
					}
					action, hint := "隐藏", "：当前参与输出，隐藏后不输出"
					if l.hidden {
						ui.Text("已隐藏").Style(checkboxLabelStyle)
						action, hint = "显示", "：当前不输出，显示后参与输出"
					}
					ui.Button(action).Style(checkboxLabelStyle, s.Padding(4, 6)).Tooltip(l.name + hint).Disabled(a.layersLocked).OnClick(func() { a.toggleHidden(l.index) })
				})
			}).RowHeight(36).Style(s.Gap(0), s.Dynamic(func() s.Attr { return s.Height(min(count(), 5) * 36) })).
				RowLabel(func(l layerRow) string { return l.name }).Reorder(func(rows []int, to int) {
				if revision == a.layerRevision.Peek() && !a.layersLocked() {
					a.reorderLayers(rows[0], to)
				}
			})
			ui.Watch(count, func(n, prev int) {
				if n > prev {
					list.ScrollTo(0, s.Start)
				}
			})
			ui.Show(func() bool { return count() > 1 }, func() {
				ui.Text("拖动图层排序 · 隐藏层不输出").Style(hintStyle)
			})
			ui.Show(multiple, func() {
				for _, axes := range [][3]int{{0, 1, 2}, {5, 4, 3}} {
					ui.Row().Style(s.Gap(4)).Children(func() {
						for _, axis := range axes {
							ui.Button(alignLabels[axis]).Style(s.Grow(1)).Tooltip("按所选可见图层的外框对齐").
								Disabled(func() bool { return !a.canAlign() }).OnClick(func() { a.alignLayers(axis) })
						}
					})
				}
			})
		})
	})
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
