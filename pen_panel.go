package main

import (
	"fmt"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func penList(a *appState) {
	rows := func() []penColor { return a.inks.Get().colors }
	ui.Text(func() string {
		m := a.drawingInks.Get()
		if len(m.colors) == 1 {
			return "已启用 1 支 · 单色绘制：" + m.pen(0).label()
		}
		return fmt.Sprintf("已启用 %d 支 · 多色绘制", len(m.colors))
	}).Style(checkboxLabelStyle)
	ui.Text("点笔名编辑，开关控制绘制。至少启用一支画笔。").Style(hintStyle)
	ui.List(rows, func(c penColor) string { return c.label() }, func(c penColor, _ ui.ListRow) {
		selected := func() bool { return !a.creatingPen.Get() && a.inkTarget.Get() == c.Hex }
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			enabled := ui.NewSignal(a.inks.Peek().enabled(c.Hex))
			ui.Watch(func() bool { return a.inks.Get().enabled(c.Hex) }, func(on, _ bool) { enabled.Set(on) })
			ui.Watch(enabled.Get, func(on, _ bool) {
				if a.inks.Peek().enabled(c.Hex) == on {
					return
				}
				if err := a.setPenEnabled(c.Hex, on); err != nil {
					enabled.Set(!on)
					a.inkError.Set(err.Error())
				}
			})
			ui.Switch(enabled, "").Label("启用画笔 " + c.label()).Disabled(a.calibrationLocked)
			ui.ButtonBase().Role(ui.RoleToggleButton).Label("选用画笔 "+c.label()).Checked(selected).
				Style(s.Grow(1), s.MinWidth(0), s.Height(34), s.Padding(4, 8), s.Align(s.Center), s.Gap(6), s.Radius(5), s.Background(s.Palette.Surface),
					s.Hover(s.Background(s.Palette.SurfaceHover)), s.Checked(s.Background(s.Palette.Selection))).OnClick(func() { a.editPen(c, false) }).Children(func() {
				ui.Box().Style(s.Width(18), s.Height(18), s.Background(s.Hex(c.Hex)), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(3))
				ui.Text(c.label()).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.MaxLines(1), s.Ellipsis("…")).Tooltip(c.label())
				ui.Text(func() string { return fmt.Sprintf("%d 挡", a.inks.Get().profiles[c.Hex].Depths.Count) }).Style(checkboxLabelStyle)
				ui.Show(func() bool { return rows()[0].Hex == c.Hex }, func() { ui.Text("默认").Style(checkboxLabelStyle) })
				ui.Show(selected, func() { ui.Text("当前").Style(checkboxLabelStyle, s.FontWeight(s.Semibold)) })
			})
		})
	}).RowHeight(36).RowLabel(func(c penColor) string { return c.label() }).Style(s.Dynamic(func() s.Attr { return s.Height(36 * min(len(rows()), 5)) }))
	ui.Show(func() bool { return a.inkError.Get() != "" }, func() {
		ui.Text(a.inkError).Role(ui.RoleAlert).Style(hintStyle, s.TextColor(s.Palette.Danger))
	})
}

func (a *appState) saveAction() string {
	if a.creatingPen.Get() {
		return "新增"
	}
	return "保存修改"
}

func penManager(a *appState) {
	locked := a.calibrationLocked
	current := func() penColor { m := a.inks.Get(); return m.pen(m.index(a.inkTarget.Get())) }
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text("我的画笔").Style(panelTitleStyle, s.Grow(1))
		ui.Button("新增画笔").Disabled(locked).OnClick(func() { a.editPen(penColor{}, true) })
		ui.Button("克隆").Disabled(func() bool { return locked() || a.creatingPen.Get() }).OnClick(func() {
			c := current()
			c.Name += " 副本"
			a.editPen(c, true)
		})
	})
	penList(a)
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(func() string {
			if a.creatingPen.Get() {
				return "新画笔"
			}
			return "编辑画笔"
		}).Style(panelTitleStyle, s.Grow(1))
		ui.Show(func() bool { return !a.creatingPen.Get() && a.inks.Get().pen(0).Hex != a.inkTarget.Get() }, func() {
			ui.Button("设为默认").Disabled(locked).Tooltip("启用此笔作为默认笔，单色时替换原笔").OnClick(func() { a.storePen("设为默认", penProfile{}) })
		})
	})
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.TextInput(a.penName).Placeholder("画笔名称").Label("画笔名称").Disabled(locked).Style(s.Grow(1), s.MinWidth(0))
		ui.TextInput(a.penHex).Placeholder("#RRGGBB").Label("画笔色码").Disabled(locked).Style(s.Width(116))
	})
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		for _, hex := range []string{"#111827", "#DB3434", "#E77920", "#E5B91F", "#008000", "#008D96", "#2563EB", "#8435BF", "#DB4388"} {
			ui.ButtonBase().Role(ui.RoleToggleButton).Label("颜色 "+hex).Tooltip(hex).Checked(func() bool { return a.penHex.Get() == hex }).Disabled(locked).
				Style(s.Width(28), s.Height(25), s.Radius(5), s.Background(s.Hex(hex)), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Checked(s.BorderWidth(3), s.BorderColor(s.Palette.Text))).OnClick(func() { a.penHex.Set(hex) })
		}
	})
	ui.Show(func() bool { return a.penProblem() != "" }, func() { ui.Text(a.penProblem).Role(ui.RoleAlert).Style(hintStyle, s.TextColor(s.Palette.Danger)) })
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text("手动输入笔压").Style(panelTitleStyle, s.Grow(1))
		ui.Button("试画与扫描").Disabled(func() bool { return locked() || a.penProblem() != "" }).Tooltip("先试画正方形确定接触高度，再扫描样线").OnClick(a.openPressureLab)
	})
	levelFields(a, a.manual, false)
	problem := func() string {
		_, err := a.manual.profile(pressureStrip{})
		if err != nil {
			return err.Error()
		}
		return ""
	}
	ui.Show(func() bool { return problem() != "" }, func() { ui.Text(problem).Role(ui.RoleAlert).Style(hintStyle, s.TextColor(s.Palette.Danger)) })
	ui.Show(func() bool { return !a.creatingPen.Get() && len(a.inks.Get().colors) > 1 }, func() {
		confirm := ui.NewSignal(false)
		ui.Watch(a.inkTarget.Get, func(_, _ string) { confirm.Set(false) })
		ui.Show(func() bool { return a.inks.Get().referenced(a.inkTarget.Get()) }, func() {
			ui.Text("删除前请先在画笔分配中清除这支画笔的分配。").Style(hintStyle)
		}, func() {
			ui.Show(confirm, func() {
				ui.Row().Style(s.Gap(6)).Children(func() {
					ui.Button("确认删除画笔").Style(s.TextColor(s.Palette.Danger)).Disabled(locked).OnClick(func() { a.storePen("删除", penProfile{}); confirm.Set(false) })
					ui.Button("取消").OnClick(func() { confirm.Set(false) })
				})
			}, func() { ui.Button("删除画笔").Disabled(locked).OnClick(func() { confirm.Set(true) }) })
		})
	})
}

func penSaveControls(a *appState) {
	ui.Show(func() bool { return a.penMessage.Get() != "" }, func() { ui.Text(a.penMessage).Role(ui.RoleStatus).Style(hintStyle) })
	ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
		ui.PrimaryButton("保存画笔").Style(s.Grow(1)).Disabled(func() bool {
			_, err := a.manual.profile(pressureStrip{})
			return a.calibrationLocked() || err != nil || a.penProblem() != ""
		}).OnClick(func() {
			p, err := a.manual.profile(pressureStrip{})
			if err == nil {
				a.storePen(a.saveAction(), p)
			}
		})
		ui.Button("取消修改").Disabled(a.calibrationLocked).OnClick(func() {
			m := a.inks.Peek()
			a.editPen(m.pen(m.index(a.inkTarget.Peek())), false)
		})
	})
}

func levelFields(a *appState, f levelForm, scan bool) {
	strip := func() pressureStrip {
		if scan {
			return a.labSettings()
		}
		return pressureStrip{}
	}
	locked := a.calibrationLocked
	ui.Text("第 1 挡最轻，挡位越高笔压越重。按下压量从小到大填写。").Style(hintStyle)
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text("挡位").Style(hintStyle, s.Width(32))
		if scan {
			ui.Text("线号").Style(hintStyle, s.Width(60))
		}
		ui.Text("下压 mm").Style(hintStyle, s.Width(80))
		ui.Text("线宽 mm").Style(hintStyle, s.Grow(1))
	})
	for i := range f.values {
		ui.Show(func() bool { return i < f.count.Get() }, func() {
			name := fmt.Sprintf("第 %d 挡", i+1)
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(strconv.Itoa(i+1)).Style(s.Width(32), s.FontWeight(s.Semibold))
				if scan {
					ui.TextInput(f.values[i]).Label(name+"线号").Disabled(locked).Style(s.Width(60), s.MinWidth(0))
					ui.Text(func() string {
						n, err := strconv.Atoi(f.values[i].Get())
						if err != nil || n < 1 || n > int(a.labLines.Get()) {
							return "—"
						}
						return fmt.Sprintf("%.3f", float64(n-1)*a.labStep.Get())
					}).Style(s.Width(80), s.FontSize(13))
				} else {
					ui.TextInput(f.values[i]).Label(name+"下压量").Disabled(locked).Style(s.Width(80), s.MinWidth(0))
				}
				ui.TextInput(f.widths[i]).Placeholder(func() string {
					p, err := f.profile(strip())
					if j := p.Depths.Count - 1 - i; err == nil && j >= 0 && p.Widths[j] > 0 {
						return fmt.Sprintf("%.3f", p.Widths[j])
					}
					return "全局"
				}).Label(name+"线宽").Disabled(locked).Style(s.Grow(1), s.MinWidth(0))
				ui.Button("−").Label("删除" + name).Style(s.Padding(6, 8)).Disabled(func() bool { return locked() || f.count.Get() <= 1 }).OnClick(func() {
					f.remove(i)
				})
			})
		})
	}
	ui.Button("添加挡位").Disabled(func() bool { return locked() || f.count.Get() == 4 }).OnClick(func() {
		i := f.count.Peek()
		f.values[i].Set("")
		f.widths[i].Set("")
		f.count.Set(i + 1)
	})
	ui.Text(func() string {
		return fmt.Sprintf("线宽全空使用全局 %.2f mm。填写时首尾必填，中间按下压量线性推算。", a.penWidth.Get())
	}).Style(hintStyle)
}
