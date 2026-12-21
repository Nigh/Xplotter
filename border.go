package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *appState) setBorder(b imageBorder) bool {
	if a.layersLocked() || len(a.selection) != 1 || isRectangle(a.image.Peek()) {
		return false
	}
	for _, v := range [...]float64{b.left, b.top, b.right, b.bottom} {
		if !finite(v) || v < 0 || v > 256 {
			return false
		}
	}
	if b.linked {
		b.top, b.right, b.bottom = b.left, b.left, b.left
	}
	if b != a.border.Peek() {
		a.finishImageDrag(false)
		a.clipApproved.Set(false)
		a.outputReady = false
		a.border.Set(b)
		a.saveLayer()
	}
	return true
}

func borderControls(a *appState) {
	ui.DynamicOn(a.layerRevision.Get, func(version int) {
		if len(a.selection) != 1 || isRectangle(a.image.Peek()) {
			return
		}
		b := a.border.Peek()
		enabled, linked := ui.NewSignal(b.enabled), ui.NewSignal(b.linked)
		left, top := ui.NewSignal(b.left), ui.NewSignal(b.top)
		right, bottom := ui.NewSignal(b.right), ui.NewSignal(b.bottom)
		ui.Checkbox(enabled, "边框").Disabled(a.layersLocked)
		ui.Show(enabled, func() {
			ui.Checkbox(linked, "统一边距").Disabled(a.layersLocked)
			margin := func(label string, value *ui.Signal[float64]) {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(label).Style(s.Width(96))
					ui.NumberInput(value, 0, 256, .1).Label(label).Disabled(a.layersLocked)
				})
			}
			ui.Show(linked, func() { margin("边距 mm", left) }, func() {
				margin("左边距 mm", left)
				margin("上边距 mm", top)
				margin("右边距 mm", right)
				margin("下边距 mm", bottom)
			})
		})
		ui.Watch(func() imageBorder {
			return imageBorder{enabled.Get(), linked.Get(), left.Get(), top.Get(), right.Get(), bottom.Get()}
		}, func(next, _ imageBorder) {
			if version != a.layerRevision.Peek() {
				return
			}
			a.setBorder(next)
			current := a.border.Peek()
			left.Set(current.left)
			top.Set(current.top)
			right.Set(current.right)
			bottom.Set(current.bottom)
		})
	})
}
