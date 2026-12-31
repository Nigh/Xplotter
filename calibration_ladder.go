package main

import (
	"fmt"
	"slices"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func ladderDepth(ticks int) string {
	return fmt.Sprintf("%.3f mm", float64(ticks)*depthTick)
}

func (d depthSelection) removeDepth(i int) depthSelection {
	d.Count = len(slices.Delete(d.Ticks[:d.Count], i, i+1))
	return d
}

// Both printed patterns map a paper choice to a depth, not a line index.
func (d depthSelection) toggleDepth(ticks int) depthSelection {
	if i := slices.Index(d.Ticks[:d.Count], ticks); i >= 0 {
		return d.removeDepth(i)
	}
	if d.Count == len(d.Ticks) {
		return d
	}
	i := d.Count
	for i > 0 && d.Ticks[i-1] < ticks {
		d.Ticks[i] = d.Ticks[i-1]
		i--
	}
	d.Ticks[i] = ticks
	d.Count++
	return d
}

func calibrationLadder(a *appState) {
	count := ui.NewMemo(func() int {
		i, entries := a.sampleIndex.Get(), a.entries.Get()
		if !entries.present[i] {
			return -1
		}
		return entries.data.Counts[i]
	})
	ui.Column().Style(panelStyle, s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Overflow(s.Scroll)).Children(func() {
		ui.Text(func() string {
			i := a.sampleIndex.Get()
			sample := fmt.Sprintf("样本 · 第 %d 行 · 第 %d 列", i/5+1, i%5+1)
			if count.Get() < 0 {
				return sample + " · 请填写连续出墨线数"
			}
			return fmt.Sprintf("%s · 连续出墨 %d 条", sample, count.Get())
		}).Style(panelTitleStyle)
		ui.DynamicOn(a.lastLevel.Get, func(m levelMap) {
			step := 1
			if m.Wide {
				step = m.StepTicks
			}
			ui.Text("点击实线可选取下压量，再点取消。选好后可带入画笔管理。").Style(hintStyle)
			lines := m.lines()
			maxTicks := m.ticks(lines)
			firstInk := ui.NewMemo(func() int {
				if n := count.Get(); n > 0 {
					return m.ticks(n)
				}
				return -1
			})
			ui.Row().Style(s.Grow(1), s.MinHeight(lines*26), s.Gap(16), s.Align(s.Stretch)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0)).FocusGroup(ui.Vertical).Children(func() {
					for n := lines; n > 0; n-- {
						calibrationLine(a, firstInk, n, m.ticks(n), maxTicks)
					}
				})
				ui.Column().Style(s.Width(176), s.Gap(10)).Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("已选笔压 · %d / 4 档", a.depths.Get().Count)
					}).Style(s.FontWeight(s.Semibold))
					ui.Text(fmt.Sprintf("以首次连续出墨为零点，量程 0–%.3f mm。\n微调步进 %s。", m.span(), ladderDepth(step))).Style(hintStyle)
					ui.DynamicOn(func() int { return a.depths.Get().Count }, func(n int) {
						for level := 1; level <= n; level++ {
							calibrationDepth(a, level, n-level, maxTicks, step)
						}
					})
				})
			})
		})
	})
}

func calibrationLine(a *appState, firstInk *ui.Memo[int], n, offset, maxTicks int) {
	ticks := func() int { return firstInk.Get() - offset }
	index := func() int {
		d := a.depths.Get()
		return slices.Index(d.Ticks[:d.Count], ticks())
	}
	value := ui.NewMemo(func() string {
		if ticks() < 0 {
			return "—"
		}
		return ladderDepth(ticks())
	})
	ui.ButtonBase().Role(ui.RoleToggleButton).Label(fmt.Sprintf("第 %d 条线", n)).Value(value).
		Checked(func() bool { return index() >= 0 }).Disabled(func() bool {
		d := a.depths.Get()
		return a.calibrationLocked() || ticks() < 0 || d.Count == len(d.Ticks) && index() < 0
	}).Style(s.Grow(1), s.MinHeight(26), s.Padding(0, 6), s.Gap(6), s.Radius(5), s.FontSize(13),
		s.Hover(s.Background(s.Palette.SurfaceHover)), s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Checked(s.Background(s.Palette.Selection), s.FontWeight(s.Semibold))).OnClick(func() {
		a.depths.Set(a.depths.Peek().toggleDepth(ticks()))
	}).Children(func() {
		ui.Text(strconv.Itoa(n)).Style(s.Width(20))
		bar := ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(10)).Draw(func(p *ui.Painter, r ui.Rect) {
			if n%5 != 0 {
				r.X += r.W / 6
				r.W *= 2.0 / 3
			}
			y := r.Y + r.H/2
			if ticks() < 0 {
				for x := r.X; x < r.X+r.W; x += 8 {
					p.Line(x, y, min(x+4, r.X+r.W), y, 1, s.Palette.TextMuted)
				}
				return
			}
			width := 1 + 4*float32(ticks())/float32(maxTicks)
			p.Line(r.X, y, r.X+r.W, y, width, s.Palette.Text)
		})
		ui.Effect(func() { firstInk.Get(); bar.Repaint() })
		ui.Text(value).Style(s.Width(68))
		ui.Text(func() string {
			if i := index(); i >= 0 {
				return fmt.Sprintf("%d 档", a.depths.Get().Count-i)
			}
			return ""
		}).Style(s.Width(32))
	})
}

func calibrationDepth(a *appState, level, i, maxTicks, stepTicks int) {
	name := fmt.Sprintf("第 %d 档", level)
	ui.Column().Style(s.Gap(5), s.Padding(8), s.Background(s.Palette.Surface), s.Radius(6)).Children(func() {
		ui.Text(func() string { return name + "   " + ladderDepth(a.depths.Get().Ticks[i]) }).Style(s.FontWeight(s.Semibold))
		ui.Row().Style(s.Gap(6)).Children(func() {
			step := func(text, action string, delta int) {
				ui.Button(text).Label(name+action).Tooltip(action+" "+ladderDepth(stepTicks)).Style(s.Grow(1), s.Padding(4, 8)).Disabled(func() bool {
					d := a.depths.Get()
					t := d.Ticks[i] + delta
					return a.calibrationLocked() || t < 0 || delta > 0 && t > maxTicks ||
						i > 0 && t >= d.Ticks[i-1] || i+1 < d.Count && t <= d.Ticks[i+1]
				}).OnClick(func() {
					d := a.depths.Peek()
					d.Ticks[i] += delta
					a.depths.Set(d)
				})
			}
			step("−", "减压", -stepTicks)
			step("+", "加压", stepTicks)
			ui.Button("移除").Label("移除" + name).Style(s.Padding(4, 8)).Disabled(a.calibrationLocked).OnClick(func() {
				a.depths.Set(a.depths.Peek().removeDepth(i))
			})
		})
	})
}
