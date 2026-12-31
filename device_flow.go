package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"

	"github.com/egoist/mygo/ui"
)

type colorRun struct {
	jobs    []plotJob
	index   int
	direct  bool
	name    string
	plan    *probeReceipt
	preview plotPreview
}

// Device transitions and command admission run on the UI thread. Only the
// active worker owns a command; its completion drains a pending stop first.
type deviceFlow struct {
	colorRun                              *colorRun
	waitingForPen, penChangeConfirmed     *ui.Signal[bool]
	uploadProject                         func(context.Context, string, string, string, []byte, *tls.Config) error
	sdUploading, sdStartDelayed           *ui.Signal[bool]
	deviceNotice, sdProblem               *ui.Signal[string]
	lastReport                            uint64
	sdAcknowledged, sdFinished, sdUnknown bool
	stopRequested, uncertain              *ui.Signal[bool]
	stopQueued, directIssued              bool
	sdBaseline                            printerSnapshot
	sdLevel                               levelMap
	sdObserved                            *ui.Signal[bool]
	outlineBounds                         *ui.Signal[[5]point]
}

func (a *appState) initDeviceFlow() {
	a.waitingForPen = ui.NewSignal(false)
	a.penChangeConfirmed = ui.NewSignal(false)
	a.sdUploading = ui.NewSignal(false)
	a.sdObserved = ui.NewSignal(false)
	a.sdStartDelayed = ui.NewSignal(false)
	a.deviceNotice = ui.NewSignal("")
	a.sdProblem = ui.NewSignal("")
	// The first reports after project_file can still describe the previous
	// job. Only offer recovery if a full status interval passes without motion.
	ui.Watch(func() bool { return a.sdActive.Get() && !a.sdObserved.Get() }, func(waiting, _ bool) {
		a.sdStartDelayed.Set(false)
		if waiting {
			ui.OnCleanup(a.ctx.After(printerStateMaxAge, func() {
				if !a.uncertain.Peek() && !a.stopRequested.Peek() {
					a.sdStartDelayed.Set(true)
					a.status.Set("未收到 SD 任务启动进度，请检查机身，勿重复发送")
				}
			}))
		}
	})
	a.uploadProject = uploadProject
	a.stopRequested = ui.NewSignal(false)
	a.uncertain = ui.NewSignal(false)
	a.outlineBounds = ui.NewSignal([5]point{})
	ui.WatchFunc(a.preview.Get, func(preview, _ plotPreview) {
		bounds, _ := outlineRectangle(preview.Paths)
		a.outlineBounds.Set(bounds)
	}, nil)
	ui.Watch(a.clearBed.Get, func(clear, _ bool) {
		if clear {
			a.surfaceReady.Set(false)
			a.xyClear.Set(false)
		}
	})
	ui.Watch(a.surfaceReady.Get, func(ready, previous bool) {
		if ready {
			a.clearBed.Set(false)
		}
		if ready != previous {
			a.xyClear.Set(false)
			a.penHeightsConfirmed.Set(false)
			a.labContact.Set(-1)
			a.measured.Set(nil)
		}
	})
	ui.Watch(a.pressureSettings, func(values, previous pressureProfile) {
		if values.Count != previous.Count || values.ExtraZ != previous.ExtraZ {
			a.penHeightsConfirmed.Set(false)
			a.measured.Set(nil)
		}
	})
	ui.Watch(a.changeLift.Get, func(_, _ float64) {
		if a.changingPen.Peek() {
			a.invalidateContact()
			a.measured.Set(nil)
		}
	})
	ui.Watch(a.penKind.Get, func(_, _ penKind) {
		a.measured.Set(nil)
		a.penHeightsConfirmed.Set(false)
	})
	// Empty frames during tracing and calibration do not represent pen
	// changes. A newly visible single color can require another pen.
	var mounted string
	ui.Watch(func() string {
		if !a.penHeightsConfirmed.Get() {
			return ""
		}
		if pens := a.previewPens.Get(); !a.scanning.Get() && len(pens) == 1 {
			return pens[0].color.Hex
		}
		return "pending"
	}, func(hex, _ string) {
		if hex == "pending" {
			return
		}
		if hex != "" && mounted != "" && hex != mounted {
			a.penHeightsConfirmed.Set(false)
		}
		mounted = hex
	})
	// A ladder can extend downward without changing its highest mark.
	ui.Watch(func() levelMap {
		if a.scanning.Get() && a.calibrationMode.Get() == drawLadder {
			m, _ := a.scanRange()
			return m
		}
		return levelMap{}
	}, func(_, _ levelMap) { a.penHeightsConfirmed.Set(false) })
	ui.Watch(func() [3]float64 { return [3]float64{a.penDownZ.Get(), a.penUpZ.Get(), a.liftOffset.Get()} },
		func(values, previous [3]float64) {
			if values != previous && !a.changingPen.Peek() {
				a.penHeightsConfirmed.Set(false)
				a.measured.Set(nil)
			}
		})
}

func (a *appState) forgetPosition() {
	a.sheetDone.Set(false)
	a.measured.Set(nil)
	a.labContact.Set(-1)
	a.homed.Set(false)
	a.awaitingHome.Set(false)
	a.clearBed.Set(false)
	a.surfaceReady.Set(false)
	a.xyClear.Set(false)
	a.penHeightsConfirmed.Set(false)
}

func (a *appState) applyPrinterSnapshot(snapshot printerSnapshot) {
	if snapshot.Connected && snapshot.reportNumber < a.lastReport {
		return
	}
	newReport := snapshot.reportNumber > a.lastReport
	a.lastReport = max(a.lastReport, snapshot.reportNumber)
	a.connected.Set(snapshot.Connected)
	previousState := a.deviceState.Peek()
	a.deviceState.Set(snapshot.State)
	a.needsStopConfirmation.Set(snapshot.Connected && snapshot.manualStop && !snapshot.confirmed)
	problem := snapshot.LastError
	notice := ""
	if snapshot.Connected {
		if problem == "" {
			problem = snapshot.alarmText()
		}
		if job := snapshot.previousJobNotice(); job != "" {
			notice = job + "（" + snapshot.printError + "）"
		} else if snapshot.hms.notice != "" {
			notice = "设备通知：" + snapshot.hms.notice
		}
	}
	a.deviceError.Set(problem)
	a.deviceNotice.Set(notice)
	a.sdProblem.Set(snapshot.sdProblem())
	if a.waitingForPen.Peek() && !snapshot.readyForPen() {
		a.cancelPenChange("设备状态已变化，已取消剩余颜色，请检查机身")
	}
	if !snapshot.Connected {
		a.colorRun = nil
		if a.sdUploading.Peek() {
			// The start command may already be in flight before its UI post.
			a.taskCancel()
			a.uncertain.Set(true)
			a.status.Set("设备已断开，启动状态未知，请检查机身")
		}
		a.forgetPosition()
		a.machineX.Set(0)
		a.machineY.Set(0)
		a.machineZ.Set(0)
		if a.sdActive.Peek() || a.directActive.Peek() || a.outlineActive.Peek() {
			a.uncertain.Set(true)
			a.status.Set("设备已断开，任务可能仍在继续，请检查机身")
			if a.taskCancel != nil {
				a.taskCancel()
			}
		}
		a.sdActive.Set(false)
		a.progress.Set("")
		a.stopRequested.Set(false)
		a.stopQueued = false
		return
	}
	if !a.sdActive.Peek() {
		if !snapshot.idle() && snapshot.State != "" && !a.busy.Peek() && a.homed.Peek() {
			a.forgetPosition()
			a.status.Set("设备不再空闲，已取消位置确认")
		}
		return
	}
	// A different job may be running. Its FINISH must not confirm our
	// scan or advance to the next pen, even if project_file was ACKed.
	if !a.sdObserved.Peek() && !a.sdUnknown && !a.stopRequested.Peek() &&
		snapshot.printError == jobConflict && a.sdBaseline.printError != jobConflict {
		a.sdUnknown = true
		a.colorRun = nil
		a.forgetPosition()
		a.uncertain.Set(true)
		a.status.Set("SD 启动时设备报告任务冲突（" + jobConflict + "），请检查机身，勿重复发送")
		return
	}
	if !newReport || snapshot.reportNumber <= a.sdBaseline.reportNumber || a.sdUnknown && !a.stopRequested.Peek() {
		return
	}
	// A repeated FINISH or FAILED from the previous job is not proof that
	// the new job ran. An unchanged idle report is not a stop confirmation.
	switch snapshot.State {
	case "PREPARE", "RUNNING", "PAUSE":
		if (!a.sdObserved.Peek() || previousState != snapshot.State) && !a.stopRequested.Peek() && !a.uncertain.Peek() {
			a.status.Set(a.colorStatus("SD 卡任务：" + snapshot.State))
		}
		a.sdObserved.Set(true)
		a.sdFinished = false
		return
	case "FINISH", "FAILED", "IDLE":
		if snapshot.State == "FINISH" && snapshot.readyForPen() && !a.stopRequested.Peek() {
			if a.sdObserved.Peek() {
				a.sdFinished = true
				a.completeSDTask()
			} else if a.colorRun != nil {
				a.status.Set(a.colorStatus("未确认本色完成，请检查机身"))
			}
			return
		}
		if !a.sdObserved.Peek() && snapshot.idle() && (snapshot.State != "FAILED" || snapshot.State == a.sdBaseline.State) {
			return
		}
	default:
		return
	}
	a.colorRun = nil
	a.endSDTask()
	a.forgetPosition()
	if !snapshot.idle() {
		a.status.Set("SD 任务失败，请检查机身告警和打印头位置")
	} else {
		a.status.Set("设备已报告任务结束，需重新确认位置")
	}
}

// Both callbacks enter here. Neither the command ACK nor a repeated
// FINISH from a previous file proves that this batch ran.
func (a *appState) completeSDTask() {
	if !a.sdFinished || !a.sdAcknowledged || a.stopRequested.Peek() {
		return
	}
	a.endSDTask()
	if a.waitForPen() || !a.homed.Peek() {
		return
	}
	a.recordHomePosition()
	a.rememberLevel(a.sdLevel)
	a.finishSheet()
	a.status.Set("SD 任务完成，预计已返回 X/Y 128、Z 90")
}

func (a *appState) endSDTask() {
	a.printer.EndSDTask()
	a.sdActive.Set(false)
	a.progress.Set("")
	a.stopQueued = false
	a.stopRequested.Set(false)
	a.uncertain.Set(false)
}

func (a *appState) beginSDStart(before printerSnapshot) {
	a.sdBaseline = before
	a.lastReport = max(a.lastReport, before.reportNumber)
	a.sdObserved.Set(false)
	a.sdAcknowledged, a.sdFinished, a.sdUnknown = false, false, false
	a.sdUploading.Set(false)
	a.sdActive.Set(true)
	a.status.Set(a.colorStatus("正在等待 SD 卡启动指令回执…"))
}

func (a *appState) finishSDStart(err error) {
	if !a.sdActive.Peek() {
		return // A terminal report or disconnect arrived before the acknowledgement.
	}
	if err == nil {
		a.sdAcknowledged = true
		if !a.stopRequested.Peek() && !a.sdObserved.Peek() && !a.sdUnknown {
			a.status.Set(a.colorStatus("SD 启动指令已确认，等待设备报告进度"))
		}
		a.completeSDTask()
		return
	}
	a.sdUnknown = errors.Is(err, errSDStartUnknown)
	a.colorRun = nil
	if a.sdUnknown || a.sdObserved.Peek() {
		a.forgetPosition()
	}
	if a.sdUnknown {
		a.uncertain.Set(true)
		a.status.Set("SD 启动状态未知，禁止移动，请检查机身")
	} else {
		a.endSDTask()
		if errors.Is(err, context.Canceled) {
			a.status.Set("已取消上传，SD 任务未启动")
			return
		}
		a.status.Set("文件已上传，SD 任务未启动")
	}
	a.errorText.Set(err.Error())
}

func (a *appState) sdControlDisabled() bool {
	if a.busy.Get() || a.stopRequested.Get() || a.uncertain.Get() || a.waitingForPen.Get() {
		return true
	}
	state := a.deviceState.Get()
	return !a.sdObserved.Get() || state != "PREPARE" && state != "RUNNING" && state != "PAUSE"
}

func (a *appState) motionBlockedReason() string {
	return a.motionBlock(false)
}

func (a *appState) motionBlock(probe bool) string {
	if a.waitingForPen.Get() && (!probe || !a.changingPen.Get() || !a.adjustingContact() || a.penChangeDisabled()) {
		return "正在等待换笔，请确认换笔或取消剩余颜色"
	}
	if !a.connected.Get() {
		return "请先连接打印机"
	}
	if a.uncertain.Get() {
		return "设备状态未知，请在机身确认停止并刷新状态"
	}
	if a.stopRequested.Get() {
		return "正在请求停止，请等待设备确认"
	}
	if a.sdActive.Get() {
		return "SD 任务运行中"
	}
	if a.busy.Get() {
		return "请等待当前操作结束"
	}
	state := a.deviceState.Get()
	if a.needsStopConfirmation.Get() {
		return "请先确认手动停止"
	}
	if problem := a.deviceError.Get(); problem != "" {
		return problem
	}
	snapshot := a.printer.Snapshot()
	if !snapshot.Connected || state == "" {
		return "等待设备报告状态"
	}
	if !snapshot.idle() && (snapshot.fresh() || state != "RUNNING" && state != "PAUSE" && state != "PREPARE") {
		if msg := snapshot.alarmText(); msg != "" {
			return msg
		}
		return "打印机未就绪：" + state
	}
	return ""
}

func (a *appState) pathsUnavailableReason() string {
	if a.adjustingContact() {
		return "单点试画请使用换纸调高面板"
	}
	if msg := a.outputCalibrationProblem(); msg != "" {
		return msg
	}
	if a.scanning != nil && a.scanning.Get() && a.calibrationMode.Get() == drawLadder && a.contacts.Get().Count > 0 && a.contacts.Get().Count < 5 {
		return "请完成五点试画或重置后使用手动范围"
	}
	if a.scanning != nil && a.scanning.Get() && a.calibrationMode.Get() == readLadder {
		return "录入中，请选择绘制图样或验证笔压"
	}
	if a.previewBusy.Get() {
		return "正在计算路径"
	}
	if reason := a.previewError.Get(); reason != "" {
		return reason
	}
	preview := a.preview.Get()
	if len(preview.Paths) == 0 {
		return "没有可绘制的路径，请导入图片或调整参数"
	}
	if preview.OutSegments > 0 && !a.clipApproved.Get() {
		return "存在越界路径，请先勾选允许裁切"
	}
	return ""
}

func (a *appState) plotUnavailableReason() string {
	if reason := a.pathsUnavailableReason(); reason != "" {
		return reason
	}
	preview := a.preview.Get()
	a.outputHeights(&preview)
	cfg := preview.Config
	if err := validateDrawingHeights(cfg); err != nil {
		return err.Error()
	}
	if err := validatePathZ(cfg, preview.PathZ, len(preview.Paths)); err != nil {
		return err.Error()
	}
	return ""
}

func (a *appState) outlineLift() float64 {
	if a.needsPenProbe() {
		if m := a.measured.Get(); m != nil {
			_, up, _ := m.heights()
			return up
		}
	}
	if a.inPressureLab() {
		return liftAbove(a.labContact.Get(), a.liftOffset.Get())
	}
	return a.penUpZ.Get()
}

func (a *appState) outlineUnavailableReason() string {
	if reason := a.drawingConfiguredReason(); reason != "" {
		return reason
	}
	if reason := a.pathsUnavailableReason(); reason != "" {
		return reason
	}
	if a.outlineBounds.Get() == ([5]point{}) {
		return "笔迹无法围成巡检边框"
	}
	if _, err := outlineClearance(a.machineZ.Get(), a.outlineLift(), a.preview.Get().Config.BedSize); err != nil {
		return "巡检需要抬笔 Z 上方至少 10 mm 净空"
	}
	return ""
}

func (a *appState) refreshDevice() {
	if a.busy.Peek() || a.waitingForPen.Peek() || !a.connected.Peek() || a.needsStopConfirmation.Peek() {
		return
	}
	if a.sdActive.Peek() {
		if !a.uncertain.Peek() && (!a.sdStartDelayed.Peek() || !a.printer.Snapshot().idle()) {
			return
		}
		// Manual review abandons the run before pushall can post a FINISH.
		a.colorRun = nil
		a.forgetPosition()
	}
	a.runAsync("正在复核设备状态…", func(ctx context.Context) error {
		if err := a.printer.refreshIdle(ctx); err != nil {
			a.ctx.Post(func() {
				if a.sdActive.Peek() {
					// A failed operator check permits another explicit stop, not a retry loop.
					a.stopRequested.Set(false)
				}
			})
			return err
		}
		a.ctx.Post(func() {
			if snapshot := a.printer.Snapshot(); snapshot.fresh() && snapshot.idle() {
				a.endSDTask()
				a.status.Set("已确认设备空闲，移动前仍将重新检查状态")
			} else {
				a.status.Set("设备状态已变化，请再次检查机身")
			}
		})
		return nil
	})
}

func (a *appState) stopPlot() {
	if a.waitingForPen.Peek() {
		if a.busy.Peek() {
			return
		}
		a.cancelPenChange("已取消剩余颜色，需重新确认位置")
		return
	}
	if a.stopRequested.Peek() || !a.directActive.Peek() && !a.sdActive.Peek() && !a.sdUploading.Peek() {
		return
	}
	a.stopRequested.Set(true)
	a.status.Set("已登记停止请求，等待当前指令结束…")
	if a.directActive.Peek() {
		a.taskCancel()
		return
	}
	a.forgetPosition()
	a.stopQueued = true
	if a.sdUploading.Peek() || a.busy.Peek() && !a.sdAcknowledged && !a.sdObserved.Peek() && !a.uncertain.Peek() {
		// If project_file already left the process, its completion keeps
		// the lease and dispatches the queued stop instead.
		a.taskCancel()
		return
	}
	if !a.busy.Peek() {
		a.sendStop(false)
	}
}

func (a *appState) sendStop(direct bool) {
	a.colorRun = nil
	a.stopQueued = false
	a.stopRequested.Set(true)
	a.forgetPosition()
	previousError := a.errorText.Peek()
	a.runAsync("正在发送停止请求…", func(ctx context.Context) error {
		err := a.printer.SendPrintCommand(ctx, "stop", nil)
		if direct {
			a.printer.EndMotion()
		}
		a.ctx.Post(func() {
			if !direct && !a.sdActive.Peek() {
				return
			}
			a.uncertain.Set(true)
			a.errorText.Set(previousError)
			if err != nil {
				a.stopRequested.Set(false)
				a.status.Set("停止未获确认，状态未知，请立即检查机身")
				a.errorText.Set(fmt.Sprintf("停止请求失败：%v", err))
			} else {
				a.status.Set("设备已接收停止指令，尚未确认停稳，请检查机身")
			}
		})
		return nil
	})
}

func (a *appState) finishDirect(err error) {
	a.directActive.Set(false)
	a.paused.Set(false)
	a.progress.Set("")
	a.gate = nil
	if !a.directIssued {
		if a.colorRun != nil && a.colorRun.index > 0 {
			a.forgetPosition()
		}
		a.colorRun = nil
		a.stopRequested.Set(false)
		if errors.Is(err, context.Canceled) {
			a.status.Set("已取消直绘，未发送运动指令")
		}
		return
	}
	a.directIssued = false
	if !a.connected.Peek() {
		a.colorRun = nil
		a.printer.EndMotion()
		a.uncertain.Set(true)
		a.status.Set("直绘连接中断，未确认停稳，请检查机身")
		return
	}
	if err != nil || a.stopRequested.Peek() {
		a.sendStop(true)
		return
	}
	a.printer.EndMotion()
	if a.waitForPen() {
		return
	}
	a.finishSheet()
	a.homed.Set(false)
	a.xyClear.Set(false)
	a.awaitingHome.Set(true)
	a.status.Set("直绘指令发送完毕，请在机身确认停稳并归位")
}
