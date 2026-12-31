package main

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func inkControls(a *appState) {
	ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Switch(a.multiColor, "多色绘制")
		ui.Text(func() string {
			if !a.multiColor.Get() {
				return "单色 · 默认笔"
			}
			if a.previewBusy.Get() {
				return "核对用笔中"
			}
			return fmt.Sprintf("实际用笔 %d / %d", len(a.previewPens.Get()), len(a.inks.Get().colors))
		}).Style(hintStyle, s.Grow(1))
	})
	penList(a)
	ui.Button("打开画笔管理").Disabled(a.calibrationLocked).OnClick(func() { a.editorTab.Set(2) })
	ui.Show(a.multiColor, func() {
		contourControls(a)
		ui.Text("排线 · HSL 范围").Style(panelTitleStyle)
		ui.Text("范围不能重叠，可共用画笔。未覆盖的颜色不排线。").Style(hintStyle)
		ui.Show(func() bool { return !a.hatchingEnabled() }, func() { ui.Text("当前未启用排线，仍可设置范围。").Style(hintStyle) })
		hatchRuleControls(a)
		ui.Text(func() string {
			m := a.inks.Get()
			return "当前笔：" + m.pen(m.index(a.inkTarget.Get())).label()
		}).Style(hintStyle)
		ui.Row().Style(s.Gap(4)).Children(func() {
			ui.Button("清除当前笔分配").Style(s.Grow(1)).Disabled(func() bool {
				return !a.inks.Get().referenced(a.inkTarget.Get())
			}).OnClick(func() {
				next := *a.inks.Peek()
				next.retarget(a.inkTarget.Peek(), "")
				a.inks.Set(&next)
				a.inkInfo.Set("")
			})
			ui.Button("清空分配").Style(s.Grow(1)).Disabled(func() bool {
				m := a.inks.Get()
				return m.contourHex == "" && len(m.contours)+len(m.rules) == 0
			}).OnClick(a.clearInks)
		})
	})
}

func contourControls(a *appState) {
	ui.Text("轮廓 · 当前笔").Style(panelTitleStyle)
	ui.Text(func() string {
		m := a.inks.Get()
		return m.pen(m.index(a.inkTarget.Get())).label() + " · 第 1 挡最轻，挡位越高越重"
	}).Style(hintStyle)
	ui.DynamicOn(func() int { return a.inks.Get().levelCount(a.inkTarget.Get()) }, func(count int) {
		ui.RadioGroup(func() {
			for n := 1; n <= count; n++ {
				ui.Radio(a.inkLevel, n, fmt.Sprintf("%d 挡", n)).Label(fmt.Sprintf("轮廓第 %d 挡", n)).Style(checkboxLabelStyle, s.Grow(1))
			}
		}).Label("轮廓笔压").Style(s.Direction(s.Horizontal), s.Gap(4))
	})
	ui.Row().Style(s.Gap(4)).Children(func() {
		setContour := func(hex string, level int) {
			next := *a.inks.Peek()
			next.contourHex, next.contourLevel = hex, level
			a.inks.Set(&next)
			a.inkInfo.Set("")
		}
		ui.Button("指定全部轮廓").Style(s.Grow(1)).OnClick(func() { setContour(a.inkTarget.Peek(), a.inkLevel.Peek()) })
		ui.Button("清除统一笔").Style(s.Grow(1)).Disabled(func() bool { return a.inks.Get().contourHex == "" }).OnClick(func() { setContour("", 0) })
	})
	ui.Text(func() string {
		m := a.inks.Get()
		hex, level := m.contourHex, m.contourLevel
		if hex == "" {
			hex = m.pen(0).Hex
		}
		if level == 0 {
			level = m.levelCount(hex)
		}
		return fmt.Sprintf("全部轮廓：%s · 第 %d 挡\n单轮廓优先 · 已指定 %d 条", m.pen(m.index(hex)).label(), level, len(m.contours))
	}).Style(checkboxLabelStyle)
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text("画布操作").Style(checkboxLabelStyle)
		ui.Select(a.inkTool, inkTools).Label("分笔画布操作").Style(s.Grow(1))
	})
	ui.Text(func() string {
		switch a.inkTool.Get() {
		case "指定单轮廓":
			return "点击轮廓线，使用当前笔和上方所选挡位。"
		case "清除单轮廓":
			return "点击轮廓线，恢复全部轮廓的设置。"
		case "查看分配":
			return "点击画布，查看轮廓或排线分配。"
		default:
			return "如需单独指定某条轮廓，请切换画布操作。"
		}
	}).Style(hintStyle)
	ui.Show(func() bool { return a.inkInfo.Get() != "" }, func() { ui.Text(a.inkInfo).Role(ui.RoleStatus).Style(hintStyle) })
}

func hatchRuleControls(a *appState) {
	busy := a.selectingHSL
	ui.DynamicOn(a.inks.Get, func(m *inkMapping) {
		for i, rule := range m.rules {
			b := rule.bounds
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
					label := fmt.Sprintf("%d. %s", i+1, m.pen(m.index(rule.hex)).label())
					ui.Text(label).Style(checkboxLabelStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).Tooltip(label)
					var levels []string
					for j := range m.levelCount(rule.hex) {
						if rule.levels&(1<<j) != 0 {
							levels = append(levels, strconv.Itoa(j+1))
						}
					}
					ui.Text(strings.Join(levels, "/") + " 挡").Style(checkboxLabelStyle)
					ui.Button("编辑").Label(fmt.Sprintf("编辑第 %d 个范围", i+1)).Style(s.Padding(5, 8)).Disabled(busy).OnClick(func() {
						a.hslEdit.Set(newHSLEditor(i, rule))
					})
					ui.Button("删除").Label(fmt.Sprintf("删除第 %d 个范围", i+1)).Style(s.Padding(5, 8)).Disabled(busy).OnClick(func() {
						next := *a.inks.Peek()
						next.removeRule(i)
						a.inks.Set(&next)
						a.inkInfo.Set("")
					})
				})
				ui.Text(fmt.Sprintf("H %d–%d° · S %d–%d%% · L %d–%d%%", b.HMin, b.HMax, b.SMin, b.SMax, b.LMin, b.LMax)).Style(hintStyle)
			})
		}
	})
	ui.DynamicOn(a.hslEdit.Get, func(d *hslEditor) {
		if d == nil {
			ui.Button("添加排线范围").OnClick(func() {
				a.hslEdit.Set(newHSLEditor(-1, hatchRule{bounds: fullHSL(), hex: a.inkTarget.Peek(), levels: 1}))
			})
			return
		}
		d.panel = ui.Column().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			hatchRuleForm(a, d)
		})
		d.panel.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start})
	})
}

func hatchRuleForm(a *appState, d *hslEditor) {
	index, rule := d.index, d.rule
	closeForm := func() { a.hslEdit.Set(nil) }
	ui.Shortcut(0, ui.KeyEscape, closeForm)
	hslSpectrum(a, d)
	labels := [...]string{"H 色相 °", "S 饱和度 %", "L 亮度 %"}
	for i, name := range hslNames {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(labels[i]).Style(checkboxLabelStyle, s.Width(76))
			for j, end := range []string{"起点", "终点"} {
				if j == 1 {
					ui.Text("至").Style(hintStyle)
				}
				k := 2*i + j
				ui.TextInput(d.fields[k]).OnChange(d.manualEdit).Label(name+end).Style(s.MinWidth(0), s.Grow(1))
			}
		})
	}
	m := a.inks.Peek()
	hex := ui.NewSignal(rule.hex)
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text("排线画笔").Style(checkboxLabelStyle, s.Width(76))
		ui.SelectNamed(hex, func() []string {
			options := make([]string, len(m.colors))
			for i, c := range m.colors {
				options[i] = c.Hex
			}
			return options
		}, func(v string) string { return m.pen(m.index(v)).label() }).Label("选择排线画笔").Style(s.MinWidth(0), s.Grow(1))
	})
	ui.Text("笔压可多选 · 第 1 挡最轻，越暗越重").Style(hintStyle)
	var selected [4]*ui.Signal[bool]
	for i := range selected {
		selected[i] = ui.NewSignal(rule.levels&(1<<i) != 0)
	}
	ui.DynamicOn(func() int { return m.levelCount(hex.Get()) }, func(count int) {
		ui.Row().Style(s.Gap(4)).Children(func() {
			for i := range count {
				ui.Checkbox(selected[i], fmt.Sprintf("%d 挡", i+1)).Label(fmt.Sprintf("排线第 %d 挡", i+1)).Style(checkboxLabelStyle, s.Grow(1))
			}
		})
	})
	draft := func() (hatchRule, string) {
		bounds, problem := d.readBounds()
		if problem != "" {
			return hatchRule{}, problem
		}
		r := hatchRule{hex: hex.Get(), bounds: bounds}
		for i := range m.levelCount(r.hex) {
			if selected[i].Get() {
				r.levels |= 1 << i
			}
		}
		return r, ""
	}
	problem := ui.NewMemo(func() string {
		r, msg := draft()
		if msg != "" {
			return msg
		}
		if err := a.inks.Get().checkRule(index, r); err != nil {
			return err.Error()
		}
		return ""
	})
	invalid := func() bool { return problem.Get() != "" }
	ui.Show(invalid, func() { ui.Text(problem).Role(ui.RoleAlert).Style(hintStyle, s.TextColor(s.Palette.Danger)) })
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.PrimaryButton("保存范围").Style(s.Grow(1)).Disabled(invalid).OnClick(func() {
			r, msg := draft()
			next := *a.inks.Peek()
			if msg == "" && next.setRule(index, r) == nil {
				closeForm()
				a.inks.Set(&next)
				a.inkInfo.Set("")
			}
		})
		ui.Button("取消编辑").Style(s.Grow(1)).OnClick(closeForm)
	})
	ui.Text("含起点，不含终点（100% 除外）。色相可跨 0°，例如 350–10°。灰色按 H 0°、S 0% 处理。").Style(hintStyle)
}
