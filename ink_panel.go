package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func inkControls(a *appState) {
	ui.Switch(a.multiColor, "多色绘制")
	ui.Text("单色使用默认笔。多色先画默认笔，再按列表顺序换笔。点击画笔选用或编辑。").Style(hintStyle)
	palette := a.inks.Peek()
	current := palette.pen(palette.index(a.inkTarget.Peek()))
	name, hex := ui.NewSignal(current.Name), ui.NewSignal(current.Hex)
	selectPen := func(c penColor) {
		a.inkTarget.Set(c.Hex)
		name.Set(c.Name)
		hex.Set(c.Hex)
	}
	rows := func() []penColor { return a.inks.Get().colors }
	ui.List(rows, func(c penColor) string { return c.Hex }, func(c penColor, row ui.ListRow) {
		ui.Button("").Label("选用画笔 "+c.label()).Style(s.Width(s.Fill), s.Height(34), s.Padding(4, 8)).OnClick(func() { selectPen(c) }).Children(func() {
			ui.Box().Style(s.Width(18), s.Height(18), s.Background(s.Hex(c.Hex)), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(3))
			ui.Text(c.label()).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.MaxLines(1), s.Ellipsis("…")).Tooltip(c.label())
			ui.Show(func() bool { return rows()[0].Hex == c.Hex }, func() { ui.Text("默认").Style(checkboxLabelStyle) })
			ui.Show(func() bool { return a.inkTarget.Get() == c.Hex }, func() { ui.Text("当前").Style(checkboxLabelStyle, s.FontWeight(s.Semibold)) })
		})
	}).RowHeight(36).RowLabel(func(c penColor) string { return c.label() }).Style(s.Dynamic(func() s.Attr { return s.Height(36 * min(len(rows()), 5)) }))
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.TextInput(name).Placeholder("画笔名称").Label("画笔名称").Style(s.Grow(1), s.MinWidth(0))
		ui.TextInput(hex).Placeholder("#RRGGBB").Label("画笔色码").Style(s.Width(116))
	})
	cannotDelete := func() bool { return len(rows()) == 1 || a.inks.Get().referenced(a.inkTarget.Get()) }
	ui.Row().Style(s.Gap(4)).Children(func() {
		for _, action := range []string{"新增", "保存修改", "设为默认", "删除"} {
			button := ui.Button(action).Style(s.Padding(6, 7), s.FontSize(13), s.Grow(1)).OnClick(func() {
				if err := a.changePalette(action, penColor{name.Peek(), hex.Peek()}); err != nil {
					a.inkError.Set(err.Error())
					return
				}
				m := a.inks.Peek()
				selectPen(m.pen(m.index(a.inkTarget.Peek())))
			})
			switch action {
			case "设为默认":
				button.Disabled(func() bool { return rows()[0].Hex == a.inkTarget.Get() })
			case "删除":
				button.Disabled(cannotDelete)
			}
		}
	})
	ui.Show(cannotDelete, func() {
		ui.Text(func() string {
			if len(rows()) == 1 {
				return "至少保留一支画笔"
			}
			return "请先清除该画笔的分配，再删除画笔"
		}).Style(hintStyle)
	})
	ui.Show(a.multiColor, func() {
		ui.Show(func() bool { return a.image.Get() == nil || !a.hatchingEnabled() }, func() { ui.Text("色块配色需要启用阴影排线").Style(hintStyle) })
		ui.Text("画布操作 · 单块优先于同原色").Style(checkboxLabelStyle)
		ui.Select(a.inkTool, inkTools).Label("色块配色操作")
		ui.Text(a.inkInfo).Style(hintStyle)
		ui.Button("清空分配").Disabled(func() bool {
			m := a.inks.Get()
			return len(m.bySource)+len(m.overrides) == 0
		}).OnClick(a.clearInks)
	})
}
