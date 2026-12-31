package main

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func pressureLabControls(a *appState) {
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Ref(&a.labSection).Children(func() {
		ui.Text(func() string { return "标定 · " + a.penName.Get() }).Style(panelTitleStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
		ui.Button("返回笔库").Disabled(a.calibrationLocked).OnClick(func() { a.editorTab.Set(2) })
	})
	ui.Show(a.awaitingHome, func() {
		ui.Text("请目视确认打印头已停稳并回到 X/Y 128、Z 90。").Style(hintStyle)
		ui.Button("确认已回中（不移动）").Disabled(func() bool { return a.motionBlockedReason() != "" }).OnClick(a.confirmHome)
	})
	confirmed := func() bool { return a.labContact.Get() >= 0 }
	ui.Show(confirmed, func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Ref(&a.labMotion).Children(func() {
			ui.Text(func() string { return fmt.Sprintf("接触 Z %.3f mm", a.labContact.Get()) }).Style(s.Grow(1), s.FontWeight(s.Semibold))
			ui.Button("重新测量接触 Z").Disabled(a.calibrationLocked).OnClick(a.resetLabProbe)
		})
	}, func() {
		labProbeControls(a)
		ui.Box().Style(s.Height(1), s.Background(s.Palette.Border)).Ref(&a.labMotion)
		probeControls(a)
	})
	labDrawingControls(a)
	ui.Show(confirmed, func() { labSampleControls(a) })
}

func labDrawingControls(a *appState) {
	fixed := func() bool { return a.calibrationLocked() || a.labPrinted.Get() }
	ui.Text("4 · 扫描纹样").Style(panelTitleStyle)
	labeledNumber("下压步长 mm", a.labStep, depthTick, .1, depthTick, "每条线比上一条再压低的距离", fixed)
	labeledNumber("样线条数", a.labLines, 2, maxLabLines, 1, "第 1 条使用接触 Z，每 5 条加长", fixed)
	labeledNumber("样线间距 mm", a.labSpacing, .5, 10, .01, "建议大于最粗线宽", fixed)
	ui.Show(func() bool { return a.labContact.Get() >= 0 && !a.labPrinted.Get() }, func() {
		liftOffsetControl(a)
		labeledNumber("绘制速度 mm/min", a.drawFeed, 60, maxDrawFeed, 60, "与正式绘制使用相同速度", a.calibrationLocked)
		ui.Text(func() string {
			if msg := a.labProblem(); msg != "" {
				return msg
			}
			v := a.preview.Get()
			if a.previewBusy.Get() || len(v.PathZ) == 0 {
				return "正在计算扫描路径"
			}
			return fmt.Sprintf("自动避开方框，不补偿等高线。\n最低 Z %.3f mm · 抬笔 Z %.3f mm", v.Config.PenDownZ, v.Config.PenUpZ)
		}).Style(hintStyle)
		confirmHeightControls(a, func() bool {
			return !a.homed.Get() || !a.surfaceReady.Get() || a.clearBed.Get() || a.motionBlockedReason() != ""
		})
		ui.Text(a.drawingStatus).Style(s.FontSize(13), s.FontWeight(s.Medium))
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() { sendButtons(a) })
	})
}

func labSampleControls(a *appState) {
	locked := a.calibrationLocked
	ui.Text("5 · 对照纸面填写挡位").Style(panelTitleStyle).Ref(&a.sampleSection)
	ui.Show(a.labPrinted, func() {
		ui.Text("样线参数已锁定。请确认设备停稳后核对纸面。").Style(hintStyle)
	})
	ui.Text("线号与下压量（mm）· 从上向下数，每 5 条加长。点选自动排序，再点取消，也可直接输入线号。").Style(hintStyle)
	depths := ui.NewMemo(a.sampleDepths)
	ui.DynamicOn(a.labSettings, func(p pressureStrip) {
		if p.validate() != nil {
			return
		}
		for first := 1; first <= int(p.Lines); first += 5 {
			ui.Row().Style(s.Gap(4)).Children(func() {
				for n := first; n < first+5 && n <= int(p.Lines); n++ {
					ticks := (n - 1) * p.stepTicks()
					selected := func() bool { d := depths.Get(); return slices.Contains(d.Ticks[:d.Count], ticks) }
					ui.ButtonBase().Role(ui.RoleToggleButton).Label(fmt.Sprintf("第 %d 条样线", n)).Checked(selected).
						Disabled(func() bool { return locked() || depths.Get().Count == 4 && !selected() }).
						Style(s.Grow(1), s.MinHeight(42), s.Align(s.Center), s.Radius(5), s.Background(s.Palette.Surface), s.Hover(s.Background(s.Palette.SurfaceHover)), s.Checked(s.Background(s.Palette.Selection), s.FontWeight(s.Semibold))).OnClick(func() { a.toggleLabLine(n) }).Children(func() {
						ui.Column().Style(s.Align(s.Center), s.Gap(1)).Children(func() {
							ui.Text(fmt.Sprintf("第 %d 条", n)).Style(s.FontSize(12))
							ui.Text(fmt.Sprintf("%.3f", float64(ticks)*depthTick)).Style(s.FontSize(13), s.FontWeight(s.Semibold))
						})
					})
				}
			})
		}
	})
	levelFields(a, a.samples, true)
	problem := ui.NewMemo(a.labSelectionProblem)
	ui.PrimaryButton("保存并应用笔压").Disabled(func() bool { return locked() || problem.Get() != "" || !a.labDraftChanged() }).OnClick(a.applyLabPressure)
	ui.Text(func() string {
		if msg := problem.Get(); msg != "" {
			return msg
		}
		if a.labDraftChanged() {
			return "保存相对下压量和线宽，不改变正式画纸的接触 Z。"
		}
		return "笔压已保存。换回正式画纸后，请重新确认接触 Z。"
	}).Role(ui.RoleStatus).Style(hintStyle)
	ui.Show(a.labPrinted, func() { ui.Button("换一处重新试线").Disabled(locked).OnClick(a.resetLabProbe) })
}
