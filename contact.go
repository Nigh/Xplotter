package main

import (
	"context"
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type contactSeries struct {
	Count int
	Z     [5]float64
}

var contactPoints = [...]struct {
	name   string
	sample int
}{
	{"左上", 0}, {"右上", 4}, {"右下", 24}, {"左下", 20}, {"中心", 12},
}

func contactCorner(m levelMap, index int) point {
	c := m.sample(contactPoints[index].sample)
	return point{math.Round((c.x-4)*1000) / 1000, math.Round((c.y-7)*1000) / 1000}
}

func (a *appState) contactReady() string {
	if !a.scanning.Get() || a.calibrationMode.Get() != drawLadder {
		return "请进入校准图样页面"
	}
	if msg := a.motionBlockedReason(); msg != "" {
		return msg
	}
	if !a.homed.Get() || !a.surfaceReady.Get() || a.clearBed.Get() {
		return "请先归零并确认画纸和画笔已就位"
	}
	if a.contacts.Get().Count == len(contactPoints) {
		return "五点试画已完成"
	}
	if !a.levelFrame().valid() {
		return "请调整校准框"
	}
	return ""
}

func (a *appState) contactTarget() float64 {
	z := a.contactZ.Get()
	if z < 0 {
		z = a.machineZ.Get()
	}
	return math.Round((z-.1)*1000) / 1000
}

func (a *appState) contactProblem() string {
	if msg := a.contactReady(); msg != "" {
		return msg
	}
	corner := contactCorner(a.levelFrame(), a.contacts.Get().Count)
	if a.machineX.Get() != corner.x || a.machineY.Get() != corner.y {
		return "先定位至当前橙框左下角，再用 Z 点动靠近纸面。"
	}
	if a.contactZ.Get() < 0 && a.machineZ.Get() >= a.penUpZ.Get() {
		return "请用 Z 点动调整至刚好不触纸。若抬笔 Z 太低，请先调高。"
	}
	z := a.contactTarget()
	if z < 0 {
		return "下一次试画将低于 Z 0，已停止下降"
	}
	if z > plotHomeZ {
		return "试画 Z 过高，请用 Z 点动调整至刚好不触纸"
	}
	if !validPenHeights(z, a.penUpZ.Get(), 256) {
		return fmt.Sprintf("试画 Z %.3f mm，请将抬笔 Z 提高至至少 %.3f mm", z, z+.5)
	}
	return ""
}

func contactControls(a *appState) {
	ui.Text(func() string {
		n := a.contacts.Get().Count
		if n == len(contactPoints) {
			return "五点试画 · 已完成 5/5"
		}
		return fmt.Sprintf("五点试画 · 第 %d/5 点 · %s", n+1, contactPoints[n].name)
	}).Style(s.FontWeight(s.Semibold))
	ui.Text("确认抬笔高度和 XY 净空后定位。用设备面板的 Z 点动调至刚好不触纸，再逐次试画橙框。每次画完自动抬笔。").Style(hintStyle)
	ui.Button("抬笔并定位到试画起点").Disabled(func() bool {
		return a.calibrationLocked() || a.contactReady() != "" || !inSettingsRange(a.penUpZ.Get(), .5, 256)
	}).OnClick(func() { a.moveContact(false) })
	ui.Text(func() string {
		if msg := a.contactProblem(); msg != "" {
			return msg
		}
		return fmt.Sprintf("下一次试画 Z %.3f mm · 等停稳后再操作", a.contactTarget())
	}).Style(hintStyle)
	ui.Button("下降 0.1 mm 并试画矩形").Disabled(func() bool { return a.calibrationLocked() || a.contactProblem() != "" }).OnClick(func() { a.moveContact(true) })
	ui.Show(func() bool { return a.contactZ.Get() >= 0 }, func() {
		ui.Text(func() string {
			return fmt.Sprintf("本次 Z %.3f mm · 四边连续出墨后确认", a.contactZ.Get())
		}).Style(hintStyle)
		ui.PrimaryButton("确认矩形完整").Disabled(func() bool {
			return a.calibrationLocked() || a.contactReady() != ""
		}).OnClick(func() {
			if a.calibrationLocked() || a.contactReady() != "" || a.contactZ.Peek() < 0 {
				return
			}
			c := a.contacts.Peek()
			c.Z[c.Count] = a.contactZ.Peek()
			c.Count++
			a.contactZ.Set(-1)
			a.contacts.Set(c)
			if c.Count < len(contactPoints) {
				a.status.Set("已确认，请定位至下一点：" + contactPoints[c.Count].name)
			} else {
				a.status.Set("五点试画已完成，请检查扫描范围")
			}
		})
	})
	ui.Show(func() bool { return a.contacts.Get().Count > 0 }, func() {
		ui.Text(func() string {
			c := a.contacts.Get()
			text := "已确认 Z（mm）"
			for i, z := range c.Z[:c.Count] {
				if i%2 == 0 {
					text += "\n"
				}
				text += fmt.Sprintf("%s %.3f　", contactPoints[i].name, z)
			}
			return text
		}).Style(hintStyle)
	})
	ui.Button("重置五点试画").Disabled(func() bool {
		return a.calibrationLocked() || a.contacts.Get().Count == 0 && a.contactZ.Get() < 0
	}).OnClick(func() {
		a.contactZ.Set(-1)
		a.contacts.Set(contactSeries{})
		a.penHeightsConfirmed.Set(false)
		a.status.Set("五点试画已重置，请从左上开始")
	})
}

func (a *appState) moveContact(draw bool) {
	if a.calibrationLocked() || a.contactReady() != "" || draw && a.contactProblem() != "" {
		return
	}
	up := a.penUpZ.Peek()
	if !inSettingsRange(up, .5, 256) {
		return
	}
	p := contactCorner(a.levelFrame(), a.contacts.Peek().Count)
	current := a.machineZ.Peek()
	endZ := max(up, current)
	code := fmt.Sprintf("G90\nG0 Z%.3f F1200\nG0 X%.3f Y%.3f F3000\nM400", endZ, p.x, p.y)
	seconds := (endZ-current)/20 + math.Hypot(p.x-a.machineX.Peek(), p.y-a.machineY.Peek())/50
	z := -1.0
	if draw {
		z = a.contactTarget()
		endZ = up
		feed := a.drawFeed.Peek()
		if !inSettingsRange(feed, 60, maxDrawFeed) {
			return
		}
		code = fmt.Sprintf("G90\nG1 Z%.3f F120\nG1 X%.3f F%.0f\nG1 Y%.3f\nG1 X%.3f\nG1 Y%.3f\nG0 Z%.3f F1200\nM400", z, p.x+8, feed, p.y+14, p.x, p.y, up)
		seconds = (current-z)/2 + 44*60/feed + (up-z)/20
	}
	a.xyClear.Set(false)
	a.penHeightsConfirmed.Set(false)
	a.contactZ.Set(-1)
	a.runAsync("正在定位或试画矩形…", func(ctx context.Context) error {
		if err := a.printer.startFreshMotion(ctx); err != nil {
			return err
		}
		defer a.printer.EndMotion()
		if err := a.printer.SendGCode(ctx, code); err != nil {
			a.invalidatePosition()
			return err
		}
		if err := waitForMotion(ctx, seconds, 60); err != nil {
			a.invalidatePosition()
			return err
		}
		a.ctx.Post(func() {
			if !a.homed.Peek() || !a.surfaceReady.Peek() {
				return
			}
			a.machineX.Set(p.x)
			a.machineY.Set(p.y)
			a.machineZ.Set(endZ)
			if draw {
				a.contactZ.Set(z)
				a.status.Set("检查四边是否连续出墨，完整后确认，否则再降 0.1 mm")
			} else {
				a.status.Set("已定位，请用 Z 点动调整至刚好不触纸")
			}
		})
		return nil
	})
}
