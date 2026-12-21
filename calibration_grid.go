package main

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func calibrationGrid(a *appState) {
	ui.Text(func() string {
		return fmt.Sprintf("从左上角逐行填写 0–%d。每组从下往上数，每 5 条有一条长线。只算连续出墨的线，空白填 0。Tab 或 Enter 跳到下一格。", a.lastLevel.Get().lines())
	}).Style(hintStyle)
	ui.Column().Style(s.Gap(4)).Children(func() {
		var previous *ui.TextInputElement
		for row := range 5 {
			ui.Row().Style(s.Gap(4)).Children(func() {
				for col := range 5 {
					i := row*5 + col
					label := fmt.Sprintf("第 %d 行第 %d 列可见线数", row+1, col+1)
					input := ui.TextInput(a.levelCounts[i])
					if previous != nil {
						previous.OnSubmit(func() { input.Focus() })
					}
					previous = input
					input.Label(label).Tooltip(label).Disabled(a.calibrationLocked).OnFocus(func(focused bool) {
						if focused {
							a.sampleIndex.Set(i)
						}
					}).Error(func() string {
						if a.entries.Get().invalid == i+1 {
							return fmt.Sprintf("请输入 0–%d 的整数", a.lastLevel.Get().lines())
						}
						return ""
					}).Style(s.Width(50), s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(4), s.TextAlign(s.Center),
						s.Background(func() s.Color {
							r := a.entries.Get()
							if r.warning[i] {
								return s.RGBA(250, 204, 21, .38)
							}
							if !r.present[i] {
								return s.Palette.Surface
							}
							return s.Palette.Accent.Alpha(.06 + .34*float32(r.data.Counts[i])/float32(r.data.lines()))
						}),
						s.BorderWidth(func() float32 {
							if a.sampleIndex.Get() == i {
								return 2
							}
							return 1
						}),
						s.BorderColor(func() s.Color {
							if a.sampleIndex.Get() == i {
								return s.Palette.Accent
							}
							return s.Palette.Border
						}))
				}
			})
		}
	})
	ui.Text(func() string {
		r := a.entries.Get()
		if r.filled < 2 {
			return fmt.Sprintf("已填写 %d / 25 · 底色越深，纸面越高", r.filled)
		}
		return fmt.Sprintf("已填写 %d / 25 · 最大高差 %.3f mm", r.filled, r.spread)
	}).Style(s.FontSize(13), s.FontWeight(s.Semibold))
	ui.Show(func() bool { return a.entries.Get().invalid != 0 }, func() {
		ui.Text(func() string {
			i := a.entries.Get().invalid - 1
			return fmt.Sprintf("第 %d 行第 %d 列请输入 0–%d 的整数", i/5+1, i%5+1, a.lastLevel.Get().lines())
		}).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
	})
	ui.Show(func() bool {
		r := a.entries.Get()
		return slices.Contains(r.warning[:], true)
	}, func() {
		ui.Text(func() string {
			return fmt.Sprintf("请复核黄色格：0 或 %d 条已达量程边界，建议调整落笔 Z 后重测；其余与邻格差异较大，请重新数线。", a.lastLevel.Get().lines())
		}).Style(hintStyle)
	})
}
