package main

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (job plotJob) pen() penColor {
	index := 0
	if len(job.PenIndices) > 0 {
		index = job.PenIndices[0]
	}
	return job.Config.inks.pen(index)
}

// The installed pen goes first. Other pens retain palette order and their
// original square numbers, even if the editor already shows another sheet.
func passSlot(first, i int) int {
	if i == 0 {
		return first
	}
	if i <= first {
		return i - 1
	}
	return i
}

func (r *colorRun) slot(i int) int    { return passSlot(r.plan.slot, i) }
func (r *colorRun) pen(i int) passPen { return r.plan.pens[r.slot(i)] }

func (a *appState) colorStatus(text string) string {
	r := a.colorRun
	if r == nil {
		return text
	}
	pen := r.pen(r.index)
	return fmt.Sprintf("第 %d/%d 色 · %s · %s", r.index+1, len(r.jobs), pen.color.label(), text)
}

// Capture the run and batch on the UI thread. A worker only posts back;
// it never reads the mutable index or releases a later batch's lease.
func (a *appState) batchPost() (int, func(func())) {
	r := a.colorRun
	i := 0
	if r != nil {
		i = r.index
	}
	return i, func(fn func()) {
		a.ctx.Post(func() {
			if a.colorRun == r && (r == nil || r.index == i) && a.connected.Peek() {
				fn()
			}
		})
	}
}

func (a *appState) drawingOrder() string {
	pens := a.previewPens.Get()
	if len(pens) == 0 {
		return errPenAssignment.Error()
	}
	first := 0
	if m := a.measured.Get(); m != nil && slices.Equal(m.pens, pens) {
		first = m.slot
	}
	if len(pens) == 1 {
		return pens[0].color.label()
	}
	var order strings.Builder
	for i := range pens {
		if i == 0 {
			order.WriteString("首支笔：")
		} else {
			order.WriteString("\n随后：")
		}
		slot := passSlot(first, i)
		fmt.Fprintf(&order, "%s · 第 %d 框", pens[slot].color.label(), slot+1)
	}
	return order.String()
}

func (a *appState) startDrawing(direct bool) {
	if !direct && a.sdProblem.Peek() != "" {
		a.errorText.Set(a.sdProblem.Peek())
		return
	}
	if reason := a.drawingUnavailableReason(); reason != "" {
		a.errorText.Set(reason)
		return
	}
	pens := a.previewPens.Peek()
	if a.prepareShapeOutput(func() {
		if !slices.Equal(a.previewPens.Peek(), pens) {
			a.status.Set("最终路径的用笔已更新，请核对画笔与方框后再次点击开始绘制")
			return
		}
		a.startDrawing(direct)
	}) {
		return
	}
	job, err := a.currentJob()
	if err != nil {
		a.errorText.Set(err.Error())
		return
	}
	jobs, err := job.colorBatches()
	if err != nil {
		a.errorText.Set(err.Error())
		return
	}
	name := a.jobName()
	first := jobs[0]
	if a.needsPenProbe() {
		m := a.measured.Peek()
		first, err = a.measuredJob(jobs[m.slot], m)
		if err != nil {
			a.errorText.Set(err.Error())
			return
		}
		if len(jobs) > 1 {
			a.colorRun = &colorRun{jobs: jobs, direct: direct, name: name, plan: m, preview: a.preview.Peek()}
			a.colorRun.preview.Config.inks = job.Config.inks
		}
	}
	a.sheetDone.Set(false)
	a.printedLayout.revision = -1
	if !a.scanning.Peek() {
		a.printedLayout = a.currentLayout()
	}
	a.sendBatch(first, direct, name, a.scanSnapshot())
}

func (a *appState) sendBatch(job plotJob, direct bool, name string, scan levelMap) {
	a.xyClear.Set(false)
	if direct {
		a.sendDirectBatch(job, name, scan)
	} else {
		a.sendSDBatch(job, name, scan)
	}
}

func (s printerSnapshot) readyForPen() bool {
	return s.Connected && (s.State == "IDLE" || s.State == "FINISH") && !s.alarm() && s.LastError == ""
}

func (a *appState) waitForPen() bool {
	r := a.colorRun
	if r == nil {
		return false
	}
	if !a.printer.Snapshot().readyForPen() {
		a.cancelPenChange("设备未就绪，已取消剩余颜色，请检查机身")
		return true
	}
	if r.index+1 == len(r.jobs) {
		a.colorRun = nil
		a.measured.Set(nil)
		a.penHeightsConfirmed.Set(false)
		return false
	}
	a.forgetPosition()
	a.penChangeConfirmed.Set(false)
	a.waitingForPen.Set(true)
	a.status.Set(a.colorStatus("等待换笔，请先目视确认停稳"))
	return true
}

func (a *appState) leavePenChange() {
	if a.changingPen.Peek() {
		a.changingPen.Set(false)
		a.editorTab.Set(0)
	}
	a.waitingForPen.Set(false)
	a.penChangeConfirmed.Set(false)
	a.measured.Set(nil)
}

func (a *appState) cancelPenChange(reason string) {
	a.leavePenChange()
	a.colorRun = nil
	a.forgetPosition()
	a.status.Set(reason)
}

func (a *appState) penChangeDisabled() bool {
	return !a.waitingForPen.Get() || !a.penChangeConfirmed.Get() || !a.connected.Get() || a.busy.Get() ||
		a.stopRequested.Get() || a.uncertain.Get() || a.needsStopConfirmation.Get() || a.deviceError.Get() != "" ||
		a.directActive.Get() || a.sdActive.Get() || !a.printer.Snapshot().readyForPen()
}

func (a *appState) beginPenProbe() {
	if a.penChangeDisabled() || a.changingPen.Peek() {
		return
	}
	r := a.colorRun
	a.recordHomePosition()
	a.homed.Set(true)
	a.surfaceReady.Set(true)
	a.changeLift.Set(r.plan.liftOffset)
	a.changingPen.Set(true)
	a.probePens.Set(r.plan.pens)
	a.probeSlot.Set(r.slot(r.index + 1))
	a.positionRow(r.plan.origin)
	a.probeGap.Set(r.plan.gap)
	a.calibrationMode.Set(adjustContact)
	a.editorTab.Set(1)
	a.revealDevice(&a.jogSection)
	a.status.Set(fmt.Sprintf("画纸保持原位。已锁定第 %d 框，尚未移动。", a.probeSlot.Peek()+1))
}

func (a *appState) resumeDisabled() bool {
	if !a.changingPen.Get() || a.penChangeDisabled() || !a.atContactStart() {
		return true
	}
	r, m := a.colorRun, a.measured.Get()
	return m == nil || m.slot != r.slot(r.index+1) || m.origin != r.plan.origin || m.gap != r.plan.gap || m.level != r.plan.level || !slices.Equal(m.pens, r.plan.pens)
}

func (a *appState) continuePenChange() {
	if a.resumeDisabled() {
		return
	}
	r := a.colorRun
	job, err := a.measuredJob(r.jobs[r.slot(r.index+1)], a.measured.Peek())
	if err != nil {
		a.errorText.Set(err.Error())
		return
	}
	a.leavePenChange()
	r.index++
	a.sendBatch(job, r.direct, r.name, levelMap{})
}

func confirmedPenControls(a *appState) {
	m := a.measured.Peek()
	job := a.colorRun.jobs[m.slot]
	z, up, _ := m.heights() // Confirmation already checked the full pressure range.
	ui.Text(fmt.Sprintf("第 %d 框已确认", m.slot+1)).Style(panelTitleStyle)
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Background(s.Hex(m.pen().color.Hex)), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
		ui.Text(m.pen().color.label()).Style(s.FontWeight(s.Semibold))
	})
	ui.Text(fmt.Sprintf("本笔共 %d 笔迹 · %d 档笔压\n中心接触 Z %.3f mm\n最重档 Z %.3f mm · 抬笔 Z %.3f mm", len(job.Paths), m.depths.Count, m.base, z[0], up)).Style(hintStyle)
	ui.Text("保持画纸和笔夹不动。核对后，点击顶部「绘制当前笔」。").Style(s.FontSize(14))
	ui.Button("重新试画本笔").Disabled(a.probeLocked).OnClick(func() {
		a.measured.Set(nil)
		a.status.Set("本笔高度已撤销。请在原框重新试画，设备未移动")
		a.revealDevice(&a.jogSection)
	})
}

func penChangeBar(a *appState) {
	r := a.colorRun
	slot := r.slot(r.index + 1)
	corner := rowPoint(r.plan.origin, r.plan.gap, slot)
	ui.Column().Style(panelStyle, s.Width(s.Fill), s.NoShrink(true), s.Gap(6), s.Padding(8, 12)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(fmt.Sprintf("已绘 %d / %d", r.index+1, len(r.jobs))).Style(s.FontWeight(s.Semibold))
			for i, label := range []string{"已画", "下一色"} {
				pen := r.pen(r.index + i).color
				ui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Background(s.Hex(pen.Hex)), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
				ui.Text(label+"："+pen.label()).Style(s.FontSize(13), s.MaxLines(1), s.Ellipsis("…"), s.MinWidth(0)).Tooltip(pen.label())
			}
			ui.Text(fmt.Sprintf("第 %d 框 · X %.3f / Y %.3f mm", slot+1, corner.x, corner.y)).Style(s.NoShrink(true), s.FontSize(13))
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Show(a.changingPen, func() {
				ui.Text(func() string {
					if m := a.measured.Get(); m != nil {
						return fmt.Sprintf("第 %d 框已确认 · 中心接触 Z %.3f mm。保持画纸原位。", m.slot+1, m.base)
					}
					return "请定位并试画。首次四边连续出墨后确认，才可继续。"
				}).Style(s.Grow(1), s.FontSize(14))
				ui.Button(func() string {
					if a.measured.Get() != nil {
						return "核对本笔"
					}
					return "查看 Z 点动"
				}).OnClick(func() { a.revealDevice(&a.jogSection) })
				ui.PrimaryButton("绘制当前笔").Disabled(a.resumeDisabled).OnClick(a.continuePenChange)
			}, func() {
				ui.Text("请先目视确认打印头已在 X128、Y128、Z90 停稳，再换笔").Style(s.FontWeight(s.Semibold), s.FontSize(14), s.Grow(1))
				ui.Checkbox(a.penChangeConfirmed, "已停稳、已换指定画笔，画纸未移动").Style(checkboxLabelStyle)
				ui.PrimaryButton(fmt.Sprintf("选用当前笔，标定第 %d 框", slot+1)).Disabled(a.penChangeDisabled).OnClick(a.beginPenProbe)
			})
			ui.Button("取消剩余颜色").Disabled(a.busy).OnClick(a.stopPlot)
		})
	})
}
