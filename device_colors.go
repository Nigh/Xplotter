package main

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (r *colorRun) pen(i int) penColor {
	job := r.jobs[i]
	index := 0
	if len(job.PenIndices) > 0 {
		index = job.PenIndices[0]
	}
	return job.Config.inks.pen(index)
}

func (a *appState) colorStatus(text string) string {
	r := a.colorRun
	if r == nil {
		return text
	}
	return fmt.Sprintf("第 %d/%d 色 · %s · %s · %s", r.index+1, len(r.jobs), r.kind.label(), r.pen(r.index).label(), text)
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
	v := a.preview.Get()
	m := v.Config.inks
	if m != nil && len(m.colors) == 0 {
		return errPenAssignment.Error()
	}
	if v.PenIndices == nil {
		return "首支笔：" + m.pen(0).label()
	}
	if m == nil || len(v.PenIndices) != len(v.Paths) {
		return errPenAssignment.Error()
	}
	// The editing preview may not yet be sorted. Color order always
	// follows the palette, omitting colors with no surviving paths.
	used := make([]bool, len(m.colors))
	for _, i := range v.PenIndices {
		if i < 0 || i >= len(used) {
			return errPenAssignment.Error()
		}
		used[i] = true
	}
	var order strings.Builder
	for i, present := range used {
		if !present {
			continue
		}
		if order.Len() == 0 {
			order.WriteString("首支笔：")
		} else {
			order.WriteString("\n随后：")
		}
		order.WriteString(m.pen(i).label())
	}
	return order.String()
}

func firstPreviewPen(v plotPreview) penColor {
	i := 0
	if len(v.PenIndices) > 0 {
		i = slices.Min(v.PenIndices)
	}
	if m := v.Config.inks; m != nil && (i < 0 || i >= len(m.colors)) {
		return penColor{}
	}
	return v.Config.inks.pen(i)
}

func (a *appState) startDrawing(direct bool) {
	if reason := a.drawingUnavailableReason(); reason != "" {
		a.errorText.Set(reason)
		return
	}
	first := firstPreviewPen(a.preview.Peek())
	if a.prepareShapeOutput(func() {
		if pen := firstPreviewPen(a.preview.Peek()); pen != first {
			a.status.Set("最终路径的首支笔已更新为 " + pen.label() + "，请核对后再次点击开始绘制")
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
	if len(jobs) > 1 {
		a.colorRun = &colorRun{jobs: jobs, direct: direct, name: name, kind: a.penKind.Peek()}
	}
	a.sendBatch(jobs[0], direct, name, a.scanSnapshot())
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
		return false
	}
	a.forgetPosition()
	a.penChangeConfirmed.Set(false)
	a.waitingForPen.Set(true)
	a.status.Set(a.colorStatus("等待换笔，请先目视确认停稳"))
	return true
}

func (a *appState) cancelPenChange(reason string) {
	a.colorRun = nil
	a.waitingForPen.Set(false)
	a.penChangeConfirmed.Set(false)
	a.forgetPosition()
	a.status.Set(reason)
}

func (a *appState) penChangeDisabled() bool {
	return !a.waitingForPen.Get() || !a.penChangeConfirmed.Get() || !a.connected.Get() || a.busy.Get() ||
		a.stopRequested.Get() || a.uncertain.Get() || a.needsStopConfirmation.Get() || a.deviceError.Get() != "" ||
		a.directActive.Get() || a.sdActive.Get() || !a.printer.Snapshot().readyForPen()
}

func (a *appState) continuePenChange() {
	if a.penChangeDisabled() {
		return
	}
	r := a.colorRun
	a.waitingForPen.Set(false)
	a.penChangeConfirmed.Set(false)
	r.index++
	a.recordHomePosition()
	a.homed.Set(true)
	a.sendBatch(r.jobs[r.index], r.direct, r.name, levelMap{})
}

func penChangeBar(a *appState) {
	ui.Show(a.waitingForPen, func() {
		r := a.colorRun
		cfg := r.jobs[r.index+1].Config
		var heights strings.Builder
		fmt.Fprintf(&heights, "落笔 Z %.3f", cfg.PenDownZ)
		for i := 1; i < cfg.Pressure.Count; i++ {
			fmt.Fprintf(&heights, " / %.3f", cfg.pressureZ(i))
		}
		fmt.Fprintf(&heights, " · 抬笔 Z %.3f mm", cfg.PenUpZ)
		ui.Column().Style(panelStyle, s.Width(s.Fill), s.NoShrink(true), s.Gap(6), s.Padding(8, 12)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(fmt.Sprintf("第 %d/%d 色 · %s", r.index+1, len(r.jobs), r.kind.label())).Style(s.FontWeight(s.Semibold))
				for i, label := range []string{"已画", "下一色"} {
					pen := r.pen(r.index + i)
					ui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Background(s.Hex(pen.Hex)), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
					ui.Text(label+"："+pen.label()).Style(s.FontSize(13), s.MaxLines(1), s.Ellipsis("…"), s.MinWidth(0)).Tooltip(pen.label())
				}
				ui.Text(heights.String()).Style(s.NoShrink(true), s.FontSize(13))
			})
			ui.Text("请先目视确认打印头已在 X128、Y128、Z90 停稳，再换笔").Style(s.FontWeight(s.Semibold), s.FontSize(14))
			ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
				ui.Checkbox(a.penChangeConfirmed, "已停稳、已换好指定画笔且高度正确").Style(checkboxLabelStyle)
				ui.PrimaryButton("换笔完成，继续绘制").Disabled(a.penChangeDisabled).OnClick(a.continuePenChange)
				ui.Button("取消剩余颜色").OnClick(a.stopPlot)
			})
		})
	})
}
